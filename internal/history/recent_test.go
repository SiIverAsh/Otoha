package history

import (
	"testing"
	"time"
)

func TestHistoryLocalFilterMatchesLiteralWorkMetadataBeforePagination(t *testing.T) {
	service, _ := sampleListening(t)
	ctx := t.Context()
	if _, err := service.store.DB().ExecContext(ctx,
		"UPDATE work SET series_name = ? WHERE workno = 'RJ100002'", "青い夜 100%_Mix"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, filter, age string
		page, total       int
		want              string
	}{
		{"title", "nE", "general", 1, 1, "One"},
		{"number", "rj100002", "general", 1, 1, "Two"},
		{"circle", "sTudIo", "general", 2, 2, "One"},
		{"actor", "B", "general", 1, 1, "One"},
		{"tag", "RAIn", "general", 1, 1, "One"},
		{"series", "青い夜", "general", 1, 1, "Two"},
		{"percent", "%", "general", 1, 1, "Two"},
		{"underscore", "_", "general", 1, 1, "Two"},
		{"quote", "' OR 1=1 --", "general", 1, 0, ""},
		{"hidden", "Z", "general", 1, 0, ""},
		{"visible", "Z", "r18", 1, 1, "Hidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := PageOptions{Grouping: ByWork, LocalFilter: tc.filter, PageSize: 1, Page: tc.page, ReleaseOrder: "desc"}
			entries, total, err := service.HistoryPage(ctx, 1, tc.age, opts)
			if err != nil || total != tc.total || len(entries) != min(1, tc.total) {
				t.Fatalf("filter %q: got %v (%d), %v", tc.filter, entries, total, err)
			}
			if len(entries) > 0 && entries[0].WorkTitle != tc.want {
				t.Fatalf("filter %q: got %q, want %q", tc.filter, entries[0].WorkTitle, tc.want)
			}
		})
	}
}

func TestHistoryByWorkGroupsBeforeOrderingAndPaging(t *testing.T) {
	service, today := sampleListening(t)
	ctx := t.Context()
	const queue = `{"track_ids":[1],"playback_rate":1.25}`
	latest := today.Add(time.Hour).Unix()
	_, err := service.store.DB().ExecContext(ctx, `
		INSERT INTO listen_history (user_id, workno, track_id, started_at, last_at, position, listened, queue_ctx)
		VALUES (1, 'RJ100001', 1, ?1, ?1, 20, 10, ''),
		       (1, 'RJ100001', 1, ?1, ?1, 30, 10, ?2),
		       (1, 'RJ100001', 1, ?1-5, ?1-5, 40, 10, ''),
		       (2, 'RJ100001', 1, ?1+5, ?1+5, 50, 10, '')
	`, latest, queue)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		age, order  string
		page, total int
		want        string
	}{
		{"general", "", 0, 3, "One"},
		{"general", "", 2, 3, "Unknown credits"},
		{"general", "asc", 2, 3, "Two"},
		{"general", "desc", 1, 3, "Two"},
		{"general", "desc", 2, 3, "One"},
		{"general", "asc", 999, 3, "Unknown credits"},
		{"r18", "", 1, 1, "Hidden"},
		{"all", "", 3, 4, "Hidden"},
	} {
		opts := PageOptions{Grouping: ByWork, PageSize: 1, Page: tc.page, ReleaseOrder: tc.order}
		entries, total, err := service.HistoryPage(ctx, 1, tc.age, opts)
		if err != nil || total != tc.total || len(entries) != 1 || entries[0].WorkTitle != tc.want {
			t.Fatalf("%+v: got %v (%d), %v", tc, entries, total, err)
		}
		entry := entries[0]
		if tc.want == "One" && (entry.Position != 30 || entry.LastAt != latest || entry.QueueCtx != queue || entry.Listened != 10) {
			t.Fatalf("incorrect resume state: %+v", entry)
		}
	}
	recent, err := service.ListRecent(ctx, 1, "general", 2)
	if err != nil || len(recent) != 2 || recent[0].QueueCtx != queue || recent[1].WorkTitle != "Unknown credits" {
		t.Fatalf("recent works: %v, %v", recent, err)
	}
	_, total, err := service.ListHistory(ctx, 1, "general", 1, 10)
	if err != nil || total != 6 {
		t.Fatalf("session list: got %d sessions, %v", total, err)
	}
	seconds, err := service.TotalListening(ctx, 1, "general")
	if err != nil || seconds != 210 {
		t.Fatalf("total listening: got %v seconds, %v", seconds, err)
	}
	backup, _, err := service.Export(ctx, 1)
	if err != nil || len(backup.Sessions) != 7 {
		t.Fatalf("export: got %d sessions, %v", len(backup.Sessions), err)
	}
}

func TestDeleteWorkHistoryIsScopedToOneAccountAndWork(t *testing.T) {
	service, today := sampleListening(t)
	ctx := t.Context()
	if _, err := service.store.DB().ExecContext(ctx,
		"INSERT INTO track (id, workno, rel_path) VALUES (5, 'RJ100001', 'next.wav')"); err != nil {
		t.Fatal(err)
	}
	next, err := service.RecordHeartbeat(ctx, HeartbeatRequest{
		UserID: 1, Workno: "RJ100001", TrackID: 5, Position: 22, NowUnix: today.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteWorkHistory(ctx, 2, next.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteWorkHistory(ctx, 1, next.SessionID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user int64
		want int
	}{{1, 3}, {2, 4}} {
		backup, _, err := service.Export(ctx, tc.user)
		if err != nil || len(backup.Sessions) != tc.want || len(backup.Positions) != tc.want || len(backup.Progress) != 4 {
			t.Fatalf("user %d: %+v, %v", tc.user, backup, err)
		}
	}
}

func TestDeletePastSessionKeepsNewerPosition(t *testing.T) {
	for _, tc := range []struct {
		name string
		gap  int64
	}{{"later time", 60}, {"same time and later ID", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			service, today := sampleListening(t)
			ctx := t.Context()
			latest := today.Add(time.Hour).Unix()
			if _, err := service.RecordHeartbeat(ctx, HeartbeatRequest{
				UserID: 1, Workno: "RJ100001", TrackID: 1, Position: 99, NowUnix: latest,
			}); err != nil {
				t.Fatal(err)
			}
			// A restored backup can contain sessions ending in the same second.
			if _, err := service.store.DB().ExecContext(ctx, `
				UPDATE listen_history SET last_at = ? WHERE id = 1`, latest-tc.gap); err != nil {
				t.Fatal(err)
			}
			if err := service.DeleteEntry(ctx, 1, 1); err != nil {
				t.Fatal(err)
			}
			var position float64
			err := service.store.DB().QueryRowContext(ctx,
				"SELECT position FROM play_position WHERE user_id = 1 AND track_id = 1",
			).Scan(&position)
			if err != nil || position != 99 {
				t.Fatalf("expected newer position after deleting a past session, got %v, %v", position, err)
			}
		})
	}
}
