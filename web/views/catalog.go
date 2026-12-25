package views

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/a-h/templ"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// CatalogQuery is the state shared by catalog routes and controls.
type CatalogQuery struct {
	Query         string
	View          string
	Category      string
	SeriesID      string
	SeriesName    string
	SeriesSection string
	FacetLabel    bool
	ExtraTags     []string
	Options       db.ListWorksOptions
}

// Online reports whether the controls describe a live source page.
func (query CatalogQuery) Online() bool {
	return query.Options.Source == db.ASMRoneSource || query.Options.Source == db.ASMR18Source
}

// HasFilters reports whether the browser has narrowed the catalog.
func (query CatalogQuery) HasFilters() bool {
	return query.Options.Source != db.AllWorkSources || query.hasWorkFilters()
}

func (query CatalogQuery) hasWorkFilters() bool {
	opts := query.Options
	return query.Query != "" || query.SeriesID != "" ||
		opts.Circle != "" || opts.VA != "" || opts.Tag != "" ||
		opts.Progress != "" || opts.SubtitleOnly || opts.StorageID > 0
}

// Values serializes the catalog controls for links and forms.
func (query CatalogQuery) Values() url.Values {
	opts := query.Options
	values := url.Values{
		"age":       {opts.AgeMode},
		"source":    {string(opts.Source)},
		"view":      {query.View},
		"sort_by":   {opts.SortBy},
		"sort_desc": {strconv.FormatBool(opts.SortDesc)},
	}
	if opts.Source == db.AllWorkSources {
		values.Set("source", "all")
	}
	for key, value := range map[string]string{
		"q": query.Query, "circle": opts.Circle,
		"va": opts.VA, "tag": opts.Tag, "progress": opts.Progress,
	} {
		if value != "" {
			values.Set(key, value)
		}
	}
	if opts.Source == db.ASMR18Source && query.Category != "" {
		values.Set("category", query.Category)
	}
	if query.SeriesID != "" {
		values.Set("series", query.SeriesID)
		values.Set("series_name", query.SeriesName)
		values.Set("series_section", query.SeriesSection)
	}
	if len(query.ExtraTags) > 0 {
		values["extra_tag"] = query.ExtraTags
	}
	if query.FacetLabel {
		values.Set("facet_label", "1")
	}
	if opts.Page > 1 {
		values.Set("page", strconv.Itoa(opts.Page))
	}
	if opts.PageSize > 0 {
		values.Set("page_size", strconv.Itoa(opts.PageSize))
	}
	if opts.StorageID > 0 {
		values.Set("storage_id", strconv.FormatInt(opts.StorageID, 10))
	}
	if opts.SubtitleOnly {
		values.Set("subtitle_only", "1")
	}
	return values
}

// URL builds a link that preserves the catalog controls.
func (query CatalogQuery) URL(path string) string {
	return path + "?" + query.Values().Encode()
}

// Reset clears the search and optional filters.
func (query CatalogQuery) Reset() CatalogQuery {
	opts := &query.Options
	query.Query = ""
	opts.Page = 1
	opts.Source = db.AllWorkSources
	opts.Circle, opts.VA, opts.Tag, opts.Progress = "", "", "", ""
	opts.SubtitleOnly = false
	opts.StorageID = 0
	query.Category = ""
	query.SeriesID, query.SeriesName, query.SeriesSection = "", "", ""
	query.FacetLabel = false
	query.ExtraTags = nil
	return query
}

// BrowseURL builds a link to another library section, retaining browsing preferences.
func (query CatalogQuery) BrowseURL(path string) string {
	browse := query.Reset()
	browse.Options.Source = query.Options.Source
	browse.Category = query.Category
	return browse.URL(path)
}

// WithoutSearch clears the search field and returns to the first page.
func (query CatalogQuery) WithoutSearch() CatalogQuery {
	query.Query = ""
	query.Options.Page = 1
	return query
}

// ReverseSort changes the ordering direction and returns to the first page.
func (query CatalogQuery) ReverseSort() CatalogQuery {
	query.Options.SortDesc = !query.Options.SortDesc
	query.Options.Page = 1
	return query
}

func (query CatalogQuery) facetURL(kind, value string) string {
	facet := query.Reset()
	facet.Options.Source = query.Options.Source
	facet.Category = query.Category
	switch kind {
	case "circle":
		facet.Options.Circle = value
	case "va":
		facet.Options.VA = value
	case "tag":
		facet.Options.Tag = value
	}
	return facet.URL("/")
}

func (query CatalogQuery) pageURL(page int) string {
	query.Options.Page = page
	return query.URL("/")
}

func (query CatalogQuery) viewURL(view string) string {
	query.View = view
	return query.URL("/")
}

func (query CatalogQuery) subtitleURL() string {
	query.Options.Page = 1
	query.Options.SubtitleOnly = !query.Options.SubtitleOnly
	return query.URL("/")
}

