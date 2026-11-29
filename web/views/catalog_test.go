package views

import (
	"net/url"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/db"
)

func TestASMR18CatalogRendersOnlineFacetValuesAndWorkCategory(t *testing.T) {
	data := CatalogData{
		Query: CatalogQuery{
			Query:    "Wind",
			Category: "girls",
			Options: db.ListWorksOptions{
				Source: db.ASMR18Source, AgeMode: "all", Page: 1, PageSize: 40,
				Circle: "%E7%A4%BE", VA: "actor", Tag: "soft",
			},
		},
		Circles:       []CatalogFacet{{Name: "サークル", Value: "%E7%A4%BE", Count: 3}},
		VAs:           []CatalogFacet{{Name: "声優", Value: "actor", Count: 1}},
		Tags:          []CatalogFacet{{Name: "優しい", Value: "soft", Count: 4}},
		Works:         []db.Work{{Workno: "RJ000001", Title: "Wind", SourceURL: "https://asmr18.fans/allages/rj000001/"}},
		OnlineHasNext: true,
	}
	var result strings.Builder
	if err := topbar(Shell{Query: data.Query}, false).Render(t.Context(), &result); err != nil {
		t.Fatal(err)
	}
	if err := Catalog(data).Render(t.Context(), &result); err != nil {
		t.Fatal(err)
	}
	document, err := goquery.NewDocumentFromReader(strings.NewReader(result.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{
		`#filter-source-category option[value="girls"][selected]`,
		"#filter-progress", "#filter-circle", "#filter-va", "#filter-tag",
		`#filter-circle option[value="%E7%A4%BE"][selected]`,
		`#filter-va option[value="actor"][selected]`,
		`#filter-tag option[value="soft"][selected]`,
		`#catalog-filters button[disabled][title*="字幕"]`,
		`.work-card-open[data-live-source="asmr18"][data-live-category="allages"]`,
	} {
		if document.Find(selector).Length() != 1 {
			t.Errorf("ASMR18 catalog is missing filter %s", selector)
		}
	}
	if label := document.Find("#filter-circle option[selected]").Text(); label != "サークル" {
		t.Errorf("selected online circle label = %q", label)
	}
	if favorite := document.Find(".card-favorite").AttrOr("data-work", ""); !strings.Contains(favorite, `"live_category":"allages"`) {
		t.Errorf("favorite did not keep the original work category: %s", favorite)
	}
	next, err := url.Parse(document.Find(".pagination a").AttrOr("href", ""))
	if err != nil {
		t.Fatal(err)
	}
	params := next.Query()
	if params.Get("page") != "2" || params.Get("q") != "Wind" {
		t.Errorf("next page did not preserve the search: %s", next)
	}
	for name, want := range map[string]string{"circle": "%E7%A4%BE", "va": "actor", "tag": "soft"} {
		if got := params.Get(name); got != want {
			t.Errorf("next page %s = %q, want %q", name, got, want)
		}
		if got := document.Find(`#search-form input[name="`+name+`"]`).AttrOr("value", ""); got != want {
			t.Errorf("search form %s = %q, want %q", name, got, want)
		}
	}
}
