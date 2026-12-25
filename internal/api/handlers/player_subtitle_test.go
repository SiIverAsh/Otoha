package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestRemoteSubtitleResponse(t *testing.T) {
	for _, tc := range []struct {
		status     int
		retryAfter string
	}{
		{http.StatusTooManyRequests, "30"},
		{http.StatusNotFound, ""},
		{http.StatusOK, ""},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					if _, err := fmt.Fprint(w, "[00:00.00]测试"); err != nil {
						t.Error(err)
					}
				}
			}))
			defer upstream.Close()
			store, err := db.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx := t.Context()
			work := &dlsite.Metadata{Workno: "RJ100001", Title: "Example"}
			if _, err := store.SaveASMR18Work(ctx, work, "page", []db.RemoteTrackInput{{
				RelPath: "ASMR18/example.m3u8", StreamURL: "https://example.invalid/audio",
				SubtitleURL: upstream.URL + "/sample.lrc?token=secret",
			}}); err != nil {
				t.Fatal(err)
			}
			detail, err := store.GetWorkDetail(ctx, work.Workno, 1)
			if err != nil || len(detail.Tracks) != 1 {
				t.Fatalf("load test track: %v, %v", detail, err)
			}
			a := &API{Store: store, Cfg: config.Default(t.TempDir())}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.SetPathValue("trackId", fmt.Sprint(detail.Tracks[0].ID))
			w := httptest.NewRecorder()
			a.GetSubtitle(w, req)
			if w.Code != tc.status || w.Header().Get("Retry-After") != tc.retryAfter {
				t.Fatalf("response status %d, headers %v, body %s", w.Code, w.Header(), w.Body)
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Fatal("signed URL included in subtitle response")
			}
			if tc.status == http.StatusOK && !strings.Contains(w.Body.String(), "sample.lrc") {
				t.Fatalf("missing file name: %s", w.Body)
			}
		})
	}
}
