package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestWorkDrawerReadsOnlySelectedRemoteTracks(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.ScraperProxy = "invalid-proxy"
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := API{Store: store, Cfg: cfg}
	ctx := t.Context()
	const workno = "RJ01234567"
	local, err := store.UpsertStorage(ctx, "local", "Local", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertScannedWork(ctx, local.ID, workno, "Local title", workno, dlsite.AgeGeneral, "",
		[]db.ScannedTrackInput{{RelPath: "local.wav"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRemoteTracks(ctx, workno,
		[]db.RemoteTrackInput{{RelPath: "asmrone.wav", StreamURL: "https://media.example/main.wav"}}, "[]"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveASMR18Work(ctx, &dlsite.Metadata{Workno: workno, Title: "ASMR18 title"},
		"https://asmr18.fans/allages/rj01234567/", []db.RemoteTrackInput{
			{RelPath: "ASMR18/main.m3u8", StreamURL: "https://cdn3.cloudintech.net/file/RJ01234567/main.m3u8"},
		}); err != nil {
		t.Fatal(err)
	}
	asmr18Detail, err := store.GetRemoteWorkDetail(ctx, workno, 1, db.ASMR18Source)
	if err != nil {
		t.Fatal(err)
	}
	if len(asmr18Detail.Tracks) != 1 {
		t.Fatalf("ASMR18 detail contains %d tracks", len(asmr18Detail.Tracks))
	}
	trackID := strconv.FormatInt(asmr18Detail.Tracks[0].ID, 10)

	for _, test := range []struct {
		name     string
		query    string
		source   db.WorkSource
		category string
		path     string
	}{
		{name: "ordinary drawer prioritizes local audio", path: "local.wav"},
		{name: "ASMR.one drawer", query: "?live_source=asmrone", source: db.ASMRoneSource, path: "asmrone.wav"},
		{name: "ASMR18 drawer", query: "?live_source=asmr18&live_category=allages", source: db.ASMR18Source, category: "allages", path: "ASMR18/main.m3u8"},
		{name: "resume preserves source", query: "?track_id=" + trackID, source: db.ASMR18Source, category: "allages", path: "ASMR18/main.m3u8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ui/works/"+workno+test.query, nil)
			req.SetPathValue("workno", workno)
			response := httptest.NewRecorder()
			handler.WorkDrawer(response, req)
			if response.Code != http.StatusOK {
				t.Fatalf("drawer status %d: %s", response.Code, response.Body)
			}
			page, err := goquery.NewDocumentFromReader(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			raw, exists := page.Find("aside.drawer").Attr("data-detail")
			if !exists {
				t.Fatal("drawer playback data missing")
			}
			var payload struct {
				db.WorkDetail
				Source   db.WorkSource `json:"live_source"`
				Category string        `json:"live_category"`
			}
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Source != test.source || payload.Category != test.category ||
				len(payload.Tracks) != 1 || payload.Tracks[0].RelPath != test.path ||
				len(payload.Tree) != 1 || payload.Title != "Local title" {
				t.Fatalf("unexpected drawer playback data: %+v", payload)
			}
			if test.source == db.ASMR18Source && payload.RemoteFilesJSON != "" {
				t.Fatal("ASMR18 drawer showed attachments from ASMR.one")
			}
		})
	}
}

func TestWorkDrawerFetchesOnlyOnPostAndValidatesSource(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.ScraperProxy = "invalid-proxy"
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := API{Store: store, Cfg: cfg}
	const workno = "RJ01234567"

	for _, test := range []struct {
		name   string
		method string
		query  string
		status int
	}{
		{name: "GET does not contact upstream", method: http.MethodGet, query: "?live_source=asmrone", status: http.StatusNotFound},
		{name: "POST starts ASMR.one fetch", method: http.MethodPost, query: "?live_source=asmrone", status: http.StatusBadGateway},
		{name: "POST starts ASMR18 fetch", method: http.MethodPost, query: "?live_source=asmr18&live_category=allages", status: http.StatusBadGateway},
		{name: "ASMR18 category cannot replace work number", method: http.MethodPost, query: "?live_source=asmr18&live_category=boys%2Frj123456%2F%3F", status: http.StatusBadRequest},
		{name: "POST requires a source", method: http.MethodPost, status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, "/ui/works/"+workno+test.query, nil)
			req.SetPathValue("workno", workno)
			response := httptest.NewRecorder()
			handler.WorkDrawer(response, req)
			if response.Code != test.status {
				t.Fatalf("drawer status %d, want %d: %s", response.Code, test.status, response.Body)
			}
		})
	}
}
