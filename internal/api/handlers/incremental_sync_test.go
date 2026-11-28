package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SiIverAsh/otoha/internal/db"
)

type incrementalTaskRunner struct {
	TaskRunner
	started bool
	calls   int
}

func (runner *incrementalTaskRunner) TriggerIncrementalSync() bool {
	runner.calls++
	return runner.started
}

func (runner *incrementalTaskRunner) SnapshotJSON() any {
	return struct {
		Running bool `json:"running"`
	}{Running: true}
}

func TestTriggerIncrementalSyncPermissionsAndBusyResponse(t *testing.T) {
	cases := []struct {
		name       string
		isAdmin    bool
		started    bool
		wantStatus int
		wantCalls  int
	}{
		{name: "requires administrator", wantStatus: http.StatusForbidden},
		{name: "accepts new job", isAdmin: true, started: true, wantStatus: http.StatusAccepted, wantCalls: 1},
		{name: "reports existing job", isAdmin: true, wantStatus: http.StatusOK, wantCalls: 1},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			runner := &incrementalTaskRunner{started: test.started}
			api := &API{Tasks: runner}
			req := httptest.NewRequest(http.MethodPost, "/api/sources/sync-incremental", nil)
			req = req.WithContext(WithUser(req.Context(), &db.User{IsAdmin: test.isAdmin}))
			response := httptest.NewRecorder()
			api.TriggerIncrementalSync(response, req)
			if response.Code != test.wantStatus || runner.calls != test.wantCalls {
				t.Fatalf("status = %d, calls = %d; want %d, %d", response.Code, runner.calls, test.wantStatus, test.wantCalls)
			}
			if !test.isAdmin {
				return
			}
			var body struct {
				Started bool `json:"started"`
				Task    struct {
					Running bool `json:"running"`
				} `json:"task"`
			}
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Started != test.started || !body.Task.Running {
				t.Fatalf("response = %+v, want started=%v and running task", body, test.started)
			}
		})
	}
}
