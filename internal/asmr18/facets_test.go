package asmr18

import (
	"html"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestFetchFacetOptionsKeepsUpstreamValuesAndCounts(t *testing.T) {
	const encoded = "%e4%b8%ad%e4%ba%95"
	const body = `
<aside><a href="/cv/sidebar/">Sidebar</a></aside>
<main id="main">
  <a href="/cv/` + encoded + `/"><span>中井</span><span>(1,234)</span></a>
  <a href="/cv/` + encoded + `/">Duplicate</a>
  <a href="/cv/another/">Another</a>
  <a href="/cv/name%2Fother/">Encoded separator</a>
  <a href="/cv/%2e%2e/">Traversal</a>
  <a href="/circle/wrong-kind/">Unrelated archive</a>
  <a href="https://example.test/cv/remote/">External archive</a>
</main>`
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != BaseURL+"/cv/" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return responseFor(r, http.StatusOK, body), nil
	})}}

	got, err := client.FetchFacetOptions(t.Context(), "va")
	want := []FacetOption{
		{Value: encoded, Label: "中井", Count: 1234},
		{Value: "another", Label: "Another"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("options = %+v, err = %v; want %+v", got, err, want)
	}
}

func TestBrowseFacetKeepsMixedWorkCategoriesAndArchivePagination(t *testing.T) {
	const slug = "%e4%b8%ad%e4%ba%95"
	const body = `
<head><link rel="next" href="/allages/page/3/"></head>
<main id="main">
  <div class="post-list">
    <a href="/allages/rj000001/">General work</a>
    <a href="/girls/rj000002/">Restricted work</a>
  </div>
  <a class="page larger" href="/cv/` + slug + `/page/3/">3</a>
</main>`
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != BaseURL+"/cv/"+slug+"/page/2/" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return responseFor(r, http.StatusOK, body), nil
	})}}

	page, err := client.BrowseFacet(t.Context(), "va", slug, "", 2)
	if err != nil || !page.HasNext || len(page.Works) != 2 {
		t.Fatalf("page = %+v, err = %v; want both works and the next archive page", page, err)
	}
	if page.Works[0].AgeCategory != dlsite.AgeGeneral || page.Works[0].SourceURL != BaseURL+"/allages/rj000001/" ||
		page.Works[1].AgeCategory != dlsite.AgeR18 || page.Works[1].SourceURL != BaseURL+"/girls/rj000002/" {
		t.Fatalf("work category lost: %+v", page.Works)
	}
}

func TestBrowseFacetRejectsUnsafeValuesBeforeNetwork(t *testing.T) {
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})}}
	for _, value := range []string{"https://example.test/tag/", ".", "%2e%2e", "name%5cother", "%252e", "%00", "name?x=1"} {
		if _, err := client.BrowseFacet(t.Context(), "tag", value, "", 1); err == nil {
			t.Errorf("accepted unsafe facet value %q", value)
		}
	}
}

func TestSearchRequiresMatchingKeywordOnNextPage(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantNext bool
		want     int
	}{
		{
			name:     "next search page",
			body:     `<body class="search-results"><main id="main"><div class="post-list"><a href="/allages/rj000001/">Title</a><a href="/boys/rj000002/">Wrong category</a></div><a rel="next" href="/page/3/?s=sleep+sound&amp;category_name=allages">Next</a></main></body>`,
			wantNext: true,
			want:     1,
		},
		{
			name: "unrelated query",
			body: `<body class="search-results"><main id="main"><div class="post-list"><a href="/allages/rj000001/">Title</a></div><a rel="next" href="/page/3/?s=unrelated&amp;category_name=allages">Other</a></main></body>`,
			want: 1,
		},
		{
			name: "empty results",
			body: `<body class="search-no-results"><main id="main">No matches</main></body>`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != BaseURL+"/page/2/?category_name=allages&s=sleep+sound" {
					t.Fatalf("unexpected request %s", r.URL)
				}
				return responseFor(r, http.StatusOK, test.body), nil
			})}}
			page, err := client.Search(t.Context(), "sleep sound", "allages", 2)
			if err != nil || page.HasNext != test.wantNext || len(page.Works) != test.want {
				t.Fatalf("page = %+v, error = %v", page, err)
			}
		})
	}
}

func TestBrowseFacetAcceptsEmptyCategoryArchive(t *testing.T) {
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != BaseURL+"/genre/example/?category_name=allages" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return responseFor(r, http.StatusOK, `<main id="main"><div class="post-list"></div></main>`), nil
	})}}
	page, err := client.BrowseFacet(t.Context(), "tag", "example", "allages", 1)
	if err != nil || page.HasNext || len(page.Works) != 0 {
		t.Fatalf("page = %+v, error = %v; want empty archive", page, err)
	}
}

