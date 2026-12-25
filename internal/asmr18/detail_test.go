package asmr18

import (
	"net/http"
	"slices"
	"testing"
)

func TestCreditsAndSeriesRetainOriginalSlugWithoutFetchingMedia(t *testing.T) {
	client := NewWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.EscapedPath() {
		case "/allages/rj000001/":
			return responseFor(req, 200, `<h1>Ocean</h1><div id="post-tag">
				<a href="https://example.com/series/invalid/">Other</a>
				<a href="/series/%E6%B5%B7/">海</a>
				<a href="/cv/a/">A</a><a href="/cv/a/">A</a>
				<a href="/illustrator/b/">B</a><a href="/music/c/">C</a>
				<a href="/scenario/d/">D</a></div>`), nil
		case "/series/%E6%B5%B7/page/2/":
			return responseFor(req, 200, `<div id="main"><div class="post-list">
			<a href="/allages/rj000002/"><span>海 2</span></a></div></div>`), nil
		default:
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		}
	}), 0)
	credits, err := client.FetchCredits(t.Context(), BaseURL+"/allages/rj000001/")
	if err != nil {
		t.Fatal(err)
	}
	if credits.SeriesID != "%E6%B5%B7" || credits.SeriesName != "海" || !slices.Equal(credits.VAs, []string{"A"}) ||
		!slices.Equal(credits.Illusts, []string{"B"}) || !slices.Equal(credits.Musics, []string{"C"}) ||
		!slices.Equal(credits.Scenarios, []string{"D"}) {
		t.Fatalf("incorrect work credits: %+v", credits)
	}
	page, err := client.BrowseSeries(t.Context(), credits.SeriesID, 2)
	if err != nil || len(page.Works) != 1 || page.Works[0].Workno != "RJ000002" {
		t.Errorf("series archive = %+v, %v", page, err)
	}
	for _, bad := range []string{"%2e%2E", "x%2fy", "x%252fy", "https://example.com/"} {
		if _, err := client.BrowseSeries(t.Context(), bad, 1); err == nil {
			t.Errorf("accepted invalid slug %s", bad)
		}
	}
}

func TestCreditsRejectRedirectedEditionAndCategory(t *testing.T) {
	for _, path := range []string{"/allages/rj000002/", "/boys/rj000001/"} {
		client := NewWithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := `<link rel="canonical" href="` + BaseURL + path + `"><h1>Wrong edition</h1><div id="post-tag"></div>`
			return responseFor(req, http.StatusOK, body), nil
		}), 0)
		if _, err := client.FetchCredits(t.Context(), BaseURL+"/allages/rj000001/"); err == nil {
			t.Errorf("accepted mismatching edition %q", path)
		}
	}
}
