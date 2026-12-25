package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestReleaseCalendarExplicitAgeAcrossStorefronts(t *testing.T) {
	for _, section := range []string{"maniax", "girls", "bl"} {
		t.Run(section, func(t *testing.T) {
			const card = `<div class="n_worklist_item">
				<div class="work_category type_SOU"></div><span class="expected_date">2027年3月2日 発売予定</span>
				<div class="work_name"><a href="/%s/announce/=/product_id/%s.html">空</a></div>
				<span class="%s"></span></div>`
			body := `<div id="ana_work_wrapper"><h3 class="work_update">2027年03月上旬</h3>` +
				fmt.Sprintf(card, section, "RJ100001", "icon_GEN") +
				fmt.Sprintf(card, section, "RJ100002", "icon_R15") +
				fmt.Sprintf(card, section, "RJ100003", "icon_ADL") +
				fmt.Sprintf(card, section, "RJ100004", "icon_R18") + "</div>"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/"+section+"/announce/list/=/year/2027/mon/3/season/01" {
					t.Errorf("unexpected calendar path %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if _, err := io.WriteString(w, body); err != nil {
					t.Error(err)
				}
			}))
			defer upstream.Close()
			cfg := config.Default(t.TempDir())
			cfg.DLsiteBaseURL = upstream.URL
			api := &API{Cfg: cfg}
			query := "/api/calendar?month=2027-03&season=1&page=1&section=" + section
			for _, tc := range []struct {
				age, preference string
				want            []string
			}{
				{"r18", "general", []string{"RJ100003", "RJ100004"}},
				{"general", "all", []string{"RJ100001"}},
				{"r15", "all", []string{"RJ100001", "RJ100002"}},
			} {
				req := httptest.NewRequest(http.MethodGet, query+"&age="+tc.age, nil)
				req.AddCookie(&http.Cookie{Name: "otoha_age_1", Value: tc.preference})
				rec := httptest.NewRecorder()
				api.ReleaseCalendar(rec, req)
				var page dlsite.CalendarPage
				if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK ||
					page.Skipped != 0 || len(page.Announcements) != len(tc.want) {
					t.Fatalf("age=%s response=%s err=%v", tc.age, rec.Body, err)
				}
				for i, work := range page.Announcements {
					if work.Section != section || work.Workno != tc.want[i] || (tc.age == "r18" && work.Age != dlsite.AgeR18) {
						t.Errorf("age=%s, unexpected announcement %+v", tc.age, work)
					}
				}
			}
		})
	}
}

func TestCalendarAndFollowAPIPreserveAgeAndIdentity(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/home/announce/list/=/year/2027/mon/3/season/01":
			body = `<div id="ana_work_wrapper"><h3 class="work_update">2027年03月上旬</h3>
				<div class="n_worklist_item">
				<div class="work_category type_SOU"></div><span class="expected_date">2027年3月2日 発売予定</span>
				<div class="work_name"><a href="/home/announce/=/product_id/RJ123456.html">空</a></div>
				<span class="icon_R15"></span></div></div>`
		case "/api/circles/7/works":
			body = `{"works":[
				{"id":1,"title":"晴","age_category_string":"general","circle":{"id":7}},
				{"id":2,"title":"月","age_category_string":"adult","circle":{"id":7}}],
				"pagination":{"currentPage":1,"pageSize":30,"totalCount":2}}`
		case "/home/api/=/product.json":
			body = `[{"workno":"RJ123456","on_sale":1,"is_reserve_work":false}]`
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	cfg := config.Default(t.TempDir())
	cfg.DLsiteBaseURL = upstream.URL
	cfg.AsmrOneBaseURLs = []string{upstream.URL}
	api := &API{Cfg: cfg}
	const query = "/api/calendar?month=2027-03&season=1&page=1&section=home"
	for _, test := range []struct {
		age   string
		count int
	}{
		{"general", 0}, {"r15", 1}, {"all", 1}, {"r18", 0},
	} {
		rec := httptest.NewRecorder()
		api.ReleaseCalendar(rec, httptest.NewRequest(http.MethodGet, query+"&age="+test.age, nil))
		var page dlsite.CalendarPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK ||
			len(page.Announcements) != test.count || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("age=%s response=%s err=%v", test.age, rec.Body, err)
		}
	}
	rec := httptest.NewRecorder()
	api.FollowSource(rec, httptest.NewRequest(http.MethodGet,
		"/api/calendar/source?source=asmrone&kind=circle&name=Moon&archive=7&page=1", nil))
	var result followSourcePage
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Archive != "7" ||
		len(result.Works) != 1 || result.Works[0].Workno != "RJ000001" {
		t.Errorf("follow response=%s err=%v", rec.Body, err)
	}
	rec = httptest.NewRecorder()
	api.CalendarReleased(rec, httptest.NewRequest(http.MethodGet,
		"/api/calendar/released?workno=RJ123456&section=home", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"released\":true}\n" {
		t.Errorf("release response=%s", rec.Body)
	}
}

func TestCalendarAPIInvalidRequestsFailBeforeNetwork(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.DLsiteBaseURL = "https://example.invalid"
	api := &API{Cfg: cfg}
	for _, test := range []struct {
		call   http.HandlerFunc
		params string
	}{
		{api.ReleaseCalendar, "month=2027-01&section=home&season=11&page=0"},
		{api.ReleaseCalendar, "month=2027-01&section=home&season=11&page=one"},
		{api.CalendarReleased, "section=../home&workno=RJ123456"},
		{api.FollowUpdates, "section=maniax&kind=tag&name=Voice"},
		{api.FollowSource, "source=asmr18&kind=va&name=Voice&page=6"},
		{api.FollowSource, "source=other&kind=circle&name=Voice&page=1"},
	} {
		rec := httptest.NewRecorder()
		test.call(rec, httptest.NewRequest(http.MethodGet, "/api/calendar?"+test.params, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("query=%s code=%d response=%s", test.params, rec.Code, rec.Body)
		}
	}
}
