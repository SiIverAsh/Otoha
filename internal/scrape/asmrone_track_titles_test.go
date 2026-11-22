package scrape

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

type asmrOneTrackFixture map[int][]asmrone.RemoteAudioTrack

func (asmrOneTrackFixture) FetchWorksPage(context.Context, int, int, string, string, bool) ([]*dlsite.Metadata, asmrone.PaginationInfo, error) {
	return nil, asmrone.PaginationInfo{}, errors.New("unexpected catalog request")
}

func (f asmrOneTrackFixture) FetchTracks(_ context.Context, id int) (*asmrone.TracksBundle, error) {
	return &asmrone.TracksBundle{AudioTracks: f[id]}, nil
}

type dlsiteTrackListFixture struct {
	worknos []string
	err     error
}

func (f *dlsiteTrackListFixture) FetchTrackList(_ context.Context, workno string) ([]dlsite.TrackListEntry, error) {
	f.worknos = append(f.worknos, workno)
	if f.err != nil {
		return nil, f.err
	}
	return []dlsite.TrackListEntry{
		{Title: "Opening", DurationSeconds: 120},
		{Title: "Ending", DurationSeconds: 340},
	}, nil
}

func TestSyncWorkRemoteTracksEnrichesNumberedFilesAndRetainsTitles(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "otoha.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const namedWork = "RJ100002"
	const numberedWork = "RJ100001"
	for _, workno := range []string{numberedWork, namedWork} {
		if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: workno, Title: "Test work"}, "", true); err != nil {
			t.Fatal(err)
		}
	}

	trackLists := &dlsiteTrackListFixture{}
	client := &AsmrOneClient{
		trackLists: trackLists,
		source: asmrOneTrackFixture{
			100001: {
				{RelPath: "mp3/Track 01.mp3", Ord: 1, Duration: 120.25},
				{RelPath: "mp3/Track 02.mp3", Ord: 2, Duration: 340.8},
			},
			100002: {
				{RelPath: "First scene.mp3", Ord: 1, Duration: 120.25},
				{RelPath: "Second scene.mp3", Ord: 2, Duration: 340.8},
			},
		},
	}
	trackLists.err = errors.New("DLsite unavailable")
	if count, err := SyncWorkRemoteTracks(ctx, store, client, numberedWork, 0); err != nil || count != 2 {
		t.Fatalf("ASMR.one files should still sync: count=%d err=%v", count, err)
	}
	detail, err := store.GetWorkDetail(ctx, numberedWork, 1)
	if err != nil || len(detail.Tracks) != 2 || detail.Tracks[0].Title != "" {
		t.Fatalf("failed title lookup should leave ASMR.one files usable: detail=%+v err=%v", detail, err)
	}
	firstID := detail.Tracks[0].ID

	trackLists.err = nil
	for _, workno := range []string{numberedWork, numberedWork, namedWork} {
		if count, err := SyncWorkRemoteTracks(ctx, store, client, workno, 0); err != nil || count != 2 {
			t.Fatalf("sync %s: count=%d err=%v", workno, count, err)
		}
	}
	if len(trackLists.worknos) != 2 || trackLists.worknos[0] != numberedWork || trackLists.worknos[1] != numberedWork {
		t.Fatalf("should only request DLsite for still-untitled numbered tracks: %v", trackLists.worknos)
	}
	detail, err = store.GetWorkDetail(ctx, numberedWork, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first := detail.Tracks[0]; first.Title != "Opening" || first.RelPath != "mp3/Track 01.mp3" || first.ID != firstID {
		t.Fatalf("expected official label on existing playable file, got %+v", first)
	}
	if second := detail.Tracks[1]; second.Title != "Ending" {
		t.Fatalf("expected second official label, got %+v", second)
	}
}
