package handlers

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/SiIverAsh/otoha/internal/history"
)

// HistoryQueue returns the playable portion of an authenticated user's queue.
func (a *API) HistoryQueue(w http.ResponseWriter, r *http.Request) {
	sessionID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || sessionID <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid history id")
		return
	}
	user := UserFromContext(r.Context())
	tracks, err := a.History.PlaylistQueue(r.Context(), user.ID, sessionID, a.effectiveAgeMode(r))
	if err != nil {
		slog.Error("read playback queue", "error", err)
		writeErr(w, http.StatusInternalServerError, "无法读取播放队列")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Tracks []history.QueueTrack `json:"tracks"`
	}{Tracks: tracks})
}
