package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/stream"
	"github.com/SiIverAsh/otoha/web/views"
)

const onlineCatalogTimeout = 20 * time.Second

func asmr18CatalogCategory(age, requested string) string {
	switch age {
	case "all":
		if requested == "boys" || requested == "girls" {
			return requested
		}
	case "r18":
		if requested == "girls" {
			return requested
		}
		return "boys"
	}
	return "allages"
}

func asmrOneAgeSearch(mode string) string {
	switch mode {
	case "all":
		return ""
	case "r18":
		return "$age:adult$"
	case "r15":
		return "$-age:adult$"
	case "sfw_unrated":
		return "$-age:adult$ $-age:r15$"
	default:
		return "$age:general$"
	}
}

func fetchOnlinePage(ctx context.Context, cfg config.Config, data *views.CatalogData) {
	ctx, cancel := context.WithTimeout(ctx, onlineCatalogTimeout)
	defer cancel()
	query := data.Query
	var err error
	if query.Options.Source == db.ASMR18Source {
		data.Works, data.OnlineHasNext, err = browseASMR18(ctx, cfg, query)
	} else {
		data.Works, data.OnlinePageCount, err = browseASMRone(ctx, cfg, query)
	}
	if err != nil {
		slog.WarnContext(ctx, "could not load online catalog page", "source", query.Options.Source, "page", query.Options.Page, "error", err)
		data.OnlineError = true
	}
}

func (a *API) addCatalogProgress(ctx context.Context, data *views.CatalogData) error {
	query := data.Query
	data.Works = slices.DeleteFunc(data.Works, func(work db.Work) bool {
		return work.Workno == "" || slices.Contains(data.FailedWorks, work.Workno)
	})
	if len(data.Works) == 0 || (query.Options.Progress == "" && query.View != "table") {
		return nil
	}
	worknos := make([]string, 0, len(data.Works))
	for _, work := range data.Works {
		worknos = append(worknos, work.Workno)
	}
	progress, err := a.Store.ListWorkProgress(ctx, UserFromContext(ctx).ID, worknos)
	if err != nil {
		return fmt.Errorf("read online work progress: %w", err)
	}
	visible := data.Works[:0]
	for _, work := range data.Works {
		work.Progress = progress[work.Workno]
		if query.Options.Progress == "" || query.Options.Progress == work.Progress {
			visible = append(visible, work)
		}
	}
	data.Works = visible
	return nil
}

func newCatalogASMRone(cfg config.Config) (*asmrone.Client, error) {
	tr, err := stream.PooledTransport(cfg.ScraperProxy)
	if err != nil {
		return nil, err
	}
	return asmrone.New(asmrone.Options{
		BaseURLs:     cfg.AsmrOneBaseURLs,
		Locale:       cfg.ScraperLocale,
		UserAgent:    cfg.ScraperUserAgent,
		ProxyURL:     cfg.ScraperProxy,
		MinInterval:  time.Duration(cfg.AsmrOneIntervalSec * float64(time.Second)),
		StickyMirror: true,
		Transport:    tr,
	})
}

func asmrOneCatalogSearch(query views.CatalogQuery) (string, error) {
	opts := query.Options
	terms := make([]string, 0, 5)
	if query.Query != "" {
		terms = append(terms, query.Query)
	}
	if age := asmrOneAgeSearch(opts.AgeMode); age != "" {
		terms = append(terms, age)
	}
	for _, facet := range []struct{ kind, value string }{
		{"circle", opts.Circle}, {"va", opts.VA}, {"tag", opts.Tag},
	} {
		if facet.value == "" {
			continue
		}
		if strings.ContainsRune(facet.value, '$') || strings.ContainsFunc(facet.value, unicode.IsControl) {
			return "", fmt.Errorf("invalid ASMR.one %s filter", facet.kind)
		}
		terms = append(terms, "$"+facet.kind+":"+facet.value+"$")
	}
	for _, tag := range query.ExtraTags {
		if strings.ContainsRune(tag, '$') || strings.ContainsFunc(tag, unicode.IsControl) {
			return "", fmt.Errorf("invalid ASMR.one tag filter")
		}
		terms = append(terms, "$tag:"+tag+"$")
	}
	return strings.Join(terms, " "), nil
}

func browseASMRone(ctx context.Context, cfg config.Config, query views.CatalogQuery) ([]db.Work, int, error) {
	client, err := newCatalogASMRone(cfg)
	if err != nil {
		return nil, 0, err
	}
	search, err := asmrOneCatalogSearch(query)
	if err != nil {
		return nil, 0, err
	}
	opts := query.Options
	order := "release"
	switch opts.SortBy {
	case "created_at":
		order = "create_date"
	case "rating":
		order = "rate_average_2dp"
	case "dl_count":
		order = "dl_count"
	}
	direction := "asc"
	if opts.SortDesc {
		direction = "desc"
	}
	var entries []*dlsite.Metadata
	var pagination asmrone.PaginationInfo
	if search != "" {
		entries, pagination, err = client.SearchWorksPage(ctx, search, opts.Page, opts.PageSize, order, direction, opts.SubtitleOnly)
	} else {
		entries, pagination, err = client.FetchWorksPage(ctx, opts.Page, opts.PageSize, order, direction, opts.SubtitleOnly)
	}
	if err != nil {
		return nil, 0, err
	}
	pageSize := pagination.PageSize
	if pageSize <= 0 {
		pageSize = opts.PageSize
	}
	pageCount := 1 + (max(1, pagination.TotalCount)-1)/pageSize
	works := make([]db.Work, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if _, exists := seen[entry.Workno]; exists || !catalogAgeVisible(opts.AgeMode, entry.AgeCategory) ||
			(opts.SubtitleOnly && !entry.HasSubtitle) {
			continue
		}
		seen[entry.Workno] = struct{}{}
		works = append(works, catalogWork(*entry))
	}
	return works, pageCount, nil
}

