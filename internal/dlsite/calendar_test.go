package dlsite

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func calendarTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	client, err := NewClient(ClientOptions{
		BaseURL: upstream.URL, Transport: upstream.Client().Transport, MinInterval: time.Millisecond,
		MaxRetries: 2, RetryBaseDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

const calendarCard = `<div class="n_worklist_item">
<a class="work_thumb_inner"><img data-src="//img.dlsite.jp/resize/RJ123456.jpg"></a>
<div class="work_category type_SOU"></div>
<dl><dt class="work_name">
<span class="expected_date">2027年01月11日 発売予定</span>
<a href="/home/announce/=/product_id/RJ123456.html">星の声</a>
</dt><dd class="maker_name">
<a>月光</a><span class="author"><a>花</a><a>空</a><a>花</a></span>
</dd><dd class="work_text">雨と風</dd></dl></div>`

const calendarHeading = `<div id="ana_work_wrapper"><h3 class="work_update">2027年01月中旬&nbsp;発売予定作品</h3>`
const calendarPager = `<div class="global_pagination"><span class="page_no">
<strong>1</strong><a data-value="2" href="https://elsewhere.test/">2</a></span></div>`

func writeCalendarTest(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := io.WriteString(w, body); err != nil {
		t.Error(err)
	}
}

func TestCalendarReadsOnePageAndRetainsValidNeighbors(t *testing.T) {
	var attempts atomic.Int32
	client := calendarTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/home/announce/list/=/year/2027/mon/1/season/11" || r.Header.Get("Cookie") != calendarCookie {
			t.Errorf("unexpected request %v, %q", r.URL, r.Header.Get("Cookie"))
		}
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		pending := strings.NewReplacer("11日", "中旬", "RJ123456", "RJ01234567").Replace(calendarCard)
		malformed := strings.Replace(calendarCard, "11日", "31日", 1) +
			strings.Replace(calendarCard, "img.dlsite.jp", "example.org", 1) +
			strings.Replace(calendarCard, "/home/", "https://example.org/home/", 1)
		skip := strings.Replace(calendarCard, "type_SOU", "type_AMT", 1) +
			strings.Replace(calendarCard, "2027年01月11日 発売予定", "販売中", 1)
		writeCalendarTest(t, w, calendarHeading+calendarCard+malformed+skip+pending+calendarPager+"</div>")
	})
	page, err := client.FetchCalendar(t.Context(), CalendarQuery{Month: "2027-01", Section: "home", Season: 11, Page: 1})
	if err != nil || attempts.Load() != 3 || !page.HasNext || len(page.Announcements) != 2 || page.Skipped != 3 {
		t.Fatalf("page=%+v attempts=%d err=%v", page, attempts.Load(), err)
	}
	first, second := page.Announcements[0], page.Announcements[1]
	if first.Workno != "RJ123456" || first.ReleaseDate != "2027-01-11" || first.Circle != "月光" ||
		first.Description != "雨と風" || first.Age != AgeGeneral || !slices.Equal(first.Actors, []string{"花", "空"}) ||
		first.Cover != "https://img.dlsite.jp/resize/RJ123456.jpg" ||
		second.Workno != "RJ01234567" || second.ReleaseDate != "" || second.Season != 11 {
		t.Errorf("unexpected announcements %+v", page.Announcements)
	}
}

func TestCalendarRefusesInvalidPathsAndCorruptPages(t *testing.T) {
	client := calendarTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %v", r.URL)
	})
	for _, query := range []CalendarQuery{
		{Month: "2027-01", Section: "../home", Season: 1, Page: 1},
		{Month: "2027-13", Section: "home", Season: 1, Page: 1},
		{Month: "2027-01", Section: "home", Season: 31, Page: 1},
		{Month: "2027-01", Section: "home", Season: 1, Page: 101},
	} {
		if _, err := client.FetchCalendar(t.Context(), query); !errors.Is(err, ErrCalendarQuery) {
			t.Errorf("accepted %+v: %v", query, err)
		}
	}
	if _, err := client.CalendarReleased(t.Context(), "home", "RJ123456?x=y"); !errors.Is(err, ErrCalendarQuery) {
		t.Error("accepted invalid product number")
	}
	if _, err := client.FollowReleases(t.Context(), FollowQuery{
		Section: "bl", Name: "声", Kind: "circle", MakerID: "RG12345/../../",
	}); !errors.Is(err, ErrCalendarQuery) {
		t.Error("accepted invalid circle ID")
	}

	query := CalendarQuery{Month: "2027-01", Section: "home", Season: 11, Page: 1}
	month := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, body := range []string{
		"<div>Request blocked</div>",
		strings.Replace(calendarHeading, "中旬", "下旬", 1) + calendarCard,
		calendarHeading + strings.Replace(calendarCard, "11日", "10日", 1),
		calendarHeading + calendarCard + strings.Replace(calendarPager, `data-value="2"`, `data-value="3"`, 1),
		calendarHeading + calendarCard + strings.Replace(calendarPager, "<strong>1", "<strong>2", 1),
	} {
		if _, err := query.parse([]byte(body), month); err == nil {
			t.Error("accepted corrupted calendar")
		}
	}
	empty := []byte(`<div id="main_inner"><p class="title_message_only">販売予定作品はありません</p></div>`)
	if page, err := query.parse(empty, month); err != nil || len(page.Announcements) != 0 || page.HasNext {
		t.Fatalf("empty result %+v: %v", page, err)
	}
	query.Page = 2
	if _, err := query.parse(empty, month); err == nil {
		t.Error("accepted repeated empty page")
	}
}

