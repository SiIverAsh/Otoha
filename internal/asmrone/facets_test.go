package asmrone

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type facetRoundTripFunc func(*http.Request) (*http.Response, error)

func (f facetRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestFetchFacetOptionsUsesSourceNamesAndLocalizesLabels(t *testing.T) {
	payloads := map[string]string{
		"/api/circles/": `[{"name":"Circle","count":5}]`,
		"/api/vas/":     `[{"name":"N/A"},{"name":"Voice Actor","count":10}]`,
		"/api/tags/": `[
			{"name":"耳かき","count":30,"i18n":{"zh-cn":{"name":"掏耳"}}},
			{"name":"耳かき","count":30},
			{"name":"Environment"}
		]`,
	}
	client, err := New(Options{
		BaseURLs:    []string{"https://invalid.test", "https://valid.test/"},
		MinInterval: time.Millisecond,
		Transport: facetRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				t.Fatalf("unexpected method %s", r.Method)
			}
			body, exists := payloads[r.URL.Path]
			if !exists {
				t.Fatalf("unexpected facet path %s", r.URL.Path)
			}
			if r.URL.Host == "invalid.test" {
				body = `[{"unexpected":"object"}]`
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		kind string
		want []FacetOption
	}{
		{kind: "circle", want: []FacetOption{{Value: "Circle", Label: "Circle", Count: 5}}},
		{kind: "va", want: []FacetOption{{Value: "Voice Actor", Label: "Voice Actor", Count: 10}}},
		{kind: "tag", want: []FacetOption{
			{Value: "耳かき", Label: "掏耳", Count: 30},
			{Value: "Environment", Label: "Environment"},
		}},
	} {
		t.Run(test.kind, func(t *testing.T) {
			options, err := client.FetchFacetOptions(t.Context(), test.kind)
			if err != nil || !slices.Equal(options, test.want) {
				t.Fatalf("options = %+v, error = %v, want %+v", options, err, test.want)
			}
		})
	}
	if _, err := client.FetchFacetOptions(t.Context(), "../works"); err == nil {
		t.Fatal("invalid kind must be rejected")
	}
}

func TestSearchWorksPagePassesFacetsAndSubtitleFilter(t *testing.T) {
	const keyword = "$age:general$ $tag:耳かき$"
	client, err := New(Options{
		BaseURLs: []string{"https://upstream.test"},
		Transport: facetRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			query := r.URL.Query()
			if r.URL.Path != "/api/search/"+keyword || query.Get("page") != "2" ||
				query.Get("pageSize") != "10" || query.Get("sort") != "desc" ||
				query.Get("order") != "release" || query.Get("subtitle") != "1" {
				t.Fatalf("unexpected search request %s", r.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
				`{"works":[{"id":123456,"source_id":"RJ123456"}],"pagination":{"totalCount":11,"pageSize":10,"currentPage":2}}`,
			))}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	works, pagination, err := client.SearchWorksPage(t.Context(), keyword, 2, 10, "release", "desc", true)
	if err != nil || len(works) != 1 || works[0].Workno != "RJ123456" || pagination.TotalCount != 11 {
		t.Fatalf("search works = %+v, pagination = %+v, error = %v", works, pagination, err)
	}
	if _, _, err := client.SearchWorksPage(t.Context(), "..", 1, 10, "release", "desc", false); err == nil {
		t.Fatal("path segment must be rejected")
	}
}
