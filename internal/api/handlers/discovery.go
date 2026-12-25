package handlers

import (
	"context"
	"net/http"
	"slices"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/web/views"
)

// DiscoveryWorks returns up to two pages per selected recommendation tag.
// Candidate scoring and activity tracking stay in the browser.
func (a *API) DiscoveryWorks(w http.ResponseWriter, r *http.Request) {
	query := a.CatalogQuery(r)
	tag := query.Options.Tag
	if !query.Online() || tag == "" || query.Options.Page > 2 {
		writeErr(w, http.StatusBadRequest, "请选择推荐标签与有效页码")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), onlineCatalogTimeout)
	defer cancel()
	cfg := a.Cfg.Snapshot()
	tags := a.onlineCatalogFacets(ctx, cfg, query.Options.Source).tags
	if !slices.ContainsFunc(tags, func(option views.CatalogFacet) bool { return option.Value == tag }) {
		writeErr(w, http.StatusBadRequest, "推荐标签已经失效")
		return
	}
	query = views.CatalogQuery{
		Options: db.ListWorksOptions{
			Source: query.Options.Source, Page: query.Options.Page, PageSize: catalogPageSize,
			SortDesc: true, AgeMode: query.Options.AgeMode, Tag: tag,
		},
	}
	if query.Options.Source == db.ASMR18Source && query.Options.AgeMode != "all" {
		query.Category = asmr18CatalogCategory(query.Options.AgeMode, "")
	}
	data := views.CatalogData{Query: query}
	fetchOnlinePage(ctx, cfg, &data)
	if data.OnlineError {
		writeErr(w, http.StatusBadGateway, "无法加载标签作品")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Works   []db.Work `json:"works"`
		HasNext bool      `json:"hasNext"`
	}{data.Works, data.OnlineHasNext || query.Options.Page < data.OnlinePageCount})
}