// CatalogOption pairs a catalog setting with its label.
type CatalogOption struct {
	Value string
	Label string
}

// CatalogSortOptions returns the available catalog orderings.
func CatalogSortOptions() []CatalogOption {
	return []CatalogOption{
		{Value: "release_date", Label: "发售日期"},
		{Value: "created_at", Label: "入库时间"},
		{Value: "rating", Label: "评分"},
		{Value: "dl_count", Label: "销量"},
		{Value: "workno", Label: "作品号"},
	}
}

// SortOptions returns the orders supported by the current catalog.
func (query CatalogQuery) SortOptions() []CatalogOption {
	if !query.Online() {
		return CatalogSortOptions()
	}
	if query.Options.Source == db.ASMR18Source {
		return nil
	}
	if query.SeriesID != "" {
		return []CatalogOption{{Value: "release_date", Label: "发售日期"}}
	}
	return []CatalogOption{
		{Value: "release_date", Label: "发售日期"},
		{Value: "created_at", Label: "源站收录时间"},
		{Value: "rating", Label: "评分"},
		{Value: "dl_count", Label: "销量"},
	}
}

func (query CatalogQuery) sourceLabel() string {
	if query.Options.Source == db.ASMR18Source {
		return "ASMR18"
	}
	return "ASMR.one"
}

func (query CatalogQuery) categoryOptions() []CatalogOption {
	options := make([]CatalogOption, 0, 4)
	if query.SeriesID != "" && (query.Options.AgeMode == "r18" || query.Options.AgeMode == "all") {
		options = append(options, CatalogOption{Value: "", Label: "全部分类"})
	}
	if query.Options.AgeMode != "r18" {
		options = append(options, CatalogOption{Value: "allages", Label: "全年龄"})
	}
	if query.Options.AgeMode == "r18" || query.Options.AgeMode == "all" {
		options = append(options, CatalogOption{Value: "boys", Label: "男性向"}, CatalogOption{Value: "girls", Label: "女性向"})
	}
	return options
}

// IsCatalogSort reports whether the sort value is available in the web controls.
func IsCatalogSort(value string) bool {
	return containsOption(CatalogSortOptions(), value)
}

func catalogAgeOptions() []CatalogOption {
	return []CatalogOption{
		{Value: "general", Label: "全年龄"},
		{Value: "sfw_unrated", Label: "全年龄 + 未分级"},
		{Value: "r15", Label: "R15 及以下"},
		{Value: "r18", Label: "仅 R18"},
		{Value: "all", Label: "全部分级"},
	}
}

// IsCatalogAge reports whether the age value is available in the web controls.
func IsCatalogAge(value string) bool {
	return containsOption(catalogAgeOptions(), value)
}

func containsOption(options []CatalogOption, value string) bool {
	return slices.ContainsFunc(options, func(option CatalogOption) bool {
		return option.Value == value
	})
}

// CatalogProgressOptions returns the user progress choices with their labels.
func CatalogProgressOptions() []CatalogOption {
	return []CatalogOption{
		{Value: "", Label: "未标记"},
		{Value: "marked", Label: "想听"},
		{Value: "listening", Label: "在听"},
		{Value: "listened", Label: "听过"},
		{Value: "replay", Label: "重听"},
		{Value: "postponed", Label: "搁置"},
	}
}

// ProgressLabel returns a label for the stored listening progress.
func ProgressLabel(progress string) string {
	for _, option := range CatalogProgressOptions() {
		if option.Value == progress {
			return option.Label
		}
	}
	return "-"
}

// CatalogFacet carries a display name and the value accepted by its source.
type CatalogFacet struct {
	Name  string
	Value string
	Count int
}

// CatalogData holds the rendered works, facets, and playback history.
type CatalogData struct {
	Query             CatalogQuery
	Works             []db.Work
	Recent            []db.HistoryEntry
	Circles           []CatalogFacet
	VAs               []CatalogFacet
	Tags              []CatalogFacet
	Total             int
	SearchDegraded    bool
	SearchWarning     string
	OnlineHasNext     bool
	OnlinePageCount   int
	OnlineError       bool
	FailedWorks       []string
	FacetsUnavailable bool
}

func (data CatalogData) totalPages() int {
	if data.Query.Online() {
		return data.OnlinePageCount
	}
	return 1 + (max(1, data.Total)-1)/data.Query.Options.PageSize
}

// CoverURL returns a same-origin URL for the specified work's cover.
func CoverURL(workno string) string {
	return "/api/cover/" + url.PathEscape(workno)
}

func onlineCoverURL(raw string) string {
	cover, err := url.ParseRequestURI(strings.TrimSpace(raw))
	if err != nil || cover.Scheme != "https" || cover.Hostname() == "" || cover.User != nil {
		return ""
	}
	return cover.String()
}

