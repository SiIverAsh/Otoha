package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/history"
)

const backupSizeLimit = 32 << 20

type personalSnapshot struct {
	History history.Backup             `json:"history"`
	Works   map[string]history.Summary `json:"works"`
}

// PersonalData includes all ratings but is always limited to the signed-in user.
func (a *API) PersonalData(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	snapshot, works, err := a.History.Export(ctx, UserFromContext(ctx).ID)
	if err != nil {
		slog.ErrorContext(ctx, "export listening history", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取个人数据失败")
		return
	}
	writeJSON(w, http.StatusOK, personalSnapshot{History: snapshot, Works: works})
}

// RestorePersonalData replaces a user's saved listening history in one transaction.
func (a *API) RestorePersonalData(w http.ResponseWriter, r *http.Request) {
	var backup history.Backup
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, backupSizeLimit))
	reader.DisallowUnknownFields()
	if reader.Decode(&backup) != nil || reader.Decode(&struct{}{}) != io.EOF {
		writeErr(w, http.StatusBadRequest, "备份内容不完整、格式不正确或超过 32 MiB")
		return
	}
	ctx := r.Context()
	err := a.History.Restore(ctx, UserFromContext(ctx).ID, backup)
	if errors.Is(err, history.ErrInvalidBackup) {
		writeErr(w, http.StatusUnprocessableEntity, "收听记录无效，或音轨与当前媒体库不匹配")
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "restore listening history", "error", err)
		writeErr(w, http.StatusInternalServerError, "恢复个人数据失败，未写入收听记录")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// WorkRatings fills in missing ratings on pre-filter browser collections.
// Only local catalog rows are consulted. No user or media data is returned.
func (a *API) WorkRatings(w http.ResponseWriter, r *http.Request) {
	const limit = 500
	var worknos []string
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := decodeBody(r, &worknos); err != nil || len(worknos) == 0 || len(worknos) > limit {
		writeErr(w, http.StatusBadRequest, "请提供 1 到 500 个作品编号")
		return
	}
	for index, workno := range worknos {
		worknos[index] = dlsite.NormalizeWorkno(workno)
		if worknos[index] == "" {
			writeErr(w, http.StatusBadRequest, "无效的作品编号")
			return
		}
	}
	ratings, err := a.Store.WorkRatings(r.Context(), worknos)
	if err != nil {
		slog.ErrorContext(r.Context(), "read library ratings", "error", err)
		writeErr(w, http.StatusInternalServerError, "无法读取旧收藏和列表的作品分级")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ratings)
}
