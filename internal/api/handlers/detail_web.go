package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/history"
	"github.com/SiIverAsh/otoha/internal/scrape"
	"github.com/SiIverAsh/otoha/web/views"
)

type drawerSource struct {
	Source   db.WorkSource `json:"live_source,omitempty"`
	Category string        `json:"live_category,omitempty"`
	workno   string
	pageURL  string
}

func parseDrawerSource(r *http.Request) (drawerSource, bool) {
	query := r.URL.Query()
	source := db.WorkSource(query.Get("live_source"))
	category := query.Get("live_category")
	if source == db.AllWorkSources {
		return drawerSource{}, r.Method != http.MethodPost && category == ""
	}
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	if workno == "" {
		return drawerSource{}, false
	}
	ref := drawerSource{Source: source, Category: category, workno: workno}
	switch source {
	case db.ASMRoneSource:
		return ref, category == ""
	case db.ASMR18Source:
		if category != "allages" && category != "boys" && category != "girls" {
			return drawerSource{}, false
		}
		pageURL, err := asmr18.PageURL(asmr18.BaseURL + "/" + category + "/" + strings.ToLower(workno) + "/")
		ref.pageURL = pageURL
		return ref, err == nil
	default:
		return drawerSource{}, false
	}
}

func (a *API) storedDrawerSource(r *http.Request, trackID int64) (drawerSource, error) {
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	track, err := a.Store.ResolveTrack(r.Context(), trackID)
	if err != nil {
		return drawerSource{}, err
	}
	if workno != track.Workno {
		return drawerSource{}, db.ErrNotFound
	}
	source := db.WorkSource(track.StorageKind)
	if source == db.ASMRoneSource || source == db.ASMR18Source {
		return drawerSource{Source: source, workno: workno}, nil
	}
	return drawerSource{}, nil
}

func (a *API) loadDrawerDetail(r *http.Request, ref drawerSource) (*db.WorkDetail, error) {
	if ref.Source == db.AllWorkSources {
		return a.loadWorkDetail(r)
	}

	ctx := r.Context()
	if r.Method == http.MethodPost {
		var err error
		switch ref.Source {
		case db.ASMRoneSource:
			err = scrape.LoadLiveAsmrOneWork(ctx, a.Store, a.Search, a.Cfg, ref.workno)
		case db.ASMR18Source:
			err = scrape.LoadLiveASMR18Work(ctx, a.Store, a.Search, a.Cfg, ref.pageURL)
		}
		if err != nil {
			return nil, err
		}
	}

	detail, err := a.Store.GetRemoteWorkDetail(ctx, ref.workno, UserFromContext(ctx).ID, ref.Source)
	if err != nil {
		return nil, err
	}
	if len(detail.Tracks) == 0 {
		return nil, db.ErrNotFound
	}
	return detail, nil
}

// WorkDrawer renders the authenticated user's work detail, tracks and attachments as HTML.
func (a *API) WorkDrawer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ref, valid := parseDrawerSource(r)
	if !valid {
		http.Error(w, "无效的在线作品来源", http.StatusBadRequest)
		return
	}
	var detail *db.WorkDetail
	var err error
	if rawTrack := r.URL.Query().Get("track_id"); rawTrack != "" && ref.Source == db.AllWorkSources {
		trackID, parseErr := strconv.ParseInt(rawTrack, 10, 64)
		if parseErr != nil || trackID <= 0 {
			http.Error(w, "无效的音轨编号", http.StatusBadRequest)
			return
		}
		ref, err = a.storedDrawerSource(r, trackID)
	}
	if err == nil {
		detail, err = a.loadDrawerDetail(r, ref)
	}
	var upstreamHTTP *asmr18.HTTPError
	if errors.Is(err, db.ErrNotFound) || errors.Is(err, dlsite.ErrWorkNotFound) ||
		(errors.As(err, &upstreamHTTP) && upstreamHTTP.StatusCode == http.StatusNotFound) {
		http.Error(w, "未找到作品", http.StatusNotFound)
		return
	}
	if errors.Is(err, scrape.ErrLiveWorkUnavailable) {
		http.Error(w, "无法从所选音源获取作品或音轨，请稍后重试", http.StatusBadGateway)
		return
	}
	if err != nil {
		slog.Error("load work drawer", "workno", r.PathValue("workno"), "error", err)
		http.Error(w, "无法加载作品详情", http.StatusInternalServerError)
		return
	}

	if mode := r.URL.Query().Get("age"); mode != "" && !catalogAgeVisible(mode, detail.AgeCategory) {
		http.Error(w, "此作品不在当前分级范围内", http.StatusForbidden)
		return
	}
	if ref.Source == db.ASMR18Source && ref.Category == "" {
		pageURL, parseErr := asmr18.PageURL(detail.ASMR18SourceURL)
		if parseErr == nil {
			ref.Category = strings.Split(strings.TrimPrefix(pageURL, asmr18.BaseURL+"/"), "/")[0]
		}
	}
	resume, err := history.PlaybackForWork(r.Context(), a.Store, UserFromContext(r.Context()).ID, detail.Workno, ref.Source)
	if err != nil {
		slog.Error("read work playback position", "workno", detail.Workno, "error", err)
		http.Error(w, "无法加载作品续听进度", http.StatusInternalServerError)
		return
	}
	payload, err := json.Marshal(struct {
		*db.WorkDetail
		drawerSource
		Resume *db.HistoryEntry `json:"resume,omitempty"`
	}{WorkDetail: detail, drawerSource: ref, Resume: resume})
	if err != nil {
		slog.Error("encode work drawer playback data", "workno", detail.Workno, "error", err)
		http.Error(w, "无法加载作品详情", http.StatusInternalServerError)
		return
	}

	var output bytes.Buffer
	edit := r.URL.Query().Get("edit") == "1"
	var localAttachments []views.LocalAttachment
	if ref.Source == db.AllWorkSources && len(detail.Paths) > 0 {
		localAttachments = a.drawerLocalAttachments(r.Context(), detail)
	}
	if err := views.WorkDrawer(detail, string(payload), edit, localAttachments).Render(r.Context(), &output); err != nil {
		slog.Error("render work drawer", "workno", detail.Workno, "error", err)
		http.Error(w, "无法加载作品详情", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := output.WriteTo(w); err != nil {
		slog.Debug("write work drawer", "error", err)
	}
}
