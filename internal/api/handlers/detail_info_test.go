package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/web/views"
)

func TestWorkSeriesRetriesOnlyFailuresAndAppliesRating(t *testing.T) {
	var archiveHits, recovered atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/api/workInfo/RJ000001":
			body = `{"id":1,"source_id":"RJ000001","title":"Work one","age_category_string":"general"}`
		case "/api/workInfo/RJ000002":
			body = `{"id":2,"source_id":"RJ000002","title":"Hidden","age_category_string":"adult"}`
		case "/api/workInfo/RJ000003":
			if recovered.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			body = `{"id":3,"source_id":"RJ000003","title":"Work three","age_category_string":"general"}`
		case "/api/workInfo/RJ000004":
			w.WriteHeader(http.StatusNotFound)
			return
		default:
			if !strings.HasPrefix(r.URL.Path, "/home/fsr/=/title_id/SRI0000123456/order/release_d/") ||
				!strings.Contains(r.URL.EscapedPath(), "options%5B15%5D/NM/from/work.series/page/1/") {
				t.Errorf("unexpected request %s", r.URL)
			}
			archiveHits.Add(1)
			body = `<ul id="search_result_img_box">
				<li data-component="search-result-item" data-list_item_product_id="RJ000001"></li>
				<li data-component="search-result-item" data-list_item_product_id="RJ000002"></li>
				<li data-component="search-result-item" data-list_item_product_id="RJ000003"></li>
				<li data-component="search-result-item" data-list_item_product_id="RJ000004"></li></ul>`
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cfg := config.Default(t.TempDir())
	cfg.DLsiteBaseURL = server.URL
	cfg.AsmrOneBaseURLs = []string{server.URL}
	cfg.AsmrOneIntervalSec = 0.001
	handler := API{Cfg: cfg}
	load := func(extra string) seriesResponse {
		t.Helper()
		const address = "/api/works/RJ000001/series?section=home&source=asmrone&series=SRI0000123456&page=1"
		request := httptest.NewRequest(http.MethodGet, address+extra, nil)
		request.SetPathValue("workno", "RJ000001")
		response := httptest.NewRecorder()
		handler.WorkSeries(response, request)
		var result seriesResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
			t.Fatalf("series response %d %s, %v", response.Code, response.Body, err)
		}
		return result
	}
	page := load("")
	if len(page.Entries) != 2 || page.Entries[0].Work.Title != "Work one" || page.Entries[1].Workno != "RJ000003" || !page.Entries[1].Failed {
		t.Fatalf("series page = %#v", page)
	}
	retry := load("&retry=RJ000003")
	if len(retry.Entries) != 1 || retry.Entries[0].Work.Title != "Work three" || archiveHits.Load() != 1 {
		t.Fatalf("retry = %#v, archives loaded = %d", retry, archiveHits.Load())
	}
	recovered.Store(0)
	const query = "?source=asmrone&series=SRI0000123456&series_name=Sample&series_section=home&q=three&sort_desc=true"
	request := httptest.NewRequest(http.MethodGet, "/"+query, nil)
	for _, policy := range []string{"", "retry", "reuse"} {
		request.Header.Set("X-Otoha-Catalog", policy)
		page := views.CatalogData{Query: handler.CatalogQuery(request)}
		values := page.Query.Values()
		if values.Get("series_name") != "Sample" || values.Get("series_section") != "home" || page.Query.Reset().Values().Has("series") {
			t.Fatalf("series filters lost or reset failed: %s", values.Encode())
		}
		if err := handler.catalogPage(request, cfg.Snapshot(), &page); err != nil {
			t.Fatal(err)
		}
		if policy == "" {
			if len(page.Works) != 0 || len(page.FailedWorks) != 1 || page.FailedWorks[0] != "RJ000003" {
				t.Fatalf("unverified members leaked: %+v", page)
			}
		} else if len(page.Works) != 1 || page.Works[0].Workno != "RJ000003" || len(page.FailedWorks) != 0 {
			t.Fatalf("wrong %s result: %+v", policy, page)
		}
	}
	if archiveHits.Load() != 2 || recovered.Load() != 2 {
		t.Fatalf("unnecessary archive (%d) or member (%d) lookups", archiveHits.Load(), recovered.Load())
	}
}

