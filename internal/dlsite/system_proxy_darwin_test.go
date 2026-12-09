//go:build darwin

package dlsite

import (
	"net/http"
	"testing"
)

func TestParseSystemProxy(t *testing.T) {
	proxy, err := parseSystemProxy([]byte(`<dictionary> {
  HTTPEnable : 1
  HTTPProxy : proxy.example
  HTTPPort : 8080
  HTTPSEnable : 1
  HTTPSProxy : secure.example
  HTTPSPort : 8443
  ExcludeSimpleHostnames : 1
  ExceptionsList : <array> {
    0 : *.internal.example
  }
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ target, want string }{
		{"http://public.example", "http://proxy.example:8080"},
		{"https://public.example", "http://secure.example:8443"},
		{"https://x.internal.example", ""},
		{"https://intranet", ""},
	} {
		request, err := http.NewRequest(http.MethodGet, test.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := proxy(request)
		if err != nil {
			t.Fatal(err)
		}
		if test.want == "" && got == nil {
			continue
		}
		if got == nil || got.String() != test.want {
			t.Errorf("proxy for %s = %v, want %s", test.target, got, test.want)
		}
	}
}

func TestParseSystemProxyRejectsUnsupportedSettings(t *testing.T) {
	for _, setting := range []string{"ProxyAutoConfigEnable", "ProxyAutoDiscoveryEnable", "SOCKSEnable", "HTTPEnable"} {
		_, err := parseSystemProxy([]byte(setting + " : 1\n"))
		if err == nil {
			t.Errorf("expected error for %s", setting)
		}
	}
}

func TestParseSystemProxyIgnoresScopedSettings(t *testing.T) {
	proxy, err := parseSystemProxy([]byte(`<dictionary> {
  HTTPEnable : 1
  HTTPProxy : global.example
  HTTPPort : 8080
  __SCOPED__ : <dictionary> {
    en0 : <dictionary> {
      HTTPEnable : 1
      HTTPProxy : scoped.example
      HTTPPort : 9000
    }
  }
}`))
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, "http://public.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := proxy(request)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.String() != "http://global.example:8080" {
		t.Fatalf("got %v, want global proxy", got)
	}
}

func TestParseSystemProxyRejectsUnsupportedExceptionWildcard(t *testing.T) {
	_, err := parseSystemProxy([]byte(`<dictionary> {
  ExceptionsList : <array> {
    0 : 10.*
  }
}`))
	if err == nil {
		t.Fatal("expected error for unsupported wildcard")
	}
}

func TestParseSystemProxyUsesSOCKSFallback(t *testing.T) {
	proxy, err := parseSystemProxy([]byte(`<dictionary> {
  HTTPEnable : 1
  HTTPProxy : web.example
  HTTPPort : 8080
  SOCKSEnable : 1
  SOCKSProxy : socks.example
  SOCKSPort : 1080
  ExceptionsList : <array> {
    0 : *.internal.example
  }
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ target, want string }{
		{"http://public.example", "http://web.example:8080"},
		{"https://public.example", "socks5://socks.example:1080"},
		{"https://x.internal.example", ""},
	} {
		request, err := http.NewRequest(http.MethodGet, test.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := proxy(request)
		if err != nil {
			t.Fatal(err)
		}
		if test.want == "" && got == nil {
			continue
		}
		if got == nil || got.String() != test.want {
			t.Errorf("proxy for %s = %v, want %s", test.target, got, test.want)
		}
	}
}

func TestParseSystemProxyRejectsUnavailableCredentials(t *testing.T) {
	for _, setting := range []string{"HTTP", "HTTPS", "SOCKS"} {
		_, err := parseSystemProxy([]byte(setting + "Enable : 1\n" + setting + "User : alice\n"))
		if err == nil {
			t.Errorf("expected error for %s credentials", setting)
		}
	}
}
