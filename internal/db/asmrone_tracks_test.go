package db

import (
	"context"
	"reflect"
	"testing"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestEnrichAsmrOneTrackTitlesMatchesVariantsAndPreservesPlayback(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	workno := "RJ362053"
	meta := &dlsite.Metadata{Workno: workno, Title: "Work", CircleName: "Example circle"}
	if err := store.SaveMetadata(ctx, meta, "", true); err != nil {
		t.Fatal(err)
	}
	tracks := []RemoteTrackInput{
		{RelPath: "SEあり/mp3/02_SEあり.mp3", Duration: 935.742, Ord: 1},
		{RelPath: "SEあり/mp3/01_SEあり.mp3", Duration: 310.442, Ord: 2, StreamURL: "https://example.test/first.mp3"},
		{RelPath: "SEなし/wav/01(No SE).wav", Duration: 308.8, Ord: 3, Title: "Existing title"},
		{RelPath: "SEなし/wav/02(No SE).wav", Duration: 939.2, Ord: 4},
		{RelPath: "Short/01.mp3", Duration: 300, Ord: 5},
		{RelPath: "Short/02.mp3", Duration: 935, Ord: 6},
		{RelPath: "Incomplete/01.mp3", Duration: 310, Ord: 7},
		{RelPath: "With bonus/01.mp3", Duration: 310, Ord: 8},
		{RelPath: "With bonus/02.mp3", Duration: 935, Ord: 9},
		{RelPath: "With bonus/bonus.mp3", Duration: 15, Ord: 10},
		{RelPath: "Named/01 Introduction.mp3", Duration: 310, Ord: 11},
		{RelPath: "Named/02 Ending.mp3", Duration: 935, Ord: 12},
	}
	for i := range tracks {
		if tracks[i].StreamURL == "" {
			tracks[i].StreamURL = "https://example.test/track"
		}
	}
	if err := store.SaveRemoteTracks(ctx, workno, tracks, `[{"type":"text"}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveASMR18Work(ctx, meta, "https://asmr18.fans/boys/rj362053/", []RemoteTrackInput{{
		Title: "Original ASMR18 Stream", RelPath: "ASMR18/file1.m3u8", StreamURL: "https://example.test/stream.m3u8",
	}}); err != nil {
		t.Fatal(err)
	}
	var firstID int64
	if err := store.DB().QueryRowContext(ctx, `SELECT id FROM track WHERE workno = ? AND rel_path = ?`, workno, tracks[1].RelPath).Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO play_position(user_id, track_id, position, updated_at) VALUES (1, ?, 73, 1)`, firstID); err != nil {
		t.Fatal(err)
	}
	before, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil {
		t.Fatal(err)
	}
	entries := []dlsite.TrackListEntry{{Title: " First act ", DurationSeconds: 310}, {Title: "Second act", DurationSeconds: 935}}
	if count, err := store.EnrichAsmrOneTrackTitles(ctx, "rj362053", entries, true); err != nil || count != 3 {
		t.Fatalf("expected 3 dry-run changes, got %d: %v", count, err)
	}
	preview, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil || !reflect.DeepEqual(before, preview) {
		t.Fatalf("dry run changed the work: %v", err)
	}
	if count, err := store.EnrichAsmrOneTrackTitles(ctx, workno, entries, false); err != nil || count != 3 {
		t.Fatalf("expected 3 applied changes, got %d: %v", count, err)
	}
	after, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{
		"SEあり/mp3/01_SEあり.mp3":   "First act",
		"SEあり/mp3/02_SEあり.mp3":   "Second act",
		"SEなし/wav/02(No SE).wav": "Second act",
	}
	for i := range before.Tracks {
		if label := labels[before.Tracks[i].RelPath]; label != "" {
			before.Tracks[i].Title = label
		}
	}
	before.Tree = BuildTrackTree(before.Tracks)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("unexpected work fields or labels after enrichment: %+v", after.Tracks)
	}
	if count, err := store.EnrichAsmrOneTrackTitles(ctx, workno, entries, false); err != nil || count != 0 {
		t.Fatalf("rerun reported %d changes: %v", count, err)
	}
}

func TestAsmrOneResyncPreservesVerifiedTrackTitle(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	workno := "RJ123456"
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: workno, Title: "Work"}, "", true); err != nil {
		t.Fatal(err)
	}
	tracks := []RemoteTrackInput{{
		Title: "Official title", RelPath: "SEあり/mp3/01_SEあり.mp3", Duration: 310,
		StreamURL: "https://example.test/original.mp3",
	}}
	if err := store.SaveRemoteTracks(ctx, workno, tracks, ""); err != nil {
		t.Fatal(err)
	}
	tracks[0].Title = ""
	tracks[0].StreamURL = "https://example.test/refreshed.mp3"
	if err := store.SaveRemoteTracks(ctx, workno, tracks, ""); err != nil {
		t.Fatal(err)
	}
	detail, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Tracks) != 1 || detail.Tracks[0].Title != "Official title" || detail.Tracks[0].StreamURL != tracks[0].StreamURL {
		t.Fatalf("resync changed the title or missed the new stream URL: %+v", detail.Tracks)
	}
}

