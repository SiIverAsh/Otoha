package history

import (
	"encoding/json"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestPlaybackForWorkIsScopedToSourceAndAccount(t *testing.T) {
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
	service := NewService(store, config.Default(t.TempDir()))
	work := &dlsite.Metadata{Workno: "RJ111111", Title: "Demo", AgeCategory: dlsite.AgeGeneral}
	if _, err := store.SaveASMR18Work(ctx, work, "page", []db.RemoteTrackInput{{
		RelPath: "ASMR18/file1.m3u8", StreamURL: "https://example.invalid/stream",
	}}); err != nil {
		t.Fatal(err)
	}
	detail, err := store.GetWorkDetail(ctx, work.Workno, 1)
	if err != nil || len(detail.Tracks) != 1 {
		t.Fatalf("load track: %+v, %v", detail, err)
	}
	id := detail.Tracks[0].ID
	snapshot := &QueueSnapshot{TrackIDs: []int64{id}, PlaybackRate: 1.25}
	for _, position := range []float64{4, 7} {
		if _, err := service.RecordHeartbeat(ctx, HeartbeatRequest{
			UserID: 1, Workno: work.Workno, TrackID: id, Position: position,
			Queue: snapshot,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		user   int64
		source db.WorkSource
		found  bool
	}{
		{1, db.ASMR18Source, true},
		{1, db.AllWorkSources, true},
		{2, db.ASMR18Source, false},
		{1, db.ASMRoneSource, false},
	} {
		result, err := PlaybackForWork(ctx, store, tc.user, work.Workno, tc.source)
		if err != nil || tc.found != (result != nil) {
			t.Fatalf("lookup %+v: %+v, %v", tc, result, err)
		}
		if !tc.found {
			continue
		}
		var saved QueueSnapshot
		if err := json.Unmarshal([]byte(result.QueueCtx), &saved); err != nil {
			t.Fatal(err)
		}
		if result.TrackID != id || result.Position != 7 || saved.PlaybackRate != 1.25 {
			t.Fatalf("wrong checkpoint: %+v, %+v", result, saved)
		}
	}
}
