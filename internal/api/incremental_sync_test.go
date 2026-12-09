package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
)

func TestIncrementalSyncRouteRespectsActiveTask(t *testing.T) {
	cfg := config.Default(t.TempDir())
	manager := NewTaskManager(nil, nil, cfg, nil)
	manager.state.Running = true
	router := NewRouter(Dependencies{Cfg: cfg, Tasks: manager})
	req := httptest.NewRequest(http.MethodPost, "/api/sources/sync-incremental", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"started":false`) {
		t.Fatalf("expected busy response, got %d: %s", response.Code, response.Body)
	}
}

func TestStopIncrementalSyncWaitsAndPreventsLaterChecks(t *testing.T) {
	cfg := config.Default(t.TempDir())
	manager := NewTaskManager(nil, nil, cfg, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	manager.state.Phase = "syncing_sources"
	manager.state.Running = true
	manager.cancelFn = cancel
	manager.sourceSyncDone = done
	go func() {
		<-ctx.Done()
		close(done)
	}()

	stopCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if err := manager.StopIncrementalSync(stopCtx); err != nil {
		t.Fatal(err)
	}
	manager.state.Running = false
	manager.cancelFn = nil
	if manager.TriggerIncrementalSync() {
		t.Fatal("incremental sync started after shutdown began")
	}
}
