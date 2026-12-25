package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/search"
)

// TestBrowserWorkspace exercises the embedded app against an isolated
// library. Opt in by specifying a local Playwright module and Chrome.
func TestBrowserWorkspace(t *testing.T) {
	if os.Getenv("OTOHA_PLAYWRIGHT") == "" {
		t.Skip("set OTOHA_PLAYWRIGHT to the Playwright ESM entry point")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cfg := config.Default(t.TempDir())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var payload string
		switch r.URL.Path {
		case "/api/tags/", "/api/vas/", "/api/circles/":
			payload = `[{"name":"Rain","count":1},{"name":"Forest","count":1}]`
		default:
			payload = `{"works":[{"title":"Online","id":100011,"source_id":"RJ100011","age_category_string":"general","tags":[{"name":"Rain"}]}],"pagination":{"currentPage":1,"pageSize":30,"totalCount":1}}`
		}
		if _, err := fmt.Fprint(w, payload); err != nil {
			t.Errorf("serve fake metadata: %v", err)
		}
	}))
	defer upstream.Close()
	cfg.AsmrOneBaseURLs = []string{upstream.URL}
	cfg.DLsiteBaseURL = upstream.URL
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	engine := search.Open(cfg.BlevePath())
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	for i, title := range []string{"山间的雨声", "海边小屋", "傍晚的书店", "小镇散步", "窗边读书", "晨间森林", "春日花园", "夏夜的风"} {
		work := dlsite.Metadata{
			Workno: fmt.Sprintf("RJ%06d", i+100001), Title: title, CircleName: "Studio",
			VAs: []string{"Voice"}, Tags: []string{"Rain"}, AgeCategory: dlsite.AgeGeneral,
		}
		if err := store.SaveMetadata(ctx, &work, "", true); err != nil {
			t.Fatal(err)
		}
	}
	storage, err := store.UpsertStorage(ctx, "local", "Test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	duration := 90.0
	tracks := []db.ScannedTrackInput{
		{RelPath: "first.wav", Duration: &duration, Ord: 1},
		{RelPath: "second.wav", Duration: &duration, Ord: 2},
	}
	if err := store.UpsertScannedWork(ctx, storage.ID, "RJ200099", "切页测试", "RJ200099",
		dlsite.AgeR18, "", tracks); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(NewRouter(Dependencies{Store: store, Search: engine, Cfg: cfg, Version: "1.0.0"}))
	defer server.Close()
	command := exec.CommandContext(ctx, "node", "../../web/test/workspace.browser.mjs", server.URL)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	t.Logf("%s", output)
}