func TestCalendarReleaseRequiresSaleNotReservation(t *testing.T) {
	for _, test := range []struct {
		name, body        string
		released, invalid bool
	}{
		{"released", `[{"workno":"RJ123456","on_sale":1,"is_reserve_work":false}]`, true, false},
		{"preorder", `[{"workno":"RJ123456","on_sale":1,"is_reserve_work":true}]`, false, false},
		{"not yet", `[{"workno":"RJ123456","on_sale":0,"is_reserve_work":false}]`, false, false},
		{"missing", `[]`, false, false},
		{"unknown status", `[{"workno":"RJ123456","on_sale":1}]`, false, true},
		{"wrong work", `[{"workno":"RJ123457","on_sale":1,"is_reserve_work":false}]`, false, true},
		{"unreadable", "null", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := calendarTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/girls/api/=/product.json" || r.URL.Query().Get("workno") != "RJ123456" ||
					r.URL.Query().Get("locale") != "ja_JP" {
					t.Errorf("unexpected location %v", r.URL)
				}
				writeCalendarTest(t, w, test.body)
			})
			released, err := client.CalendarReleased(t.Context(), "girls", "RJ123456")
			if released != test.released || (err != nil) != test.invalid {
				t.Fatalf("released=%t err=%v", released, err)
			}
		})
	}
}

const followResult = `<div id="search_result_list" class="loading_display_open">
<div data-component="search-result-list">
<div data-component="search-result-item" data-list_item_product_id="RJ123456">
<a data-component="search-result-title-link" href="/aix/work/=/product_id/RJ123456.html">夜空</a>
<div class="maker_name"><a href="/girls/circle/profile/=/maker_id/RG00001.html">月 光</a>
<span class="author"><a>花</a></span></div>
<span class="sales_date">販売日:&nbsp;2026年12月1日</span></div></div></div>`

func TestFollowUsesExactCreditedNameAndVerifiedMaker(t *testing.T) {
	var requests atomic.Int32
	client := calendarTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			if !strings.HasSuffix(r.URL.Path, "/maker_id/RG00001.html") {
				t.Errorf("expected profile, got %s", r.URL.Path)
			}
			writeCalendarTest(t, w, `<div class="prof_maker_name">Another maker</div>`)
		case 2:
			if !strings.HasPrefix(r.URL.EscapedPath(), "/girls/fsr/=/keyword/%22%E6%9C%88+%E5%85%89%22/") {
				t.Errorf("bad keyword encoding %s", r.URL.EscapedPath())
			}
			writeCalendarTest(t, w, followResult)
		}
	})
	q := FollowQuery{Kind: "circle", Name: "月 光", Section: "girls", MakerID: "RG00001"}
	releases, err := client.FollowReleases(t.Context(), q)
	if err != nil || requests.Load() != 2 || len(releases) != 1 || releases[0].Section != "aix" ||
		releases[0].Age != AgeR18 || releases[0].ReleaseDate != "2026-12-01" {
		t.Fatalf("releases=%+v err=%v", releases, err)
	}
	q = FollowQuery{Kind: "va", Name: "花", Section: "girls"}
	for _, test := range []struct {
		from, to string
		count    int
		invalid  bool
	}{
		{"花", "花子", 0, false},
		{"花", "花", 1, false},
		{"夜空", `夜空<span class="expected_date">発売予定</span>`, 0, false},
		{"RJ123456.html", "RJ234567.html", 0, true},
		{"/aix/", "https://example.org/aix/", 0, true},
		{"loading_display_open", "challenge", 0, true},
	} {
		got, err := q.parseFollow([]byte(strings.Replace(followResult, test.from, test.to, 1)))
		if len(got) != test.count || (err != nil) != test.invalid {
			t.Errorf("replacement %q: got %+v, err=%v", test.to, got, err)
		}
	}
}
