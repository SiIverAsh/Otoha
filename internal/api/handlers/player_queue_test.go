package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/history"
)

func TestHistoryQueueFiltersEachTrackAndKeepsPlaylistOrder(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := config.Default(t.TempDir())
	a := &API{Store: store, Cfg: cfg, History: history.NewService(store, cfg)}
	ctx := t.Context()
	work := &dlsite.Metadata{
		Workno: "RJ123456", Title: "Visible", AgeCategory: dlsite.AgeGeneral,
		VAs: []string{"Actor"}, Tags: []string{"Tag"},
	}
	if _, err := store.SaveASMR18Work(ctx, work, "page", []db.RemoteTrackInput{{
		RelPath: "ASMR18/file1.m3u8", StreamURL: "https://example.invalid/secret.m3u8",
		Chapters: []db.Chapter{{Title: "First", Start: 0}, {Title: "Last", Start: 60}},
	}}); err != nil {
		t.Fatal(err)
	}
	detail, err := store.GetWorkDetail(ctx, work.Workno, 1)
	if err != nil || len(detail.Tracks) != 2 {
		t.Fatalf("load segmented tracks: %v, %v", detail, err)
	}
	first, last := detail.Tracks[0], detail.Tracks[1]
	storage, err := store.UpsertStorage(ctx, "local", "Main", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertScannedWork(ctx, storage.ID, "RJ100003", "Hidden", "RJ100003", dlsite.AgeR18, "", []db.ScannedTrackInput{
		{RelPath: "private.wav", Size: 1000, Ord: 1},
	}); err != nil {
		t.Fatal(err)
	}
	restricted, err := store.GetWorkDetail(ctx, "RJ100003", 1)
	if err != nil {
		t.Fatal(err)
	}
	privateID := restricted.Tracks[0].ID
	result, err := a.History.RecordHeartbeat(ctx, history.HeartbeatRequest{
		UserID: 1, Workno: work.Workno, TrackID: last.ID,
		Queue: &history.QueueSnapshot{Playlist: true, TrackIDs: []int64{last.ID, privateID, first.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		age  string
		user int64
		want []int64
	}{
		{"general", 1, []int64{last.ID, first.ID}},
		{"all", 1, []int64{last.ID, privateID, first.ID}},
		{"all", 2, nil},
		{"r18", 1, nil},
	} {
		r := httptest.NewRequest(http.MethodGet, "/?age="+tc.age, nil)
		r.SetPathValue("id", fmt.Sprint(result.SessionID))
		w := httptest.NewRecorder()
		a.HistoryQueue(w, r.WithContext(WithUser(ctx, &db.User{ID: tc.user})))
		var response struct {
			Tracks []history.QueueTrack `json:"tracks"`
		}
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("queue response for %+v: %d %s", tc, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Tracks) != len(tc.want) {
			t.Fatalf("wrong visibility for %+v: %v", tc, response.Tracks)
		}
		for i, id := range tc.want {
			tr := response.Tracks[i]
			if tr.ID != id || tr.StreamIsHLS != (id != privateID) {
				t.Fatalf("unexpected track %v", tr)
			}
			if id == last.ID && (tr.StartSeconds == nil || *tr.StartSeconds != 60 ||
				len(tr.WorkVAs) != 1 || len(tr.WorkTags) != 1) {
				t.Fatalf("missing segment metadata: %+v", tr)
			}
		}
	}
}
