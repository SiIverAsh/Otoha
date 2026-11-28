package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestSyncWorkTracksUsesStoredASMR18Source(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.ScraperProxy = "invalid-proxy"
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const workno = "RJ01108762"
	_, err = store.SaveASMR18Work(t.Context(), &dlsite.Metadata{Workno: workno, Title: "ASMR18 work"},
		"https://asmr18.fans/boys/rj01108762/", []db.RemoteTrackInput{{
			RelPath: "ASMR18/main.m3u8", StreamURL: "https://cdn3.cloudintech.net/file/RJ01108762/main.m3u8",
		}})
	if err != nil {
		t.Fatal(err)
	}

	handler := API{Store: store, Cfg: cfg}
	req := httptest.NewRequest(http.MethodPost, "/api/works/"+workno+"/sync-tracks", nil)
	req.SetPathValue("workno", workno)
	response := httptest.NewRecorder()
	handler.SyncWorkTracks(response, req)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "ASMR18") {
		t.Fatalf("expected ASMR18 refresh error, got %d %s", response.Code, response.Body)
	}
}

func TestSyncWorkTracksDefaultsToCachedASMR18OverAsmrOneMetadata(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.ScraperProxy = "invalid-proxy"
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const workno = "RJ01234567"
	metadata := &dlsite.Metadata{Workno: workno, Title: "Dual source", AsmrOneID: 1234567}
	if _, err := store.SaveASMR18Work(t.Context(), metadata,
		"https://asmr18.fans/boys/rj01234567/", []db.RemoteTrackInput{{RelPath: "ASMR18/main.m3u8"}}); err != nil {
		t.Fatal(err)
	}
	handler := API{Store: store, Cfg: cfg}
	req := httptest.NewRequest(http.MethodPost, "/api/works/"+workno+"/sync-tracks", nil)
	req.SetPathValue("workno", workno)
	response := httptest.NewRecorder()
	handler.SyncWorkTracks(response, req)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "ASMR18") {
		t.Fatalf("expected automatic ASMR18 routing, got %d %s", response.Code, response.Body)
	}
}

func TestSyncWorkTracksStaysWithinSelectedSource(t *testing.T) {
	cases := []struct {
		name         string
		query        string
		hasASMR18    bool
		hasAsmrOne   bool
		cacheAsmrOne bool
		wantRequest  string
		wantStatus   int
		wantMessage  string
	}{
		{"ASMR.one lookup", "", false, false, false, "GET asmrone.example", http.StatusNotFound, "ASMR.one 暂无"},
		{"dual prefers ASMR.one filter", "?source=asmrone", true, true, false, "GET asmrone.example", http.StatusNotFound, "ASMR.one 暂无"},
		{"dual prefers ASMR18 filter over cached ASMR.one", "?source=asmr18", true, true, true, "CONNECT asmr18.fans:443", http.StatusBadGateway, "ASMR18"},
		{"all sources uses cached ASMR.one if present", "?source=all", true, false, true, "GET asmrone.example", http.StatusNotFound, "ASMR.one 暂无"},
		{"only ASMR18 uses its own source", "?source=asmrone", true, false, false, "CONNECT asmr18.fans:443", http.StatusBadGateway, "ASMR18"},
		{"only ASMR.one uses its own source", "?source=asmr18", false, true, false, "GET asmrone.example", http.StatusNotFound, "ASMR.one 暂无"},
		{"invalid source", "?source=other", true, true, false, "", http.StatusBadRequest, "无效的音源"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			requests := make(chan string, 2)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case requests <- r.Method + " " + r.Host:
				default:
					t.Error("unexpected extra upstream request")
				}
				if r.Method == http.MethodConnect {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(proxy.Close)
			cfg := config.Default(t.TempDir())
			cfg.AsmrOneBaseURLs = []string{"http://asmrone.example"}
			cfg.ScraperProxy = proxy.URL
			store, err := db.Open(cfg.DBPath())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })

			const workno = "RJ01234567"
			metadata := &dlsite.Metadata{Workno: workno, Title: "Work"}
			if test.hasAsmrOne {
				metadata.AsmrOneID = 1234567
			}
			if test.hasASMR18 {
				_, err = store.SaveASMR18Work(t.Context(), metadata,
					"https://asmr18.fans/boys/rj01234567/", []db.RemoteTrackInput{{
						RelPath: "ASMR18/main.m3u8", StreamURL: "https://cdn3.cloudintech.net/file/RJ01234567/main.m3u8",
					}})
			} else {
				err = store.SaveMetadata(t.Context(), metadata, "", true)
			}
			if err != nil {
				t.Fatal(err)
			}
			if test.cacheAsmrOne {
				if err := store.SaveRemoteTracks(t.Context(), workno, []db.RemoteTrackInput{{
					RelPath: "ASMR.one/main.wav", StreamURL: "https://media.example/main.wav",
				}}, ""); err != nil {
					t.Fatal(err)
				}
			}

			handler := API{Store: store, Cfg: cfg}
			req := httptest.NewRequest(http.MethodPost, "/api/works/"+workno+"/sync-tracks"+test.query, nil)
			req.SetPathValue("workno", workno)
			response := httptest.NewRecorder()
			handler.SyncWorkTracks(response, req)

			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantMessage) {
				t.Fatalf("expected %d with %q, got %d %s", test.wantStatus, test.wantMessage, response.Code, response.Body)
			}
			if test.wantRequest != "" {
				if len(requests) == 0 {
					t.Fatalf("expected request to %s", test.wantRequest)
				}
				if received := <-requests; received != test.wantRequest {
					t.Fatalf("expected request to %s, got %s", test.wantRequest, received)
				}
			}
			if len(requests) != 0 {
				t.Fatalf("received an unexpected additional upstream request: %s", <-requests)
			}
		})
	}
}

func TestWorkDetailDoesNotDiscoverAsmrOneForASMR18Source(t *testing.T) {
	var lookups atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(upstream.Close)
	cfg := config.Default(t.TempDir())
	cfg.AsmrOneEnabled = true
	cfg.AsmrOneBaseURLs = []string{upstream.URL}
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const workno = "RJ01234567"
	metadata := &dlsite.Metadata{Workno: workno, Title: "ASMR18 work", AsmrOneID: 1234567}
	if _, err := store.SaveASMR18Work(t.Context(), metadata,
		"https://asmr18.fans/boys/rj01234567/", []db.RemoteTrackInput{{RelPath: "ASMR18/main.m3u8"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), "DELETE FROM track WHERE workno = ?", workno); err != nil {
		t.Fatal(err)
	}

	handler := API{Store: store, Cfg: cfg}
	req := httptest.NewRequest(http.MethodGet, "/api/works/"+workno, nil)
	req.SetPathValue("workno", workno)
	response := httptest.NewRecorder()
	handler.GetWork(response, req)
	if response.Code != http.StatusOK || lookups.Load() != 0 {
		t.Fatalf("expected detail without ASMR.one discovery, got %d with %d lookups", response.Code, lookups.Load())
	}
}
