package scrape

import (
	"context"
	"testing"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestTrackTitleEnrichmentVerifiesUnknownASMR18EndAfterCheckingKnownCuts(t *testing.T) {
	ctx := context.Background()
	store := asmr18TestStore(t)
	const workno = "RJ123456"
	const mediaURL = "https://cdn3.cloudintech.net/file/RJ123456/main.m3u8"
	_, err := store.SaveASMR18Work(ctx, &dlsite.Metadata{Workno: workno, Title: "Work"},
		"https://asmr18.fans/allages/rj123456/", []db.RemoteTrackInput{
			{RelPath: "ASMR18/file1-1.m3u8", StreamURL: mediaURL, Ord: 1,
				Chapters: []db.Chapter{{Title: "01", Start: 0}, {Title: "02", Start: 30}}},
		})
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := store.ListASMR18TrackTitleCandidates(ctx, []string{workno})
	if err != nil || len(candidates) != 1 || !candidates[0].NeedsDuration {
		t.Fatalf("expected one ASMR18 work with unknown final duration: %+v, %v", candidates, err)
	}
	work := TrackTitleWork{Workno: workno, ASMR18: candidates}
	media := &stubASMR18Media{duration: 75.2}
	enricher := &TrackTitleEnricher{
		media: media,
		dlsite: stubDLsiteTrackList{entries: []dlsite.TrackListEntry{
			{Title: "Opening", DurationSeconds: 40},
			{Title: "Ending", DurationSeconds: 35},
		}},
	}
	result, err := enricher.Enrich(ctx, store, work, false)
	if err != nil || result.MismatchedGroups != 1 || media.calls != 0 {
		t.Fatalf("known cut mismatch should avoid HLS lookup: result=%+v calls=%d err=%v", result, media.calls, err)
	}

	enricher.dlsite = stubDLsiteTrackList{entries: []dlsite.TrackListEntry{
		{Title: "Opening", DurationSeconds: 30},
		{Title: "Ending", DurationSeconds: 45},
	}}
	result, err = enricher.Enrich(ctx, store, work, false)
	if err != nil || result.ASMR18Titles != 2 || media.calls != 1 {
		t.Fatalf("expected both titles after checking the media length: result=%+v calls=%d err=%v", result, media.calls, err)
	}
	detail, err := store.GetWorkDetail(ctx, workno, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tracks := detail.Tracks; len(tracks) != 2 || tracks[0].Title != "Opening" ||
		tracks[1].Title != "Ending" || tracks[1].EndSeconds != nil {
		t.Fatalf("title write changed the saved timeline or omitted a title: %+v", tracks)
	}
}
