package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/search"
)

func TestOnlineASMRoneBrowsesOnlyRequestedPage(t *testing.T) {
	const (
		circle        = "Online Circle"
		voiceActor    = "Online Voice Actor"
		tag           = "耳かき"
		searchTerm    = "Harbor"
		searchTitle   = "Online Harbor"
		combinedTitle = "Combined Online Work"
	)
	var requests atomic.Int32
	var facetRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/circles/":
			facetRequests.Add(1)
			fmt.Fprintf(w, `[{"name":%q,"count":1}]`, circle)
			return
		case "/api/vas/":
			facetRequests.Add(1)
			fmt.Fprintf(w, `[{"name":%q,"count":2}]`, voiceActor)
			return
		case "/api/tags/":
			facetRequests.Add(1)
			fmt.Fprintf(w, `[{"name":%q,"count":3,"i18n":{"zh-cn":{"name":"掏耳"}}}]`, tag)
			return
		}
		requests.Add(1)
		query := r.URL.Query()
		if query.Get("order") != "release" || query.Get("sort") != "desc" {
			t.Errorf("unexpected directory request: %s", r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		page := query.Get("page")
		size := query.Get("pageSize")
		switch r.URL.Path {
		case "/api/search/$age:general$ $circle:" + circle + "$ $va:" + voiceActor + "$ $tag:" + tag + "$":
			if page != "1" || size != "2" {
				t.Errorf("unexpected combined filter page: %s", r.URL.String())
			}
			fmt.Fprintf(w, `{"works":[{"title":%q,"id":100008,"source_id":"RJ100008","age_category_string":"general"}],
				"pagination":{"currentPage":1,"pageSize":2,"totalCount":3}}`, combinedTitle)
			return
		case "/api/search/" + searchTerm + " $age:general$":
			if page != "1" || (size != "2" && size != "6") {
				t.Errorf("unexpected search page: %s", r.URL.String())
			}
			fmt.Fprintf(w, `{"works":[{"title":%q,"id":100009,"source_id":"RJ100009","age_category_string":"general"}],
				"pagination":{"currentPage":1,"totalCount":1}}`, searchTitle)
			return
		case "/api/search/Coast $age:general$":
			fmt.Fprint(w, `{"works":[
				{"title":"Fresh Coast from Source","id":100006,"source_id":"RJ100006","age_category_string":"general"},
				{"title":"Unstarted Coast","id":100011,"source_id":"RJ100011","age_category_string":"general"}
			],"pagination":{"currentPage":1,"pageSize":40,"totalCount":2}}`)
			return
		case "/api/works", "/api/search/$age:adult$", "/api/search/$-age:adult$", "/api/search/$-age:adult$ $-age:r15$":
			if page != "1" || size != "2" {
				t.Errorf("unexpected age catalog request: %s", r.URL.String())
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			age, title := "adult", "Unrestricted Catalog"
			switch r.URL.Path {
			case "/api/search/$age:adult$":
				title = "Adults Only Catalog"
			case "/api/search/$-age:adult$":
				age, title = "r15", "R15 and Below Catalog"
			case "/api/search/$-age:adult$ $-age:r15$":
				age, title = "", "General and Unrated Catalog"
			}
			fmt.Fprintf(w, `{"works":[{"title":%q,"id":100007,"source_id":"RJ100007","age_category_string":%q}],
				"pagination":{"currentPage":1,"pageSize":2,"totalCount":1}}`, title, age)
			return
		case "/api/search/$age:general$":
			if query.Get("subtitle") == "1" {
				fmt.Fprint(w, `{"works":[{"title":"Online Subtitle Work","id":100010,"source_id":"RJ100010",
					"age_category_string":"general","has_subtitle":true}],"pagination":{"currentPage":1,"pageSize":40,"totalCount":1}}`)
				return
			}
		default:
			t.Errorf("unexpected directory request: %s", r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if page == "1" && size == "40" {
			fmt.Fprint(w, `{"works":[{"title":"Latest Online Work","id":100005,"source_id":"RJ100005","age_category_string":"general"}],
				"pagination":{"currentPage":1,"pageSize":40,"totalCount":42}}`)
			return
		}
		if page == "2" && size == "100" {
			fmt.Fprint(w, `{"works":[{"title":"Clamped","id":100004,"source_id":"RJ100004","age_category_string":"general"}],
				"pagination":{"currentPage":2,"totalCount":250}}`)
			return
		}
		if size != "2" {
			t.Errorf("unexpected upstream page size: %s", size)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch page {
		case "2":
			fmt.Fprint(w, `{"works":[
				{"title":"Live <Title>","id":100001,"source_id":"RJ100001","age_category_string":"general","mainCoverUrl":"https://example.test/cover.webp"},
				{"title":"Next General Work","id":100002,"source_id":"RJ100002","age_category_string":"general"}
			],"pagination":{"currentPage":2,"pageSize":2,"totalCount":5}}`)
		case "3":
			fmt.Fprint(w, `{"works":[{"title":"Last General Work","id":100003,"source_id":"RJ100003","age_category_string":"general"}],
				"pagination":{"currentPage":3,"pageSize":2,"totalCount":5}}`)
		case "4":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected page request: %s", page)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(upstream.Close)
	cfg := config.Default(t.TempDir())
	cfg.AsmrOneBaseURLs = []string{upstream.URL}
	cfg.AuthEnabled = true
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	metadata := dlsite.Metadata{
		Workno: "RJ100006", Title: "Cached Library Work", AsmrOneID: 100006,
		AgeCategory: dlsite.AgeGeneral, CircleName: "Cached Circle", HasSubtitle: true,
		VAs: []string{"Cached Voice Actor"}, Tags: []string{"Cached Tag"},
	}
	if err := store.SaveMetadata(t.Context(), &metadata, "", true); err != nil {
		t.Fatal(err)
	}
	user, err := store.UpsertUser(t.Context(), "online-browser", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	progress := "listening"
	if _, err := store.UpsertUserState(t.Context(), user.ID, metadata.Workno, nil, nil, &progress); err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: SessionCookieName, Value: "test-online-browser"}
	if err := store.CreateSession(t.Context(), session.Value, user.ID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	index := search.Open(cfg.BlevePath())
	t.Cleanup(func() {
		if err := index.Close(); err != nil {
			t.Error(err)
		}
	})
	router := NewRouter(Dependencies{Store: store, Search: index, Cfg: cfg, Logger: log.New(io.Discard, "", 0)})
	fetchPage := func(path string) *goquery.Document {
		t.Helper()
		response := performWebRequest(router, http.MethodGet, path, false, nil, session)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d, body %s", path, response.Code, response.Body)
		}
		document, err := goquery.NewDocumentFromReader(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return document
	}

	searchParams := url.Values{"source": {"asmrone"}, "q": {searchTerm}, "page_size": {"2"}}
	suggestPath := "/ui/search/online?" + searchParams.Encode()
	unauthenticated := performWebRequest(router, http.MethodGet, suggestPath, false, nil)
	if unauthenticated.Code != http.StatusSeeOther || requests.Load() != 0 {
		t.Fatalf("anonymous suggestion request returned %d and made %d upstream requests", unauthenticated.Code, requests.Load())
	}

	home := fetchPage("/")
	if got := requests.Load(); got != 1 {
		t.Fatalf("opening the home page made %d upstream requests, want one", got)
	}
	if got := home.Find(".work-card-open[data-live-source=asmrone] .work-card-title").Text(); got != "Latest Online Work" {
		t.Fatalf("opening the home page rendered live title %q", got)
	}
	if _, err := store.GetWorkDetail(t.Context(), "RJ100005", 1); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("opening the home page must not import the work: %v", err)
	}
	if got := home.Find("#filter-source option[selected]").AttrOr("value", ""); got != "asmrone" {
		t.Fatalf("home page selected source = %q, want asmrone", got)
	}
	if got := home.Find("[data-page-tab=works]").AttrOr("data-home-url", ""); !strings.Contains(got, "source=asmrone") {
		t.Fatalf("home navigation lost the active online source in %q", got)
	}
	for _, selector := range []string{
		"#filter-source", "#filter-age", "#filter-progress",
		`#filter-circle[data-dropdown-search] option[value="Online Circle"][data-count="1"]`,
		`#filter-va[data-dropdown-search] option[value="Online Voice Actor"][data-count="2"]`,
		`#filter-tag option[value="耳かき"][data-count="3"]`,
		`#catalog-filters a[href*="subtitle_only=1"]`,
	} {
		if home.Find(selector).Length() != 1 {
			t.Fatalf("online home is missing filter %s", selector)
		}
	}
	if got := home.Find(`#filter-tag option[value="耳かき"]`).Text(); got != "掏耳" {
		t.Fatalf("tag display name = %q", got)
	}
	if home.Find(`#filter-circle option[value="Cached Circle"]`).Length() != 0 {
		t.Fatal("online filters unexpectedly included a local library option")
	}
	combined := url.Values{"source": {"asmrone"}, "page_size": {"2"}, "circle": {circle}, "va": {voiceActor}, "tag": {tag}}
	filtered := fetchPage("/?" + combined.Encode())
	if got := filtered.Find(".work-card-open[data-live-source=asmrone] .work-card-title").Text(); got != combinedTitle {
		t.Fatalf("combined online filters rendered %q, want %q", got, combinedTitle)
	}
	next, err := url.Parse(filtered.Find(".pagination a").Last().AttrOr("href", ""))
	if err != nil || next.Query().Get("page") != "2" || next.Query().Get("circle") != circle ||
		next.Query().Get("va") != voiceActor || next.Query().Get("tag") != tag {
		t.Fatalf("combined filters lost from the next page link: %v (%v)", next, err)
	}
	subtitleFilter := home.Find(`#catalog-filters a[href*="subtitle_only=1"]`).AttrOr("href", "")
	if got := fetchPage(subtitleFilter).Find(".work-card-open[data-live-source=asmrone] .work-card-title").Text(); got != "Online Subtitle Work" {
		t.Fatalf("subtitle filter rendered %q", got)
	}
	if got := fetchPage("/?" + searchParams.Encode()).Find(".work-card-open[data-live-source=asmrone] .work-card-title").Text(); got != searchTitle {
		t.Fatalf("online search rendered %q", got)
	}
	progressQuery := url.Values{"source": {"asmrone"}, "q": {"Coast"}, "progress": {progress}}
	progressCards := fetchPage("/?" + progressQuery.Encode()).Find(".work-card-open[data-live-source=asmrone] .work-card-title")
	if progressCards.Length() != 1 || progressCards.Text() != "Fresh Coast from Source" {
		t.Fatalf("local progress filter rendered %d online cards with titles %q", progressCards.Length(), progressCards.Text())
	}
	suggestions := performWebRequest(router, http.MethodGet, suggestPath, false, nil, session)
	var payload struct {
		Items []struct {
			Title  string        `json:"title"`
			Workno string        `json:"workno"`
			Source db.WorkSource `json:"live_source"`
		} `json:"items"`
	}
	if err := json.Unmarshal(suggestions.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode suggestions: %v", err)
	}
	if suggestions.Code != http.StatusOK || len(payload.Items) != 1 || payload.Items[0].Title != searchTitle ||
		payload.Items[0].Workno != "RJ100009" || payload.Items[0].Source != db.ASMRoneSource {
		t.Fatalf("unexpected online suggestions: %d %+v", suggestions.Code, payload.Items)
	}
	for _, workno := range []string{"RJ100008", "RJ100009", "RJ100010"} {
		if _, err := store.GetWorkDetail(t.Context(), workno, user.ID); !errors.Is(err, db.ErrNotFound) {
			t.Errorf("filtering or searching must not import %s: %v", workno, err)
		}
	}

	document := fetchPage("/?source=asmrone&page=2&page_size=2")
	cards := document.Find(".work-card")
	card := cards.First()
	if cards.Length() != 2 || card.Find(".work-card-title").Text() != "Live <Title>" ||
		cards.Last().Find(".work-card-title").Text() != "Next General Work" {
		t.Fatalf("unexpected online cards, got %d with titles %q", cards.Length(), cards.Find(".work-card-title").Text())
	}
	if next := document.Find(".pagination a").Last().AttrOr("href", ""); !strings.Contains(next, "page=3") ||
		!strings.Contains(next, "age=general") {
		t.Fatalf("the next page should keep the general results, got %q", next)
	}
	if got := card.Find(".work-card-open").AttrOr("data-live-source", ""); got != "asmrone" {
		t.Fatalf("drawer source = %q", got)
	}
	if got := card.Find(".work-cover img").AttrOr("src", ""); got != "https://example.test/cover.webp" {
		t.Fatalf("live cover URL = %q", got)
	}
	var favorite struct {
		Source string `json:"live_source"`
		Cover  string `json:"cover_url"`
	}
	if err := json.Unmarshal([]byte(card.Find(".card-favorite").AttrOr("data-work", "")), &favorite); err != nil {
		t.Fatal(err)
	}
	if favorite.Source != "asmrone" || favorite.Cover != "https://example.test/cover.webp" {
		t.Fatalf("unexpected online favorite: %+v", favorite)
	}
	if _, err := store.GetWorkDetail(t.Context(), "RJ100001", 1); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("browsing must not import the work: %v", err)
	}

	lastPage := fetchPage("/?source=asmrone&page=3&page_size=2")
	if got := lastPage.Find(".work-card-title").Text(); got != "Last General Work" {
		t.Fatalf("last page of general results has titles %q", got)
	}
	if lastPage.Find(".pagination a[href*='page=4']").Length() != 0 {
		t.Fatal("the last page of filtered results should have no next page")
	}
	failedPage := fetchPage("/?source=asmrone&page=4&page_size=2")
	if failedPage.Find("#filter-source").Length() != 1 || failedPage.Find(".empty-state[role=alert]").Length() != 1 {
		t.Fatal("upstream failure should leave the source navigation and retry visible")
	}
	clampedPage := fetchPage("/?source=asmrone&page=2&page_size=150")
	if got := clampedPage.Find(".pagination input[name=page]").AttrOr("max", ""); got != "3" {
		t.Fatalf("jump bound for 250 works at 100 per page = %q, want 3", got)
	}
	if next := clampedPage.Find(".pagination a").Last().AttrOr("href", ""); !strings.Contains(next, "page=3&page_size=100") {
		t.Fatalf("next page with missing upstream page size = %s", next)
	}
	ageCases := []struct {
		age   string
		title string
	}{
		{age: "all", title: "Unrestricted Catalog"},
		{age: "r18", title: "Adults Only Catalog"},
		{age: "r15", title: "R15 and Below Catalog"},
		{age: "sfw_unrated", title: "General and Unrated Catalog"},
	}
	for _, test := range ageCases {
		document := fetchPage("/?source=asmrone&page_size=2&age=" + test.age)
		if got := document.Find(".work-card-title").Text(); got != test.title {
			t.Errorf("age %q rendered titles %q, want %q", test.age, got, test.title)
		}
	}
	if got, want := int(requests.Load()), 10+len(ageCases); got != want {
		t.Fatalf("made %d upstream requests for %d viewed pages", got, want)
	}
	if got := facetRequests.Load(); got != 3 {
		t.Fatalf("fetched ASMR.one filter options %d times, want one request per kind", got)
	}
}
