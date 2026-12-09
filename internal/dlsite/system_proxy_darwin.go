//go:build darwin

package dlsite

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// systemProxy reads macOS's effective static proxy settings.
func systemProxy() (func(*http.Request) (*url.URL, error), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return nil, fmt.Errorf("read macOS system proxy: %w", err)
	}
	return parseSystemProxy(output)
}

func parseSystemProxy(output []byte) (func(*http.Request) (*url.URL, error), error) {
	values := make(map[string]string)
	var exceptions []string
	inExceptions := false
	nestedDepth := 0
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "<dictionary> {" && nestedDepth == 0 {
			continue
		}
		if nestedDepth > 0 {
			if strings.HasSuffix(line, "{") {
				nestedDepth++
			} else if line == "}" {
				nestedDepth--
			}
			continue
		}
		if inExceptions && line == "}" {
			inExceptions = false
			continue
		}
		key, value, ok := strings.Cut(line, " : ")
		if !ok {
			continue
		}
		if inExceptions {
			if strings.Contains(value, "?") || (strings.Contains(value, "*") && value != "*" &&
				(!strings.HasPrefix(value, "*.") || strings.Contains(value[2:], "*"))) {
				return nil, fmt.Errorf("unsupported wildcard in macOS proxy exception %q", value)
			}
			exceptions = append(exceptions, value)
			continue
		}
		if key == "ExceptionsList" {
			inExceptions = true
			continue
		}
		if strings.HasSuffix(value, "{") {
			nestedDepth = 1
			continue
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("parse macOS system proxy: %w", err)
	}
	if values["ProxyAutoConfigEnable"] == "1" || values["ProxyAutoDiscoveryEnable"] == "1" {
		return nil, fmt.Errorf("macOS automatic proxy configuration is not supported; configure an explicit proxy")
	}
	config := &httpproxy.Config{NoProxy: strings.Join(exceptions, ",")}
	for _, entry := range []struct {
		name string
		dest *string
	}{
		{name: "HTTP", dest: &config.HTTPProxy},
		{name: "HTTPS", dest: &config.HTTPSProxy},
	} {
		if values[entry.name+"Enable"] != "1" {
			continue
		}
		if values[entry.name+"User"] != "" {
			return nil, fmt.Errorf("macOS %s proxy credentials require an explicit proxy", entry.name)
		}
		host, port := values[entry.name+"Proxy"], values[entry.name+"Port"]
		if host == "" || port == "" {
			return nil, fmt.Errorf("macOS %s proxy is enabled but its host or port is missing", entry.name)
		}
		*entry.dest = "http://" + net.JoinHostPort(host, port)
	}
	if values["SOCKSEnable"] == "1" && (config.HTTPProxy == "" || config.HTTPSProxy == "") {
		if values["SOCKSUser"] != "" {
			return nil, fmt.Errorf("macOS SOCKS proxy credentials require an explicit proxy")
		}
		host, port := values["SOCKSProxy"], values["SOCKSPort"]
		if host == "" || port == "" {
			return nil, fmt.Errorf("macOS SOCKS proxy is enabled but its host or port is missing")
		}
		socksProxy := "socks5://" + net.JoinHostPort(host, port)
		if config.HTTPProxy == "" {
			config.HTTPProxy = socksProxy
		}
		if config.HTTPSProxy == "" {
			config.HTTPSProxy = socksProxy
		}
	}
	proxyForURL := config.ProxyFunc()
	excludeSimple := values["ExcludeSimpleHostnames"] == "1"
	return func(request *http.Request) (*url.URL, error) {
		host := request.URL.Hostname()
		if excludeSimple && !strings.Contains(host, ".") && net.ParseIP(host) == nil {
			return nil, nil
		}
		return proxyForURL(request.URL)
	}, nil
}
