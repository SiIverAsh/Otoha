package handlers

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/stream"
	"github.com/SiIverAsh/otoha/web/views"
)

func calendarClient(cfg config.Config) (*dlsite.Client, error) {
	tr, err := stream.PooledTransport(cfg.ScraperProxy)
	if err != nil {
		return nil, err
	}
	return dlsite.NewClient(dlsite.ClientOptions{
		BaseURL: cfg.DLsiteBaseURL, UserAgent: cfg.ScraperUserAgent, Transport: tr,
		MinInterval:    time.Duration(cfg.ScraperIntervalSec * float64(time.Second)),
		RequestTimeout: 10 * time.Second, MaxRetries: 2,
	})
}

func calendarError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, dlsite.ErrCalendarQuery) {
		writeErr(w, http.StatusBadRequest, "请检查分区、月份、旬、页码或作品编号")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeErr(w, http.StatusGatewayTimeout, "请求超时")
		return
	}
	// Upstream URLs can include creator names or proxy credentials.
	slog.WarnContext(r.Context(), "calendar request failed", "path", r.URL.Path)
	writeErr(w, http.StatusBadGateway, "暂时无法读取源站内容，请稍后重试")
}

// ReleaseCalendar returns a single verified page of voice announcements.
func (a *API) ReleaseCalendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	page, pageErr := strconv.Atoi(q.Get("page"))
	season, seasonErr := strconv.Atoi(q.Get("season"))
	if pageErr != nil || seasonErr != nil {
		calendarError(w, r, dlsite.ErrCalendarQuery)
		return
	}
	client, err := calendarClient(a.Cfg.Snapshot())
	if err != nil {
		calendarError(w, r, err)
		return
	}
	result, err := client.FetchCalendar(r.Context(), dlsite.CalendarQuery{
		Month: q.Get("month"), Section: q.Get("section"), Season: season, Page: page,
	})
	if err != nil {
		calendarError(w, r, err)
		return
	}
	age := a.effectiveAgeMode(r)
	result.Announcements = slices.DeleteFunc(result.Announcements, func(item dlsite.Announcement) bool {
		return !catalogAgeVisible(age, item.Age)
	})
	writeJSON(w, http.StatusOK, result)
}

// CalendarReleased checks the actual sale state of one bookmarked edition.
func (a *API) CalendarReleased(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	client, err := calendarClient(a.Cfg.Snapshot())
	if err != nil {
		calendarError(w, r, err)
		return
	}
	q := r.URL.Query()
	released, err := client.CalendarReleased(r.Context(), q.Get("section"), q.Get("workno"))
	if err != nil {
		calendarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"released": released})
}

// FollowUpdates checks a single DLsite storefront in isolation.
func (a *API) FollowUpdates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	client, err := calendarClient(a.Cfg.Snapshot())
	if err != nil {
		calendarError(w, r, err)
		return
	}
	q := r.URL.Query()
	entries, err := client.FollowReleases(r.Context(), dlsite.FollowQuery{
		Section: q.Get("section"), Kind: q.Get("kind"), Name: q.Get("name"), MakerID: q.Get("maker"),
	})
	if err != nil {
		calendarError(w, r, err)
		return
	}
	age := a.effectiveAgeMode(r)
	entries = slices.DeleteFunc(entries, func(item dlsite.FollowRelease) bool {
		return !catalogAgeVisible(age, item.Age)
	})
	writeJSON(w, http.StatusOK, entries)
}

type followSourceEntry struct {
	Workno      string `json:"workno"`
	Title       string `json:"title"`
	Age         int    `json:"age_category"`
	Category    string `json:"category"`
	ReleaseDate string `json:"release_date"`
}

type followSourcePage struct {
	Archive string              `json:"archive"`
	Works   []followSourceEntry `json:"works"`
	HasNext bool                `json:"has_next"`
}

func (p *followSourcePage) appendWork(item *dlsite.Metadata, age string) {
	if !catalogAgeVisible(age, item.AgeCategory) {
		return
	}
	p.Works = append(p.Works, followSourceEntry{
		Workno: item.Workno, Title: item.Title, Age: item.AgeCategory,
		Category:    views.OnlineWorkCategory(db.Work{SourceURL: item.SourceURL}),
		ReleaseDate: item.ReleaseDate,
	})
}

type followArchive struct {
	source              db.WorkSource
	kind, name, id, age string
	page                int
}

// FollowSource fetches a fresh archive page in native addition order.
func (a *API) FollowSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	ref := followArchive{
		source: db.WorkSource(q.Get("source")), kind: q.Get("kind"),
		name: strings.TrimSpace(q.Get("name")), id: q.Get("archive"), page: page,
		age: a.effectiveAgeMode(r),
	}
	if err != nil || page < 1 || page > 5 || (ref.kind != "circle" && ref.kind != "va") ||
		(ref.source != db.ASMRoneSource && ref.source != db.ASMR18Source) || ref.name == "" ||
		len(ref.name) > 1024 || strings.ContainsFunc(ref.name, unicode.IsControl) || len(ref.id) > 4096 {
		writeErr(w, http.StatusBadRequest, "请检查关注音源、社团或声优及页码")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), onlineCatalogTimeout)
	defer cancel()
	result, err := a.readFollowSource(ctx, ref)
	if err != nil {
		calendarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *API) readFollowSource(ctx context.Context, ref followArchive) (followSourcePage, error) {
	cfg := a.Cfg.Snapshot()
	result := followSourcePage{Archive: ref.id, Works: []followSourceEntry{}}
	if ref.source == db.ASMRoneSource {
		client, err := newCatalogASMRone(cfg)
		if err != nil {
			return result, err
		}
		page, err := client.FollowedWorks(ctx, ref.kind, ref.name, ref.id, ref.page)
		if err != nil {
			return result, err
		}
		result.Archive, result.HasNext = page.Archive, page.HasNext
		for _, item := range page.Works {
			result.appendWork(item, ref.age)
		}
		return result, nil
	}

	client, err := newCatalogASMR18(cfg)
	if err != nil {
		return result, err
	}
	if result.Archive == "" {
		facets := a.onlineCatalogFacets(ctx, cfg, db.ASMR18Source)
		query := views.CatalogQuery{}
		if ref.kind == "circle" {
			query.Options.Circle = ref.name
		} else {
			query.Options.VA = ref.name
		}
		if !resolveCatalogFacetLabels(&query, facets) {
			return result, errors.New("ASMR18 follow archive missing")
		}
		result.Archive = cmp.Or(query.Options.Circle, query.Options.VA)
	}
	page, err := client.BrowseFacet(ctx, ref.kind, result.Archive, "", ref.page)
	if err != nil {
		return result, err
	}
	result.HasNext = page.HasNext
	for i := range page.Works {
		result.appendWork(&page.Works[i], ref.age)
	}
	return result, nil
}