func TestAnnouncementAndEditionCreditsUseSpecificStorefront(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/girls/announce/=/product_id/RJ000001.html":
			body = `<link rel="canonical" href="https://www.dlsite.com/girls/announce/=/product_id/RJ000001.html"><div class="work_parts_area">原文</div>`
		case "/home/api/=/product.json":
			if r.URL.Query().Get("locale") != "ja_JP" || r.URL.Query().Get("workno") != "RJ000001" {
				t.Errorf("unexpected credits query %s", r.URL)
			}
			body = `[{"workno":"RJ000002","maker_name":"wrong"},{"workno":"RJ000001","creaters":{"music_by":[{"name":"Music"}]}}]`
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cfg := config.Default(t.TempDir())
	cfg.DLsiteBaseURL = server.URL
	handler := API{Cfg: cfg}
	for _, tc := range []struct {
		action http.HandlerFunc
		query  string
		want   string
		code   int
	}{
		{handler.WorkIntroduction, "section=girls&preview=1", "原文", 200},
		{handler.WorkIntroduction, "section=..", "无效", 400},
		{handler.WorkCredits, "section=home&source=asmrone", "Music", 200},
		{handler.WorkCredits, "section=home&source=asmr18&category=invalid", "无效", 400},
	} {
		request := httptest.NewRequest(http.MethodGet, "/api/works/RJ000001/?"+tc.query, nil)
		request.SetPathValue("workno", "RJ000001")
		response := httptest.NewRecorder()
		tc.action(response, request)
		if response.Code != tc.code || !strings.Contains(response.Body.String(), tc.want) || strings.Contains(response.Body.String(), "wrong") {
			t.Errorf("%s received %d %s", tc.query, response.Code, response.Body)
		}
	}
}

func TestSeriesAcrossCategoriesRespectsAgeAndExplicitSection(t *testing.T) {
	api := API{Cfg: config.Default(t.TempDir())}
	for _, tc := range []struct {
		extra, want string
	}{
		{"age=all", ""},
		{"age=r18", ""},
		{"age=general&category=boys", "allages"},
		{"age=all&category=girls", "girls"},
		{"age=r18&category=allages", "boys"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/?source=asmr18&series=slug&"+tc.extra, nil)
		if current := api.CatalogQuery(req); current.Category != tc.want {
			t.Errorf("%s category = %q, want %q", tc.extra, current.Category, tc.want)
		}
	}
}

func TestWorkReleaseDateOnlyReturnsRequestedEditionDate(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/maniax/api/=/product.json" || r.URL.Query().Get("workno") != "RJ000123" {
			t.Errorf("unexpected provider lookup %s", r.URL)
		}
		const body = `[{"workno":"RJ000122","regist_date":"2024-01-01"},{"workno":"RJ000123","regist_date":"2025-03-04 00:00:00","work_name":"should stay private"}]`
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cfg := config.Default(t.TempDir())
	cfg.DLsiteBaseURL = server.URL
	handler := API{Cfg: cfg}
	for _, workno := range []string{"rj000123", "BJ000123", "RJ01", "../RJ000123"} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.SetPathValue("workno", workno)
		response := httptest.NewRecorder()
		handler.WorkReleaseDate(response, request)
		if workno != "rj000123" {
			if response.Code != http.StatusBadRequest {
				t.Errorf("%s accepted: %s", workno, response.Body)
			}
			continue
		}
		var result map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result) != 2 || result["workno"] != "RJ000123" || result["release_date"] != "2025-03-04" {
			t.Errorf("unexpected date response %s", response.Body)
		}
	}
	if requests.Load() != 1 {
		t.Errorf("expected one metadata lookup, got %d", requests.Load())
	}
}
