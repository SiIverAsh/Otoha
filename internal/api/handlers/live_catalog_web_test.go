package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
)

func TestOnlineASMR18CategoryHonorsAgeFilter(t *testing.T) {
	a := &API{Cfg: config.Default(t.TempDir())}
	for _, test := range []struct {
		query string
		want  string
	}{
		{query: "", want: "allages"},
		{query: "&category=boys", want: "allages"},
		{query: "&age=general&category=girls&page=2", want: "allages"},
		{query: "&age=sfw_unrated&category=boys&page=2", want: "allages"},
		{query: "&age=r15&category=girls&page=2", want: "allages"},
		{query: "&age=all&category=girls", want: "girls"},
		{query: "&age=r18&category=allages", want: "boys"},
		{query: "&age=r18&category=girls", want: "girls"},
		{query: "&age=all&category=../../", want: "allages"},
	} {
		t.Run(test.query, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/?source=asmr18"+test.query, nil)
			query := a.CatalogQuery(request)
			if !query.Online() || query.Category != test.want || query.Values().Get("category") != test.want {
				t.Fatalf("catalog = %+v, want online category %s", query, test.want)
			}
		})
	}
}

func TestOnlineASMR18RetainsCombinedFilters(t *testing.T) {
	a := &API{Cfg: config.Default(t.TempDir())}
	for _, keyword := range []string{"", "ASMR"} {
		t.Run("keyword="+keyword, func(t *testing.T) {
			values := url.Values{
				"source": {"asmr18"}, "age": {"general"}, "category": {"allages"}, "page": {"2"},
				"circle": {"studio"}, "va": {"voice"}, "tag": {"asmr"}, "facet_label": {"1"},
			}
			if keyword != "" {
				values.Set("q", keyword)
			}
			request := httptest.NewRequest(http.MethodGet, "/?"+values.Encode(), nil)
			query := a.CatalogQuery(request)
			got := query.Values()
			for name := range values {
				if got.Get(name) != values.Get(name) {
					t.Errorf("catalog %s = %q, want %q", name, got.Get(name), values.Get(name))
				}
			}
		})
	}
}

func TestOnlineASMRoneClampsCatalogSizeToUpstreamLimit(t *testing.T) {
	a := &API{Cfg: config.Default(t.TempDir())}
	request := httptest.NewRequest(http.MethodGet, "/?source=asmrone&page=2&page_size=150", nil)
	query := a.CatalogQuery(request)
	if !query.Online() || query.Options.PageSize != 100 || query.Values().Get("page_size") != "100" {
		t.Fatalf("catalog = %+v, want page size capped at 100", query)
	}
}