func newCatalogASMR18(cfg config.Config) (*asmr18.Client, error) {
	tr, err := stream.PooledTransport(cfg.ScraperProxy)
	if err != nil {
		return nil, err
	}
	return asmr18.NewWithTransport(tr, asmr18.DefaultInterval), nil
}

func browseASMR18(ctx context.Context, cfg config.Config, query views.CatalogQuery) ([]db.Work, bool, error) {
	client, err := newCatalogASMR18(cfg)
	if err != nil {
		return nil, false, err
	}
	opts := query.Options
	// ASMR18 supports tag intersections natively. For mixed facets
	// load the circle or tag archive, then verify the remaining credits.
	tags := query.ExtraTags
	if opts.Circle != "" {
		opts.VA, opts.Tag, tags = "", "", nil
	} else if opts.Tag != "" {
		opts.VA = ""
	}
	page, err := client.BrowseFiltered(ctx, asmr18.CatalogFilters{
		Category:  query.Category,
		Circle:    opts.Circle,
		VA:        opts.VA,
		Tag:       opts.Tag,
		ExtraTags: tags,
		Keyword:   query.Query,
	}, opts.Page)
	if err != nil {
		return nil, false, err
	}
	works := make([]db.Work, 0, len(page.Works))
	for _, entry := range page.Works {
		works = append(works, catalogWork(entry))
	}
	return works, page.HasNext, nil
}

// SuggestOnline returns previews from the selected original source.
func (a *API) SuggestOnline(w http.ResponseWriter, r *http.Request) {
	const suggestionLimit = 6
	query := a.CatalogQuery(r)
	if !query.Online() || query.Query == "" {
		writeErr(w, http.StatusBadRequest, "请选择在线音源和搜索关键词")
		return
	}
	query.Options.Page, query.Options.PageSize = 1, suggestionLimit
	query.View = "grid"
	cfg := a.Cfg.Snapshot()
	page := views.CatalogData{Query: query}
	if query.FacetLabel || query.SeriesID != "" || (query.Options.Source == db.ASMR18Source && needsVerification(query)) {
		facets := a.onlineCatalogFacets(r.Context(), cfg, query.Options.Source)
		page.Circles, page.VAs, page.Tags = facets.circles, facets.vas, facets.tags
		if query.FacetLabel && !resolveCatalogFacetLabels(&page.Query, facets) {
			writeErr(w, http.StatusBadGateway, "暂时无法确认所选音源的筛选条件")
			return
		}
	}
	if err := a.catalogPage(r, cfg, &page); err != nil || page.OnlineError {
		writeErr(w, http.StatusBadGateway, "暂时无法获取在线搜索建议")
		return
	}
	type suggestion struct {
		Title    string        `json:"title"`
		Workno   string        `json:"workno"`
		Source   db.WorkSource `json:"live_source"`
		Category string        `json:"live_category,omitempty"`
	}
	count := min(len(page.Works), suggestionLimit)
	items := make([]suggestion, 0, count)
	for _, work := range page.Works[:count] {
		items = append(items, suggestion{
			Title: work.Title, Workno: work.Workno, Source: query.Options.Source,
			Category: views.OnlineWorkCategory(work),
		})
	}
	writeJSON(w, http.StatusOK, map[string][]suggestion{"items": items})
}

func catalogAgeVisible(mode string, age int) bool {
	switch mode {
	case "all":
		return true
	case "r18":
		return age == dlsite.AgeR18
	case "r15":
		return age == dlsite.AgeGeneral || age == dlsite.AgeR15
	case "sfw_unrated":
		return age == dlsite.AgeUnknown || age == dlsite.AgeGeneral
	default:
		return age == dlsite.AgeGeneral
	}
}

func catalogWork(metadata dlsite.Metadata) db.Work {
	tags := make([]db.Tag, 0, len(metadata.Tags))
	for _, name := range metadata.Tags {
		tags = append(tags, db.Tag{Name: name})
	}
	return db.Work{
		Workno: metadata.Workno, AsmrOneID: metadata.AsmrOneID, Title: metadata.Title,
		CircleID: metadata.CircleID, CircleName: metadata.CircleName,
		SeriesID: metadata.SeriesID, SeriesName: metadata.SeriesName,
		AgeCategory: metadata.AgeCategory, ReleaseDate: metadata.ReleaseDate, CreateDate: metadata.CreateDate,
		HasSubtitle: metadata.HasSubtitle, Rating: metadata.Rating, DLCount: metadata.DLCount,
		CoverURL: metadata.CoverURL, SourceURL: metadata.SourceURL,
		OriginalWorkno: metadata.OriginalWorkno, VAs: metadata.VAs, Tags: tags,
	}
}
