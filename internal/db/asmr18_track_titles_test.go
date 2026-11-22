package db

import (
	"context"
	"reflect"
	"testing"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestASMR18TrackTitleEnrichmentPreservesPlayback(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	workno := "RJ123456"
	saveASMR18TitleFixture(t, store, workno, 180, []Chapter{
		{Title: "Track 01", Start: 0},
		{Title: "Native second title", Start: 60},
		{Title: "トラック　３", Start: 120},
	})
	candidates, err := store.ListASMR18TrackTitleCandidates(ctx, []string{"rj123456"})
	if err != nil || len(candidates) != 1 || candidates[0].NeedsDuration || candidates[0].GenericTitles != 2 {
		t.Fatalf("unexpected candidates: %+v, %v", candidates, err)
	}
	candidate := candidates[0]
	before, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil || len(before.Tracks) != 3 {
		t.Fatalf("expected 3 split tracks: %+v, %v", before, err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO play_position(user_id, track_id, position, updated_at) VALUES (1, ?, 24, 1)`, before.Tracks[0].ID); err != nil {
		t.Fatal(err)
	}
	before.Tracks[0].PlayPosition = 24
	before.Tree = BuildTrackTree(before.Tracks)
	entries := []dlsite.TrackListEntry{
		{Title: "First act", DurationSeconds: 60},
		{Title: "Official second title", DurationSeconds: 60},
		{Title: "Third act", DurationSeconds: 60},
	}
	if !candidate.MatchesKnownDurations(entries) {
		t.Fatal("expected numbered titles and all known durations to match")
	}
	if count, err := store.EnrichASMR18TrackTitles(ctx, candidate, entries, 0, true); err != nil || count != 2 {
		t.Fatalf("dry run returned %d updates: %v", count, err)
	}
	preview, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil || !reflect.DeepEqual(before, preview) {
		t.Fatalf("dry run changed stored data: %v", err)
	}
	if count, err := store.EnrichASMR18TrackTitles(ctx, candidate, entries, 0, false); err != nil || count != 2 {
		t.Fatalf("apply returned %d updates: %v", count, err)
	}
	before.Tracks[0].Title = "First act"
	before.Tracks[2].Title = "Third act"
	before.Tree = BuildTrackTree(before.Tracks)
	after, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("title update changed playlist identity, timings, URL or position: %+v, %v", after, err)
	}
	remaining, err := store.ListASMR18TrackTitleCandidates(ctx, nil)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("enriched stream stayed among candidates: %+v, %v", remaining, err)
	}
}

func TestASMR18TrackTitleEnrichmentRequiresVerifiedFinalDuration(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	workno := "RJ123456"
	saveASMR18TitleFixture(t, store, workno, 0, []Chapter{{Title: "０", Start: 0}, {Title: "Chapter 1", Start: 60}})
	candidates, err := store.ListASMR18TrackTitleCandidates(ctx, nil)
	if err != nil || len(candidates) != 1 || !candidates[0].NeedsDuration {
		t.Fatalf("open-ended segment was not reported as a candidate: %+v, %v", candidates, err)
	}
	candidate := candidates[0]
	entries := []dlsite.TrackListEntry{{Title: "First act", DurationSeconds: 60}, {Title: "Last act", DurationSeconds: 8}}
	if !candidate.MatchesKnownDurations(entries) {
		t.Fatal("open-ended final blocked preflight of the known first track")
	}
	for _, insufficient := range []float64{0, 71} {
		if got, err := store.EnrichASMR18TrackTitles(ctx, candidate, entries, insufficient, false); err != nil || got != 0 {
			t.Fatalf("inadequate duration %g returned %d updates: %v", insufficient, got, err)
		}
	}
	if count, err := store.EnrichASMR18TrackTitles(ctx, candidate, entries, 68.4, false); err != nil || count != 2 {
		t.Fatalf("matched probe returned %d updates: %v", count, err)
	}
	after, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil || len(after.Tracks) != 2 || after.Tracks[1].Title != "Last act" || after.Tracks[1].Duration != nil || after.Tracks[1].EndSeconds != nil {
		t.Fatalf("title update changed the final track's open-ended timing: %+v, %v", after, err)
	}
}

func TestASMR18TrackTitleCandidatesIncludeAmbiguousOrdinalsForReporting(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	saveASMR18TitleFixture(t, store, "RJ123456", 120, []Chapter{{Title: "02", Start: 0}, {Title: "01", Start: 60}})
	saveASMR18TitleFixture(t, store, "RJ123457", 120, []Chapter{{Title: "01 (No SE)", Start: 0}, {Title: "A named second track", Start: 60}})
	candidates, err := store.ListASMR18TrackTitleCandidates(ctx, nil)
	if err != nil || len(candidates) != 1 || candidates[0].Workno != "RJ123456" {
		t.Fatalf("expected only the ASMR18 numbered candidate: %+v, %v", candidates, err)
	}
	entries := []dlsite.TrackListEntry{{Title: "First act", DurationSeconds: 60}, {Title: "Last act", DurationSeconds: 60}}
	if candidates[0].MatchesKnownDurations(entries) {
		t.Fatal("unexpected match for reversed track numbering")
	}
	if count, err := store.EnrichASMR18TrackTitles(ctx, candidates[0], entries, 0, false); err != nil || count != 0 {
		t.Fatalf("ambiguous numbering returned %d updates: %v", count, err)
	}
}

func saveASMR18TitleFixture(t *testing.T, store *Store, workno string, duration float64, chapters []Chapter) {
	t.Helper()
	meta := &dlsite.Metadata{Workno: workno, Title: "Fixture"}
	tracks := []RemoteTrackInput{{
		Title: "Source", RelPath: "ASMR18/file1.m3u8", StreamURL: "https://example.test/full.m3u8",
		Duration: duration, Chapters: chapters,
	}}
	if _, err := store.SaveASMR18Work(context.Background(), meta, "page", tracks); err != nil {
		t.Fatal(err)
	}
}
