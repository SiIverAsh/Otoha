package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
