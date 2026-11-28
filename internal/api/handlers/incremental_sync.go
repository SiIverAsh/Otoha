package handlers

import "net/http"

// TriggerIncrementalSync starts a new-works sync for both remote sources.
func (a *API) TriggerIncrementalSync(w http.ResponseWriter, r *http.Request) {
	if !UserFromContext(r.Context()).IsAdmin {
		writeErr(w, http.StatusForbidden, "admin required")
		return
	}

	started := a.Tasks.TriggerIncrementalSync()
	status := http.StatusOK
	if started {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]any{
		"started": started,
		"task":    a.Tasks.SnapshotJSON(),
	})
}
