package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/web/views"
)

func TestMixedFiltersRetryOnlyFailedMembersInPlace(t *testing.T) {
	query := views.CatalogQuery{
		Options:   db.ListWorksOptions{Source: db.ASMR18Source, Circle: "studio", VA: "voice", Tag: "rain"},
		ExtraTags: []string{"outdoor"},
	}
	page := views.CatalogData{
		Query: query,
		VAs:   []views.CatalogFacet{{Name: "声优", Value: "voice"}},
		Tags:  []views.CatalogFacet{{Name: "雨", Value: "rain"}, {Name: "户外", Value: "outdoor"}},
	}
	for _, id := range []string{"first", "offline", "other", "gone", "last"} {
		page.Works = append(page.Works, db.Work{Workno: id, SourceURL: id, CoverURL: "cover"})
	}
	if !needsVerification(query) {
		t.Fatal("combined circle, voice and tags must verify credits")
	}
	lookup := func(_ context.Context, ref string) (*dlsite.Metadata, error) {
		item := &dlsite.Metadata{Workno: ref, VAs: []string{"声优"}, Tags: []string{"雨", "户外"}}
		switch ref {
		case "offline":
			return nil, errors.New("temporary")
		case "other":
			item.Tags = []string{"雨"}
		case "gone":
			return nil, dlsite.ErrWorkNotFound
		}
		return item, nil
	}
	failed := filterMembers(t.Context(), &page, nil, lookup)
	if !slices.Equal(failed, []string{"offline"}) || page.Works[2].Workno != "" || page.Works[3].Workno != "" {
		t.Fatalf("unexpected retry candidates %v or matches %+v", failed, page.Works)
	}
	failed = filterMembers(t.Context(), &page, failed, func(_ context.Context, ref string) (*dlsite.Metadata, error) {
		if ref != "offline" {
			t.Errorf("retried %q", ref)
		}
		return &dlsite.Metadata{Workno: ref, VAs: []string{"声优"}, Tags: []string{"户外", "雨"}}, nil
	})
	if len(failed) != 0 || page.Works[1].Workno != "offline" || page.Works[1].CoverURL != "cover" {
		t.Fatalf("retry lost order or cover: %+v", page.Works)
	}
	query.Options.Circle, query.Options.VA = "", ""
	if needsVerification(query) {
		t.Fatal("native intersection should not request individual works")
	}
}

func TestCatalogCacheRetainsUnfilteredSlotsAndEvictsOldPages(t *testing.T) {
	var cache catalogPageCache
	now := time.Now()
	works := []db.Work{{Workno: "A"}, {Workno: "B"}}
	cache.put(catalogPage{key: "page", created: now, works: works})
	works[0].Workno = ""
	got, ok := cache.get("page")
	if !ok || got.works[0].Workno != "A" {
		t.Fatal("filtering mutated cached page")
	}
	got.works[1].Workno = ""
	if next, _ := cache.get("page"); next.works[1].Workno != "B" {
		t.Fatal("retry mutated cached page")
	}
	cache.put(catalogPage{key: "expired", created: now.Add(-onlineFacetLifetime)})
	if _, ok := cache.get("expired"); ok {
		t.Fatal("expired page was reused")
	}
	for i := range cachedCatalogLimit {
		cache.put(catalogPage{key: string(rune('a' + i)), created: now})
	}
	if _, ok := cache.get("page"); ok {
		t.Fatal("old page should have been evicted")
	}
}

func TestAgePreferenceIsScopedAndExplicitFiltersTakePrecedence(t *testing.T) {
	api := managementTestAPI(t)
	for _, tc := range []struct {
		user       int64
		path, mode string
	}{
		{1, "/", "all"}, {2, "/", "general"}, {1, "/?age=r15", "r15"},
	} {
		r := httptest.NewRequestWithContext(WithUser(t.Context(), &db.User{ID: tc.user}), http.MethodGet, tc.path, nil)
		r.AddCookie(&http.Cookie{Name: "otoha_age_1", Value: "all"})
		if got := api.CatalogQuery(r).Options.AgeMode; got != tc.mode {
			t.Errorf("user %d on %s: age = %q, want %q", tc.user, tc.path, got, tc.mode)
		}
	}
}
