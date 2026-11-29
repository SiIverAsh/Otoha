package asmr18

import (
	"net/http"
	"strings"
	"testing"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestBrowseRequestsOnlyTheSelectedCatalogPage(t *testing.T) {
	const body = `
<div id="main">
  <div class="post-list">
    <a href="/girls/RJ000001/?from=catalog">
      <div class="post-list-image">
        <img src="https://img.dlsite.jp/work.webp" alt="Image title">
        <div class="post-list-time">2026年11月28日4時</div>
      </div>
      <span> Catalog title </span>
    </a>
    <a href="https://asmr18.fans/girls/rj000001/">Duplicate title</a>
    <a href="/allages/rj000002/">Other category</a>
    <a href="https://external.test/girls/rj000003/">External site</a>
    <a href="/girls/rj00123456/">
      <img data-src="https://img.dlsite.jp@unsafe.test/cover" src="javascript:cover" alt="Alternative title">
    </a>
  </div>
  <section class="post-list"><a href="/girls/rj000004/">Recommended</a></section>
  <a class="next page-numbers" href="/girls/page/3/">Next</a>
</div>
<a href="/girls/rj000005/">Sidebar</a>`
	var requests int
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != BaseURL+"/girls/page/2/" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return responseFor(r, http.StatusOK, body), nil
	})}}

	page, err := client.Browse(t.Context(), "girls", 2)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || !page.HasNext || len(page.Works) != 2 {
		t.Fatalf("requests = %d, page = %+v", requests, page)
	}
	first, second := page.Works[0], page.Works[1]
	if first.Workno != "RJ000001" || first.Title != "Catalog title" || first.Source != "asmr18" ||
		first.SourceURL != BaseURL+"/girls/rj000001/" || first.CoverURL != "https://img.dlsite.jp/work.webp" ||
		first.AgeCategory != dlsite.AgeR18 || first.ReleaseDate != "" || first.CreateDate != "" {
		t.Fatalf("unexpected first work: %+v", first)
	}
	if second.Workno != "RJ00123456" || second.Title != "Alternative title" || second.CoverURL != "" {
		t.Fatalf("unexpected second work: %+v", second)
	}
}

func TestBrowseFollowsOnlyNextPageInSelectedCategory(t *testing.T) {
	const works = `<div class="post-list"><a href="/allages/rj000001/">General</a><a href="/girls/rj000002/">Other category</a></div>`
	tests := []struct {
		name       string
		pagination string
		wantNext   bool
	}{
		{
			name:       "numbered next page",
			pagination: `<a class="page larger" href="/allages/page/3/">3</a>`,
			wantNext:   true,
		},
		{
			name:       "different category",
			pagination: `<a class="nextpostslink" rel="next" href="/girls/page/3/">Next</a>`,
		},
		{
			name:       "non-consecutive page",
			pagination: `<a class="next page-numbers" href="/allages/page/4/">4</a>`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != BaseURL+"/allages/page/2/" {
					t.Fatalf("unexpected request %s", r.URL)
				}
				return responseFor(r, http.StatusOK, `<main id="main">`+works+test.pagination+`</main>`), nil
			})}}
			page, err := client.Browse(t.Context(), "allages", 2)
			if err != nil {
				t.Fatal(err)
			}
			if page.HasNext != test.wantNext || len(page.Works) != 1 || page.Works[0].AgeCategory != dlsite.AgeGeneral {
				t.Fatalf("page = %+v, want one all-ages work and HasNext=%t", page, test.wantNext)
			}
		})
	}
}

func TestBrowseDistinguishesEmptyCatalogFromUnrecognizedContent(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr bool
		want    int
	}{
		{
			name:    "primary list",
			content: `<main id="main"><div class="post-list"><a href="/allages/rj000001/">Title</a></div></main>`,
			want:    1,
		},
		{
			name:    "empty catalog",
			content: `<main id="main"><div class="no-results">None</div></main>`,
		},
		{
			name:    "missing primary list",
			content: `<main id="main"><a href="/allages/rj000001/">Related work</a></main>`,
			wantErr: true,
		},
		{
			name:    "no recognized work links",
			content: `<main id="main"><div class="post-list"><a href="/articles/other/">Other page</a></div></main>`,
			wantErr: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != BaseURL+"/allages/" {
					t.Fatalf("unexpected request %s", r.URL)
				}
				return responseFor(r, http.StatusOK, test.content), nil
			})}}
			page, err := client.Browse(t.Context(), "allages", 1)
			if test.wantErr {
				if err == nil || !strings.Contains(err.Error(), "no recognizable work cards") {
					t.Fatalf("page = %+v, error = %v; want a catalog error", page, err)
				}
				return
			}
			if err != nil || len(page.Works) != test.want || page.HasNext {
				t.Fatalf("page = %+v, error = %v", page, err)
			}
			if test.want > 0 && page.Works[0].AgeCategory != dlsite.AgeGeneral {
				t.Fatalf("all-ages card has unexpected rating: %+v", page.Works[0])
			}
		})
	}
}

func TestBrowseRejectsInvalidLocationBeforeRequesting(t *testing.T) {
	client := &Client{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})}}
	if _, err := client.Browse(t.Context(), "../other", 1); err == nil {
		t.Fatal("accepted invalid category")
	}
	if _, err := client.Browse(t.Context(), "girls", 0); err == nil {
		t.Fatal("accepted invalid page")
	}
}
