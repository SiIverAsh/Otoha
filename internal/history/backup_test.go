package history

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func sampleListening(t *testing.T) (*Service, time.Time) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Default(t.TempDir())
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	service := NewService(store, cfg)
	today := time.Date(2026, 12, 23, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	metadata := []*dlsite.Metadata{
		{Workno: "RJ100001", Title: "One", CircleName: "Studio", VAs: []string{"B", "A"}, Tags: []string{"Rain"}, AgeCategory: 1, ReleaseDate: "2020-01-01"},
		{Workno: "RJ100002", Title: "Two", CircleName: "Studio", VAs: []string{"A"}, AgeCategory: 1, ReleaseDate: "2025-05-04"},
		{Workno: "RJ100003", Title: "Hidden", CircleName: "Other", VAs: []string{"Z"}, AgeCategory: 3},
		{Workno: "RJ100004", Title: "Unknown credits", AgeCategory: 1},
	}
	for index, work := range metadata {
		if err := store.SaveMetadata(ctx, work, "", true); err != nil {
			t.Fatal(err)
		}
		id := int64(index + 1)
		if _, err := store.DB().ExecContext(ctx, "INSERT INTO track (id, workno, rel_path) VALUES (?, ?, 'folder/part.wav')", id, work.Workno); err != nil {
			t.Fatal(err)
		}
		for _, user := range []int64{1, 2} {
			_, err := service.RecordHeartbeat(ctx, HeartbeatRequest{
				UserID: user, Workno: work.Workno, TrackID: id, Position: 13, ListenedDelta: 60,
				Queue:   &QueueSnapshot{TrackIDs: []int64{id}, PlaybackRate: 1.5},
				NowUnix: today.Unix() + id,
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return service, today
}

func TestWeeklyCreditsRespectRatingsAndCountSessionsOnlyOnce(t *testing.T) {
	s, today := sampleListening(t)
	week, err := s.WeeklyRanking(t.Context(), 1, "general", today, "")
	if err != nil {
		t.Fatal(err)
	}
	if week.Start.Weekday() != time.Monday || !week.End.Equal(today) || week.Seconds != 240 ||
		week.MissingActors != 60 || week.MissingCircles != 60 || week.Hidden != 60 ||
		!reflect.DeepEqual(week.Actors, []Credit{{"A", 120}, {"B", 60}}) ||
		!reflect.DeepEqual(week.Circles, []Credit{{"Studio", 120}}) {
		t.Fatalf("bad week: %+v", week)
	}
	previous, err := s.WeeklyRanking(t.Context(), 1, "all", today, "2026-12-16")
	if err != nil || previous.Seconds != 0 || previous.End.Weekday() != time.Sunday {
		t.Fatalf("bad prior week: %+v, %v", previous, err)
	}
}

func TestHistoryReleaseOrderPagesAndUnknownDates(t *testing.T) {
	s, _ := sampleListening(t)
	for _, tc := range []struct {
		order string
		page  int
		want  string
	}{
		{"asc", 1, "One"}, {"desc", 1, "Two"}, {"desc", 999, "Unknown credits"}, {"", 1, "Unknown credits"},
	} {
		items, total, err := s.SortedHistory(t.Context(), 1, "general", tc.page, 1, tc.order)
		if err != nil || total != 3 || len(items) != 1 || items[0].WorkTitle != tc.want {
			t.Fatalf("%+v: %v (%d), %v", tc, items, total, err)
		}
	}
}

func TestPersonalBackupRoundTripAndRollback(t *testing.T) {
	s, _ := sampleListening(t)
	ctx := t.Context()
	before, summaries, err := s.Export(ctx, 1)
	if err != nil || len(before.Sessions) != 4 || len(before.Positions) != 4 || len(before.Progress) != 4 ||
		len(summaries) != 4 || len(summaries["RJ100001"].Actors) != 2 || before.Sessions[0].Queue.PlaybackRate != 1.5 {
		t.Fatalf("export: %+v, %+v, %v", before, summaries, err)
	}
	bad := before
	bad.Positions = []SavedPosition{{Workno: "RJ100001", TrackID: 2}}
	if err := s.Restore(ctx, 1, bad); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("mismatched track: %v", err)
	}
	if err := s.Restore(ctx, 1, Backup{}); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("incomplete backup: %v", err)
	}
	check := func(userID int64) {
		t.Helper()
		got, _, err := s.Export(ctx, userID)
		if err != nil || !reflect.DeepEqual(got, before) {
			t.Fatalf("user %d after restore: %+v, %v", userID, got, err)
		}
	}
	check(1)
	if err := s.Restore(ctx, 1, Backup{Sessions: []SavedSession{}, Positions: []SavedPosition{}, Progress: []SavedProgress{}}); err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := s.Restore(ctx, 1, before); err != nil {
		t.Fatal(err)
	}
	check(1)
}

func TestExportRepairsLegacyQueuesThatNoLongerPointAtCurrentTrack(t *testing.T) {
	s, _ := sampleListening(t)
	ctx := t.Context()
	for _, tc := range []struct {
		queue         string
		expectedIndex int
	}{
		{`{"track_ids":[2,1],"current_index":0}`, 1},
		{`{"track_ids":[2,3],"current_index":0}`, -1},
	} {
		_, err := s.store.DB().ExecContext(ctx, "UPDATE listen_history SET queue_ctx = ? WHERE user_id = 1 AND track_id = 1", tc.queue)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, _, err := s.Export(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range snapshot.Sessions {
			if entry.TrackID != 1 {
				continue
			}
			if tc.expectedIndex < 0 {
				if entry.Queue != nil {
					t.Errorf("stale queue: %+v", entry.Queue)
				}
			} else if entry.Queue == nil || entry.Queue.CurrentIndex != tc.expectedIndex {
				t.Errorf("wrong queue: %+v", entry.Queue)
			}
		}
		if err := s.Restore(ctx, 1, snapshot); err != nil {
			t.Errorf("cannot restore exported backup: %v", err)
		}
	}
}
