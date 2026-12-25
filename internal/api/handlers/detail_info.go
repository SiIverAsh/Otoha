package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/stream"
	"github.com/SiIverAsh/otoha/web/views"
)

func detailClient(cfg config.Config) (*dlsite.Client, error) {
	tr, err := stream.PooledTransport(cfg.ScraperProxy)
	if err != nil {
		return nil, err
	}
	return dlsite.NewClient(dlsite.ClientOptions{
		BaseURL: cfg.DLsiteBaseURL, UserAgent: cfg.ScraperUserAgent, Transport: tr,
		RequestTimeout: 8 * time.Second, MaxRetries: 1,
	})
}

func writeDetailError(w http.ResponseWriter, err error) {
	var upstream *asmr18.HTTPError
	if errors.Is(err, dlsite.ErrWorkNotFound) || errors.As(err, &upstream) && upstream.StatusCode == http.StatusNotFound {
		writeErr(w, http.StatusNotFound, "暂无此版本的商品资料")
		return
	}
	if !errors.Is(err, context.Canceled) {
		writeErr(w, http.StatusBadGateway, "暂时无法读取作品资料，请稍后重试")
	}
}

// WorkReleaseDate resolves a visible ASMR18 work's date without loading
// its audio, credits or statistics into the personal library.
func (a *API) WorkReleaseDate(w http.ResponseWriter, r *http.Request) {
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	if !strings.HasPrefix(workno, "RJ") {
		writeErr(w, http.StatusBadRequest, "无效的 ASMR18 作品编号")
		return
	}
	client, err := detailClient(a.Cfg.Snapshot())
	if err != nil {
		writeDetailError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	metadata, err := client.FetchReleaseDate(ctx, workno)
	if err != nil && !errors.Is(err, dlsite.ErrWorkNotFound) {
		writeDetailError(w, err)
		return
	}
	var date string
	if metadata != nil && metadata.Workno == workno {
		date = metadata.ReleaseDate
	}
	writeJSON(w, http.StatusOK, struct {
		Workno string `json:"workno"`
		Date   string `json:"release_date"`
	}{Workno: workno, Date: date})
}

// WorkIntroduction returns verified text and image blocks for one edition.
func (a *API) WorkIntroduction(w http.ResponseWriter, r *http.Request) {
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	query := r.URL.Query()
	section := query.Get("section")
	preview := query.Get("preview")
	if workno == "" || !dlsite.ValidStorefront(section) || (preview != "" && preview != "1") {
		writeErr(w, http.StatusBadRequest, "无效的 DLsite 作品编号或分区")
		return
	}
	client, err := detailClient(a.Cfg.Snapshot())
	if err != nil {
		writeDetailError(w, err)
		return
	}
	blocks, err := client.FetchIntroduction(r.Context(), workno, section, preview == "1")
	if err != nil {
		writeDetailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, blocks)
}

// WorkCredits reads catalog metadata without loading any playback links.
func (a *API) WorkCredits(w http.ResponseWriter, r *http.Request) {
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	query := r.URL.Query()
	section := query.Get("section")
	source := db.WorkSource(query.Get("source"))
	if workno == "" || !dlsite.ValidStorefront(section) ||
		(source != db.ASMRoneSource && source != db.ASMR18Source) {
		writeErr(w, http.StatusBadRequest, "无效的作品编号、音源或分区")
		return
	}
	cfg := a.Cfg.Snapshot()
	var credits *dlsite.Metadata
	var err error
	if source == db.ASMR18Source {
		category := query.Get("category")
		address, parseErr := asmr18.PageURL(asmr18.BaseURL + "/" + category + "/" + strings.ToLower(workno) + "/")
		if parseErr != nil {
			writeErr(w, http.StatusBadRequest, "无效的 ASMR18 作品分类")
			return
		}
		client, clientErr := newCatalogASMR18(cfg)
		if clientErr != nil {
			writeDetailError(w, clientErr)
			return
		}
		credits, err = client.FetchCredits(r.Context(), address)
	} else {
		client, clientErr := detailClient(cfg)
		if clientErr != nil {
			writeDetailError(w, clientErr)
			return
		}
		credits, err = client.FetchCredits(r.Context(), workno, section)
	}
	if err != nil {
		writeDetailError(w, err)
		return
	}
	if credits.AgeCategory != dlsite.AgeUnknown && !catalogAgeVisible(a.effectiveAgeMode(r), credits.AgeCategory) {
		writeErr(w, http.StatusForbidden, "此作品不在当前分级范围内")
		return
	}
	writeJSON(w, http.StatusOK, credits)
}

type seriesEntry struct {
	Workno string   `json:"workno"`
	Failed bool     `json:"failed,omitempty"`
	Work   *db.Work `json:"work,omitempty"`
}

type seriesResponse struct {
	Entries []seriesEntry `json:"entries"`
	HasMore bool          `json:"has_more"`
}

// WorkSeries returns one archive page or only previously failed members.
func (a *API) WorkSeries(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	source := db.WorkSource(query.Get("source"))
	page, err := strconv.Atoi(query.Get("page"))
	section, id := query.Get("section"), query.Get("series")
	if err != nil || page < 1 || page > 10000 || id == "" || !dlsite.ValidStorefront(section) ||
		dlsite.NormalizeWorkno(r.PathValue("workno")) == "" ||
		(source != db.ASMRoneSource && source != db.ASMR18Source) {
		writeErr(w, http.StatusBadRequest, "无效的系列、页码或音源")
		return
	}
	data := views.CatalogData{Query: views.CatalogQuery{
		SeriesID: id, SeriesSection: section,
		Options: db.ListWorksOptions{Source: source, Page: page, AgeMode: a.effectiveAgeMode(r), SortDesc: query.Get("order") != "asc"},
	}}
	retry := query["retry"]
	if len(retry) > catalogPageLimit || (len(retry) > 0 && source != db.ASMRoneSource) {
		writeErr(w, http.StatusBadRequest, "无效的系列成员重试")
		return
	}
	for _, number := range retry {
		if !dlsite.IsValidWorkno(number) {
			writeErr(w, http.StatusBadRequest, "无效的系列成员编号")
			return
		}
		data.Works = append(data.Works, db.Work{Workno: number})
	}
	if err := fetchSeriesCatalog(r.Context(), a.Cfg.Snapshot(), &data, retry); err != nil {
		writeDetailError(w, err)
		return
	}
	result := seriesResponse{Entries: []seriesEntry{}, HasMore: data.OnlineHasNext}
	for index := range data.Works {
		work := &data.Works[index]
		if work.Workno == "" {
			continue
		}
		entry := seriesEntry{Workno: work.Workno, Failed: slices.Contains(data.FailedWorks, work.Workno)}
		if !entry.Failed {
			entry.Work = work
		}
		result.Entries = append(result.Entries, entry)
	}
	writeJSON(w, http.StatusOK, result)
}

// SeriesOptions returns ASMR18 archive labels with their original slugs.
func (a *API) SeriesOptions(w http.ResponseWriter, r *http.Request) {
	client, err := newCatalogASMR18(a.Cfg.Snapshot())
	if err != nil {
		writeDetailError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), onlineCatalogTimeout)
	defer cancel()
	options, err := client.FetchFacetOptions(ctx, "series")
	if err != nil {
		writeDetailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

func seriesMemberVisible(query views.CatalogQuery, credits *dlsite.Metadata) bool {
	if !catalogAgeVisible(query.Options.AgeMode, credits.AgeCategory) || query.Options.SubtitleOnly && !credits.HasSubtitle {
		return false
	}
	if query.Query == "" {
		return true
	}
	fields := []string{credits.Workno, credits.Title, credits.CircleName, credits.SeriesName, query.SeriesName}
	fields = append(fields, credits.VAs...)
	fields = append(fields, credits.Tags...)
	return strings.Contains(strings.ToLower(strings.Join(fields, " ")), strings.ToLower(query.Query))
}

func fetchSeriesCatalog(ctx context.Context, cfg config.Config, data *views.CatalogData, failed []string) error {
	ctx, cancel := context.WithTimeout(ctx, onlineCatalogTimeout)
	defer cancel()
	query := data.Query
	opts := query.Options
	if opts.Source == db.ASMR18Source {
		client, err := newCatalogASMR18(cfg)
		if err != nil {
			return err
		}
		if failed == nil {
			archive, err := client.BrowseSeries(ctx, query.SeriesID, opts.Page)
			if err != nil {
				return err
			}
			data.OnlineHasNext = archive.HasNext
			for _, member := range archive.Works {
				if !catalogAgeVisible(opts.AgeMode, member.AgeCategory) {
					continue
				}
				card := catalogWork(member)
				if query.Category == "" || query.Category == views.OnlineWorkCategory(card) {
					data.Works = append(data.Works, card)
				}
			}
		}
		if opts.Circle != "" || opts.Tag != "" || opts.VA != "" || query.Query != "" {
			data.FailedWorks = filterMembers(ctx, data, failed, client.FetchCredits)
		}
		return nil
	}
	if failed == nil {
		client, err := detailClient(cfg)
		if err != nil {
			return err
		}
		archive, err := client.FetchSeriesPage(ctx, query.SeriesSection, query.SeriesID, opts.Page, !opts.SortDesc)
		if err != nil {
			return err
		}
		if len(archive.Worknos) > catalogPageLimit {
			return errors.New("DLsite series page exceeds catalog size limit")
		}
		data.OnlineHasNext = archive.HasMore
		for _, number := range archive.Worknos {
			data.Works = append(data.Works, db.Work{Workno: number})
		}
	}
	client, err := newCatalogASMRone(cfg)
	if err != nil {
		return err
	}
	data.FailedWorks = filterMembers(ctx, data, failed, client.Fetch)
	return nil
}

// DiscoveryFacets returns destination-native names for cross-source filters.
func (a *API) DiscoveryFacets(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	source := db.WorkSource(query.Get("source"))
	kind := query.Get("kind")
	if (source != db.ASMRoneSource && source != db.ASMR18Source) || (kind != "circle" && kind != "va" && kind != "tag") {
		writeErr(w, http.StatusBadRequest, "请选择在线音源和筛选条件")
		return
	}
	facets := a.onlineCatalogFacets(r.Context(), a.Cfg.Snapshot(), source)
	var result []views.CatalogFacet
	switch kind {
	case "circle":
		result = facets.circles
	case "va":
		result = facets.vas
	case "tag":
		result = facets.tags
	}
	if result == nil {
		writeErr(w, http.StatusBadGateway, "暂时无法读取目标音源的筛选选项")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