func TestAsmrOneTrackTitleCandidatesRequireCompleteGenericGroups(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	fixtures := []struct {
		workno string
		tracks []RemoteTrackInput
		want   bool
	}{
		{"RJ362054", []RemoteTrackInput{
			{RelPath: "Voice/トラック1.wav", Duration: 310},
			{RelPath: "Voice/トラック　２.wav", Duration: 935, Title: "Existing second track"},
			{RelPath: "Sound/Tr_01.mp3", Duration: 310},
			{RelPath: "Sound/Trk 02.mp3", Duration: 935},
		}, true},
		{"RJ362053", []RemoteTrackInput{
			{RelPath: "001.mp3", Duration: 310},
			{RelPath: "Track 02.mp3", Duration: 935},
		}, true},
		{"RJ362055", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310},
			{RelPath: "Track 01.mp3", Duration: 935},
		}, false},
		{"RJ362056", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310},
			{RelPath: "03.mp3", Duration: 935},
		}, false},
		{"RJ362057", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310},
			{RelPath: "02.mp3"},
		}, false},
		{"RJ362058", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310},
			{RelPath: "02.wav", Duration: 935},
		}, false},
		{"RJ362059", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310, Title: "First track"},
			{RelPath: "02.mp3", Duration: 935, Title: "Second track"},
		}, false},
		{"RJ362060", []RemoteTrackInput{
			{RelPath: "Track 01.mp3", Duration: 310},
			{RelPath: "Track 02Evening walk.mp3", Duration: 935},
		}, false},
		{"RJ362061", []RemoteTrackInput{
			{RelPath: "01.mp3", Duration: 310},
			{RelPath: "02.mp3", Duration: 935},
			{RelPath: "Bonus.mp3", Duration: 120},
		}, false},
	}
	for _, fixture := range fixtures {
		if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: fixture.workno, Title: "Work"}, "", true); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveRemoteTracks(ctx, fixture.workno, fixture.tracks, ""); err != nil {
			t.Fatal(err)
		}
		if got, err := store.HasAsmrOneTrackTitleCandidate(ctx, fixture.workno); err != nil || got != fixture.want {
			t.Fatalf("%s candidate = %v, %v; want %v", fixture.workno, got, err, fixture.want)
		}
	}
	worknos, err := store.ListAsmrOneTrackTitleCandidates(ctx)
	want := []string{"RJ362053", "RJ362054"}
	if err != nil || !reflect.DeepEqual(worknos, want) {
		t.Fatalf("candidate list = %v, %v; want %v", worknos, err, want)
	}
	entries := []dlsite.TrackListEntry{{Title: "First act", DurationSeconds: 310}, {Title: "Second act", DurationSeconds: 935}}
	if count, err := store.EnrichAsmrOneTrackTitles(ctx, want[0], entries, false); err != nil || count != 2 {
		t.Fatalf("apply returned %d, %v", count, err)
	}
	if eligible, err := store.HasAsmrOneTrackTitleCandidate(ctx, want[0]); err != nil || eligible {
		t.Fatalf("enriched work stayed eligible: %v, %v", eligible, err)
	}
}

func TestEnrichAsmrOneTrackTitlesChecksNumberedNamedAnchorsAndZeroBasedGroups(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	workno := "RJ01201327"
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: workno, Title: "Work"}, "", true); err != nil {
		t.Fatal(err)
	}
	tracks := []RemoteTrackInput{
		{RelPath: "環境音なし/１話　環境音なし.wav", Duration: 1209.1},
		{RelPath: "環境音なし/第2話　環境音なし.wav", Duration: 694.8},
		{RelPath: "環境音なし/3.エピローグ　環境音なし.wav", Duration: 8.7},
		{RelPath: "Original/00.序章.mp3", Duration: 1209.2},
		{RelPath: "Original/Chapter 01.mp3", Duration: 694.9},
		{RelPath: "Original/02.mp3", Duration: 8.0},
		{RelPath: "Alternate/1話.wav", Duration: 1209.3},
		{RelPath: "Alternate/2話.wav", Duration: 694.4},
		{RelPath: "Alternate/3.エピローグ.wav", Duration: 11.0},
	}
	for i := range tracks {
		tracks[i].StreamURL = "https://example.test/track"
	}
	if err := store.SaveRemoteTracks(ctx, workno, tracks, ""); err != nil {
		t.Fatal(err)
	}
	entries := []dlsite.TrackListEntry{
		{Title: "Beginning of the story", DurationSeconds: 1209},
		{Title: "Second act", DurationSeconds: 695},
		{Title: "End of the story", DurationSeconds: 8},
	}
	if count, err := store.EnrichAsmrOneTrackTitles(ctx, workno, entries, false); err != nil || count != 4 {
		t.Fatalf("expected 4 applied labels, got %d: %v", count, err)
	}
	detail, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{
		"環境音なし/１話　環境音なし.wav":      "Beginning of the story",
		"環境音なし/第2話　環境音なし.wav":     "Second act",
		"Original/Chapter 01.mp3": "Second act",
		"Original/02.mp3":         "End of the story",
	}
	for _, track := range detail.Tracks {
		if track.Title != labels[track.RelPath] {
			t.Errorf("title for %s = %q; want %q", track.RelPath, track.Title, labels[track.RelPath])
		}
	}
}