func (data CatalogData) coverURL(work db.Work) string {
	if data.Query.Online() {
		return onlineCoverURL(work.CoverURL)
	}
	return CoverURL(work.Workno)
}

// OnlineWorkCategory returns the category in an ASMR18 work's canonical URL.
func OnlineWorkCategory(work db.Work) string {
	canonical, err := asmr18.PageURL(work.SourceURL)
	if err != nil {
		return ""
	}
	category, _, _ := strings.Cut(strings.TrimPrefix(canonical, asmr18.BaseURL+"/"), "/")
	return category
}

func catalogLiveAttributes(query CatalogQuery, work db.Work) templ.Attributes {
	if !query.Online() {
		return nil
	}
	attributes := templ.Attributes{
		"data-live-source":  string(query.Options.Source),
		"data-age-category": strconv.Itoa(work.AgeCategory),
	}
	if work.SeriesID != "" && work.SeriesName != "" {
		attributes["data-series"] = work.SeriesID
		attributes["data-series-name"] = work.SeriesName
	}
	if query.Options.Source == db.ASMR18Source {
		if category := OnlineWorkCategory(work); category != "" {
			attributes["data-live-category"] = category
		}
	}
	return attributes
}

// CatalogLinkAttributes enables fragment navigation with a full-page link fallback.
func CatalogLinkAttributes(href string) templ.Attributes {
	return templ.Attributes{
		"href":        href,
		"hx-boost":    "true",
		"hx-target":   "#page-content",
		"hx-swap":     "innerHTML",
		"hx-push-url": "true",
	}
}

func catalogCount(total int) string {
	return message.NewPrinter(language.SimplifiedChinese).Sprintf("%d 部作品", total)
}

func catalogWorkCreators(work db.Work) string {
	creators := make([]string, 0, len(work.VAs)+1)
	if work.CircleName != "" {
		creators = append(creators, work.CircleName)
	}
	for _, name := range work.VAs {
		if name != "" && !slices.Contains(creators, name) {
			creators = append(creators, name)
		}
	}
	return strings.Join(creators, " · ")
}

func tagNames(tags []db.Tag) string {
	names := make([]string, 0, len(tags))
	for _, tag := range tags {
		names = append(names, tag.Name)
	}
	return strings.Join(names, ", ")
}

func displayOr(value, placeholder string) string {
	if value == "" {
		return placeholder
	}
	return value
}

func tableWorkTooltip(work db.Work) string {
	rating := "-"
	if work.Rating != 0 {
		rating = strconv.FormatFloat(work.Rating, 'f', -1, 64)
	}
	return fmt.Sprintf("%s · %s | 评分:%s 销量:%d", work.Workno, work.Title, rating, work.DLCount)
}

type favoriteWork struct {
	Workno         string   `json:"workno"`
	Title          string   `json:"title"`
	CircleName     string   `json:"circle_name"`
	SeriesName     string   `json:"series_name,omitempty"`
	AgeCategory    int      `json:"age_category"`
	ASMRoneID      int      `json:"asmrone_id,omitempty"`
	SourceURL      string   `json:"source_url,omitempty"`
	OriginalWorkno string   `json:"original_workno,omitempty"`
	VAs            []string `json:"vas"`
	Tags           []db.Tag `json:"tags"`
	HasSubtitle    bool     `json:"has_subtitle"`
	ReleaseDate    string   `json:"release_date"`
	CreatedAt      int64    `json:"created_at"`
	DLCount        int      `json:"dl_count"`
	Rating         float64  `json:"rating"`
	Progress       string   `json:"progress"`
	TrackCount     int      `json:"track_count"`
	LiveSource     string   `json:"live_source,omitempty"`
	LiveCategory   string   `json:"live_category,omitempty"`
	CoverURL       string   `json:"cover_url,omitempty"`
}

func favoriteWorkJSON(work db.Work, source db.WorkSource) (string, error) {
	var cover, category string
	if source != db.AllWorkSources {
		cover = onlineCoverURL(work.CoverURL)
	}
	if source == db.ASMR18Source {
		category = OnlineWorkCategory(work)
	}
	return templ.JSONString(favoriteWork{
		Workno: work.Workno, Title: work.Title, CircleName: work.CircleName, SeriesName: work.SeriesName,
		AgeCategory: work.AgeCategory, ASMRoneID: work.AsmrOneID,
		SourceURL: work.SourceURL, OriginalWorkno: work.OriginalWorkno,
		VAs: work.VAs, Tags: work.Tags, HasSubtitle: work.HasSubtitle,
		ReleaseDate: work.ReleaseDate, CreatedAt: work.CreatedAt, DLCount: work.DLCount,
		Rating: work.Rating, Progress: work.Progress, TrackCount: work.TrackCount,
		LiveSource: string(source), LiveCategory: category, CoverURL: cover,
	})
}
