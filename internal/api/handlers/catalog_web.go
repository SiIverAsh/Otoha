package handlers

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/web/views"
	"github.com/a-h/templ"
)

const (
	catalogPageSize    = 30
	catalogPageLimit   = 200
	catalogRecentLimit = 8
)

// CatalogQuery reads the catalog controls and defaults from a web request.
func (a *API) CatalogQuery(r *http.Request) views.CatalogQuery {
	values := r.URL.Query()
	source, _ := parseWorkSource(values.Get("source"))
	opts := a.listWorkOptions(r, source)
	if opts.PageSize <= 0 || opts.PageSize > catalogPageLimit {
		opts.PageSize = catalogPageSize
	}
	if opts.Page <= 0 || opts.Page > math.MaxInt/opts.PageSize {
		opts.Page = 1
	}
	if !views.IsCatalogSort(opts.SortBy) {
		opts.SortBy = "release_date"
	}
	if !views.IsCatalogAge(opts.AgeMode) {
		opts.AgeMode = "general"
	}
	view := values.Get("view")
	if view == "" {
		if cookie, err := r.Cookie("otoha_view"); err == nil {
			view = cookie.Value
		}
	}
	if view != "table" {
		view = "grid"
	}
	query := views.CatalogQuery{Query: strings.TrimSpace(values.Get("q")), View: view, Options: opts}
	if r.URL.Path == "/" && !values.Has("source") && !query.HasFilters() {
		query.Options.Source = db.ASMRoneSource
	}
	if query.Online() {
		query.Options.StorageID = 0
		if id := strings.TrimSpace(values.Get("series")); id != "" {
			query.SeriesID = id
			query.SeriesName = strings.TrimSpace(values.Get("series_name"))
			query.SeriesSection = values.Get("series_section")
			query.Options.SortBy = "release_date"
		}
		if opts.Tag != "" {
			for _, tag := range values["extra_tag"] {
				if tag != "" && tag != opts.Tag && !slices.Contains(query.ExtraTags, tag) {
					query.ExtraTags = append(query.ExtraTags, tag)
				}
			}
		}
		query.FacetLabel = values.Get("facet_label") == "1"
	}
	if query.Options.Source == db.ASMR18Source {
		// A series archive can span multiple categories. Retain all
		// permitted categories until the user narrows the selection.
		category := values.Get("category")
		if query.SeriesID == "" || category != "" || (opts.AgeMode != "all" && opts.AgeMode != "r18") {
			query.Category = asmr18CatalogCategory(opts.AgeMode, category)
		}
		query.Options.SubtitleOnly = false
	}
	if query.Options.Source == db.ASMRoneSource && query.Online() {
		query.Options.PageSize = min(query.Options.PageSize, 100)
		if opts.SortBy == "workno" {
			query.Options.SortBy = "release_date"
		}
	}
	return query
}

// CatalogPage renders the catalog or an index using the authenticated request.
func (a *API) CatalogPage(r *http.Request, tab string) (templ.Component, error) {
	ctx := r.Context()
	query := a.CatalogQuery(r)
	if query.Online() {
		cfg := a.Cfg.Snapshot()
		facets := a.onlineCatalogFacets(ctx, cfg, query.Options.Source)
		page := views.CatalogData{
			Query: query, Circles: facets.circles, VAs: facets.vas, Tags: facets.tags, FacetsUnavailable: facets.unavailable,
		}
		if tab != "works" {
			return views.CatalogIndex(page, tab), nil
		}
		if query.FacetLabel && !resolveCatalogFacetLabels(&page.Query, facets) {
			page.OnlineError = true
			return views.Catalog(page), nil
		}
		if err := a.catalogPage(r, cfg, &page); err != nil {
			return nil, err
		}
		return views.Catalog(page), nil
	}
	opts := query.Options
	opts.UserID = UserFromContext(ctx).ID
	circles, vas, tags, err := a.Store.ListFacets(ctx, opts.AgeMode, opts.Source)
	if err != nil {
		return nil, fmt.Errorf("read work facets: %w", err)
	}

	page := views.CatalogData{
		Query: query, Circles: localCatalogFacets(circles), VAs: localCatalogFacets(vas), Tags: localCatalogFacets(tags),
	}
	if tab != "works" {
		return views.CatalogIndex(page, tab), nil
	}

	if query.Query == "" {
		page.Works, page.Total, err = a.Store.ListWorks(ctx, opts)
		page.SearchDegraded, page.SearchWarning = a.Search.IsDegraded()
	} else {
		items, total, result, searchErr := a.searchWorks(ctx, query.Query, opts)
		if searchErr != nil {
			return nil, fmt.Errorf("search works: %w", searchErr)
		}
		page.Works, page.Total = items, total
		page.SearchDegraded, page.SearchWarning = result.Degraded, result.Warning
	}
	if err != nil {
		return nil, fmt.Errorf("list works: %w", err)
	}

	if opts.Page == 1 && !query.HasFilters() {
		page.Recent, err = a.History.ListRecent(ctx, opts.UserID, opts.AgeMode, catalogRecentLimit)
		if err != nil {
			return nil, fmt.Errorf("list recently played works: %w", err)
		}
	}
	return views.Catalog(page), nil
}

func resolveCatalogFacetLabels(query *views.CatalogQuery, facets catalogFacets) bool {
	for _, facet := range []struct {
		value   *string
		options []views.CatalogFacet
	}{
		{&query.Options.Circle, facets.circles},
		{&query.Options.VA, facets.vas},
		{&query.Options.Tag, facets.tags},
	} {
		label := *facet.value
		if label == "" || slices.ContainsFunc(facet.options, func(option views.CatalogFacet) bool { return option.Value == label }) {
			continue
		}
		index := slices.IndexFunc(facet.options, func(option views.CatalogFacet) bool { return option.Name == label })
		if index < 0 {
			return false
		}
		*facet.value = facet.options[index].Value
	}
	query.FacetLabel = false
	return true
}
