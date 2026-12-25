package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func historyDocument(t *testing.T, api *API, path string) *goquery.Document {
	t.Helper()
	ctx := WithUser(t.Context(), &db.User{ID: 1})
	request := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
	page, err := api.ManagementPage(request, "history")
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	if err := page.Render(ctx, &body); err != nil {
		t.Fatal(err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body.String()))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestHistoryDefaultsToLastSessionOfEachWorkAndRetainsSessionView(t *testing.T) {
	api := managementTestAPI(t)
	seedWebHistory(t, api, 1, 1, "RJ123456", "First", dlsite.AgeGeneral)
	seedWebHistory(t, api, 2, 1, "RJ123457", "Hidden", dlsite.AgeR18)
	now := time.Now()
	day := now.Format(time.DateOnly)
	for range webHistoryLimit {
		if _, err := api.Store.DB().ExecContext(t.Context(),
			"INSERT INTO listen_history (user_id, workno, started_at, last_at, listened) VALUES (1, 'RJ123456', ?, ?, 1)",
			now.Unix(), now.Unix()); err != nil {
			t.Fatal(err)
		}
	}

	path := "/history?age=general&day=" + day + "&week=" + day + "&release_order=desc"
	doc := historyDocument(t, api, path)
	resume := doc.Find("button[data-action='resume-history']")
	var entry db.HistoryEntry
	if err := json.Unmarshal([]byte(resume.AttrOr("data-entry", "")), &entry); err != nil {
		t.Fatal(err)
	}
	if resume.Length() != 1 || entry.ID != webHistoryLimit+2 || doc.Find(".pagination").Length() != 0 {
		t.Fatalf("expected one latest entry, got %d rows, first = %+v", resume.Length(), entry)
	}
	if !strings.Contains(doc.Find(".filter-strip").Text(), "全年龄") ||
		!strings.Contains(doc.Find("[data-clear-history]").AttrOr("hx-confirm", ""), "标签") {
		t.Fatal("history should name the age filter and explain local history clearing")
	}
	remove := doc.Find("tbody [hx-delete]")
	if !strings.Contains(remove.AttrOr("hx-delete", ""), "delete_scope=work") || remove.AttrOr("hx-confirm", "") == "" {
		t.Fatal("work deletion must have explicit scope and confirmation")
	}
	sessions := historyDocument(t, api, path+"&history_view=sessions")
	if sessions.Find("button[data-action='resume-history']").Length() != webHistoryLimit {
		t.Fatal("session mode must paginate all visible sessions")
	}
	for _, target := range []struct{ selector, attribute string }{
		{".pagination a", "href"},
		{".activity-cell[href]", "href"},
		{".weekly-chart a", "href"},
		{"tbody [hx-delete]", "hx-delete"},
	} {
		link := sessions.Find(target.selector).AttrOr(target.attribute, "")
		parsed, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		values := parsed.Query()
		if values.Get("history_view") != "sessions" || values.Get("age") != "general" ||
			values.Get("release_order") != "desc" || values.Get("day") != day || values.Has("delete_scope") {
			t.Fatalf("state lost on %s: %s", target.selector, link)
		}
	}
}

func TestHistoryLocalFilterPreservesControlsAndCanBeCleared(t *testing.T) {
	api := managementTestAPI(t)
	const keyword = "A_100% & <B>"
	seedWebHistory(t, api, 1, 1, "RJ123456", keyword, dlsite.AgeGeneral)
	seedWebHistory(t, api, 2, 1, "RJ123457", "Other", dlsite.AgeGeneral)
	seedWebHistory(t, api, 3, 1, "RJ123458", keyword, dlsite.AgeR18)
	seedWebHistory(t, api, 4, 2, "RJ123459", keyword, dlsite.AgeGeneral)
	for range webHistoryLimit {
		if _, err := api.Store.DB().ExecContext(t.Context(),
			"INSERT INTO listen_history (user_id, workno, started_at, last_at) VALUES (1, 'RJ123456', 2, 2)"); err != nil {
			t.Fatal(err)
		}
	}
	path := "/history?age=general&q=library&history_view=sessions&release_order=desc&page=2&local_filter="
	doc := historyDocument(t, api, path+url.QueryEscape("  "+keyword+"  "))
	if doc.Find("tbody [data-action='resume-history']").Length() != 1 ||
		doc.Find("tbody [data-action='open-work']").AttrOr("data-workno", "") != "RJ123456" {
		t.Fatal("the local filter was not applied before pagination")
	}
	filter := doc.Find("form.local-filter")
	if filter.Find("input[name=local_filter]").Length() != 1 || filter.Find("input[type=search]").AttrOr("value", "") != keyword ||
		filter.Find("input[name=page]").Length() != 0 || filter.Find("input[name=q]").AttrOr("value", "") != "library" {
		t.Fatal("the local filter must reset pagination independently from catalog search")
	}
	for _, selector := range []string{".pagination form", ".filter-strip form"} {
		if doc.Find(selector+" input[name=local_filter]").AttrOr("value", "") != keyword {
			t.Fatalf("lost local filter in %s", selector)
		}
	}
	for _, target := range []struct{ selector, attribute string }{
		{".pagination a", "href"},
		{"tbody [hx-delete]", "hx-delete"},
		{".local-filter a", "href"},
	} {
		link := doc.Find(target.selector).AttrOr(target.attribute, "")
		parsed, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		query := parsed.Query()
		if query.Get("history_view") != "sessions" || query.Get("release_order") != "desc" ||
			query.Get("age") != "general" || query.Get("q") != "library" {
			t.Fatalf("lost history state in %s", link)
		}
		if target.selector == ".local-filter a" {
			if query.Has("local_filter") || query.Has("page") {
				t.Fatalf("clear filter did not reset results: %s", link)
			}
		} else if query.Get("local_filter") != keyword {
			t.Fatalf("lost local filter in %s", link)
		}
	}
	empty := historyDocument(t, api, path+"missing")
	if empty.Find("tbody button").Length() != 0 || !strings.Contains(empty.Find("tbody").Text(), "missing") {
		t.Fatal("the empty state should show the unmatched keyword")
	}
}

func TestWebHistoryDeleteScopeIsExplicit(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  int
		code  int
	}{
		{"", 1, http.StatusOK},
		{"history_view=works", 1, http.StatusOK},
		{"delete_scope=work", 0, http.StatusOK},
		{"delete_scope=work&delete_scope=invalid", 2, http.StatusBadRequest},
		{"delete_scope=invalid", 2, http.StatusBadRequest},
	} {
		t.Run(tc.query, func(t *testing.T) {
			api := managementTestAPI(t)
			for id := int64(1); id <= 2; id++ {
				seedWebHistory(t, api, id, 1, "RJ123456", "One", dlsite.AgeGeneral)
			}
			ctx := WithUser(t.Context(), &db.User{ID: 1})
			request := httptest.NewRequest(http.MethodDelete, "/ui/history/2?"+tc.query, nil).WithContext(ctx)
			request.SetPathValue("id", "2")
			recorder := httptest.NewRecorder()
			api.DeleteWebHistory(recorder, request)
			_, total, err := api.History.ListHistory(ctx, 1, "all", 1, 10)
			if err != nil || recorder.Code != tc.code || total != tc.want {
				t.Fatalf("status = %d, remaining sessions = %d, err = %v", recorder.Code, total, err)
			}
		})
	}
}