func TestBrowseFilteredKeepsEveryConditionAcrossPages(t *testing.T) {
	tests := []struct {
		name     string
		keyword  string
		query    url.Values
		dropped  string
		wantNext bool
	}{
		{
			name: "combined taxonomy query",
			query: url.Values{
				"category_name": {"allages"}, "circle": {"crescendo"}, "cv": {"中井みのる"}, "tag": {"asmr"},
			},
			wantNext: true,
		},
		{
			name:    "keyword within the three facets",
			keyword: "理容室",
			query: url.Values{
				"category_name": {"allages"}, "circle": {"crescendo"}, "cv": {"中井みのる"},
				"tag": {"asmr"}, "s": {"理容室"},
			},
			wantNext: true,
		},
		{
			name: "next link drops a facet",
			query: url.Values{
				"category_name": {"allages"}, "circle": {"crescendo"}, "cv": {"中井みのる"}, "tag": {"asmr"},
			},
			dropped: "tag",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nextQuery := make(url.Values, len(test.query))
			for key, values := range test.query {
				if key != test.dropped {
					nextQuery[key] = values
				}
			}
			next := html.EscapeString("/page/3/?" + nextQuery.Encode())
			const cards = `<div class="post-list"><a href="/allages/rj01752865/">理容室こころ</a><a href="/girls/rj000002/">Other category</a></div>`
			body := `<body class="search-results"><main id="main">` + cards + `<a rel="next" href="` + next + `">Next</a></main></body>`
			wantURL := BaseURL + "/page/2/?" + test.query.Encode()
			requests := 0
			client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Method != http.MethodGet || r.URL.String() != wantURL {
					t.Fatalf("unexpected request %s %s; want GET %s", r.Method, r.URL, wantURL)
				}
				return responseFor(r, http.StatusOK, body), nil
			})}}
			page, err := client.BrowseFiltered(t.Context(), CatalogFilters{
				Category: "allages", Circle: "crescendo", VA: "%e4%b8%ad%e4%ba%95%e3%81%bf%e3%81%ae%e3%82%8b",
				Tag: "asmr", Keyword: test.keyword,
			}, 2)
			if err != nil || requests != 1 || page.HasNext != test.wantNext || len(page.Works) != 1 ||
				page.Works[0].Workno != "RJ01752865" {
				t.Fatalf("requests = %d, page = %+v, error = %v", requests, page, err)
			}
		})
	}
}

func TestBrowseFilteredAcceptsEmptyIntersection(t *testing.T) {
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != BaseURL+"/?category_name=allages&circle=crescendo&cv=unrelated" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return responseFor(r, http.StatusOK, `<body class="category-allages"><main id="main"><div class="post-list"></div></main></body>`), nil
	})}}
	page, err := client.BrowseFiltered(t.Context(), CatalogFilters{
		Category: "allages", Circle: "crescendo", VA: "unrelated",
	}, 1)
	if err != nil || page.HasNext || len(page.Works) != 0 {
		t.Fatalf("page = %+v, error = %v; want empty intersection", page, err)
	}
}

func TestBrowseFilteredRejectsTaxonomyOperators(t *testing.T) {
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})}}
	for _, slug := range []string{"one+two", "one%2ctwo"} {
		t.Run(slug, func(t *testing.T) {
			if _, err := client.BrowseFiltered(t.Context(), CatalogFilters{
				Circle: "crescendo", Tag: slug,
			}, 1); err == nil {
				t.Fatal("accepted an operator inside a taxonomy value")
			}
		})
	}
}

func TestTagIntersectionUsesNativeQueryAndRejectsOperators(t *testing.T) {
	requests := 0
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != BaseURL+"/page/2/?category_name=allages&tag=asmr%2Bforest%2Brain" {
			t.Fatalf("unexpected URL: %s", r.URL)
		}
		return responseFor(r, http.StatusOK, `<main id="main"><div class="post-list"><a href="/allages/rj01752865/">Rain</a></div></main>`), nil
	})}}
	filters := CatalogFilters{Tag: "rain", ExtraTags: []string{"asmr", "forest"}, Category: "allages"}
	page, err := client.BrowseFiltered(t.Context(), filters, 2)
	if err != nil || len(page.Works) != 1 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
	for _, slug := range []string{"a+b", "one%2Ctwo", "two%20words", "../bad", "foo%2Fbar"} {
		filters.ExtraTags = []string{slug}
		if _, err := client.BrowseFiltered(t.Context(), filters, 1); err == nil {
			t.Errorf("expected rejection of %q", slug)
		}
	}
	if requests != 1 {
		t.Fatalf("made %d requests, expected one", requests)
	}
}
