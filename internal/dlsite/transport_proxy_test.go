package dlsite

import (
	"net/http"
	"runtime"
	"testing"
)

func TestTransportUsesEnvironmentProxyWhenNoExplicitProxy(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("http_proxy", "")
		t.Setenv("https_proxy", "")
		t.Setenv("no_proxy", "")
	}
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:8080")
	t.Setenv("NO_PROXY", "excluded.example")
	transport, err := BuildHTTPTransport("")
	if err != nil {
		t.Fatal(err)
	}
	if transport.Proxy == nil {
		t.Fatal("expected automatic proxy selection")
	}
	for _, test := range []struct {
		url  string
		want string
	}{
		{"https://example.com/", "http://proxy.example:8080"},
		{"https://excluded.example/", ""},
	} {
		request, err := http.NewRequest(http.MethodGet, test.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		proxy, err := transport.Proxy(request)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if proxy != nil {
			got = proxy.String()
		}
		if got != test.want {
			t.Errorf("proxy for %s = %q, want %q", test.url, got, test.want)
		}
	}
}

func TestTransportExplicitProxyOverridesEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://environment.example:8080")
	transport, err := BuildHTTPTransport("http://explicit.example:8080")
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := transport.Proxy(request)
	if err != nil {
		t.Fatal(err)
	}
	if proxy == nil || proxy.String() != "http://explicit.example:8080" {
		t.Fatalf("unexpected proxy: %v", proxy)
	}
}
