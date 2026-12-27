package scrape

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

type liveAsmrOneFixture struct {
	metadata *dlsite.Metadata
	tracks   []asmrone.RemoteAudioTrack
	worknos  []string
	trackIDs []int
}

func (fixture *liveAsmrOneFixture) Fetch(_ context.Context, workno string) (*dlsite.Metadata, error) {
	fixture.worknos = append(fixture.worknos, workno)
	return fixture.metadata, nil
}

func (fixture *liveAsmrOneFixture) FetchTracks(_ context.Context, id int) (*asmrone.TracksBundle, error) {
	fixture.trackIDs = append(fixture.trackIDs, id)
	return &asmrone.TracksBundle{AudioTracks: fixture.tracks}, nil
}

func TestSaveLiveAsmrOneWorkUsesReturnedSourceIDAndImportsOnlyOpenedWork(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "otoha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const workno = "RJ01234567"
	fixture := &liveAsmrOneFixture{
		metadata: &dlsite.Metadata{Workno: workno, Title: "Online work", AsmrOneID: 56789},
		tracks: []asmrone.RemoteAudioTrack{
			{RelPath: "track.wav", StreamURL: "https://media.example/track.wav"},
		},
	}

	if err := saveLiveAsmrOneWork(t.Context(), store, fixture, workno); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fixture.worknos, []string{workno}) || !reflect.DeepEqual(fixture.trackIDs, []int{56789}) {
		t.Fatalf("work/track requests = %v/%v", fixture.worknos, fixture.trackIDs)
	}
	worknos, err := store.ListAsmrOneWorknos(t.Context())
	if err != nil || !reflect.DeepEqual(worknos, []string{workno}) {
		t.Fatalf("saved work numbers = %v, error %v", worknos, err)
	}
	detail, err := store.GetRemoteWorkDetail(t.Context(), workno, 1, db.ASMRoneSource)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Title != "Online work" || len(detail.Tracks) != 1 || detail.Tracks[0].ID == 0 {
		t.Fatalf("unexpected saved work: %+v", detail)
	}
}

func TestSaveLiveAsmrOneWorkRefreshesCatalogOnlyAndRetainsTracksOnFailure(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "otoha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const workno = "RJ01234567"
	ctx := t.Context()
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: workno, Title: "Existing title", AsmrOneID: 1234567}, "", false); err != nil {
		t.Fatal(err)
	}
	fixture := &liveAsmrOneFixture{
		metadata: &dlsite.Metadata{Workno: workno, Title: "Online title", AsmrOneID: 1234567},
		tracks: []asmrone.RemoteAudioTrack{
			{RelPath: "track.wav", StreamURL: "https://media.example/initial.wav"},
		},
	}
	if err := saveLiveAsmrOneWork(ctx, store, fixture, workno); err != nil {
		t.Fatal(err)
	}
	initial, err := store.GetRemoteWorkDetail(ctx, workno, 1, db.ASMRoneSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Tracks) != 1 {
		t.Fatalf("catalog-only work received %d tracks", len(initial.Tracks))
	}

	fixture.tracks[0].StreamURL = "https://media.example/refreshed.wav"
	if err := saveLiveAsmrOneWork(ctx, store, fixture, workno); err != nil {
		t.Fatal(err)
	}
	refreshed, err := store.GetRemoteWorkDetail(ctx, workno, 1, db.ASMRoneSource)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Title != "Existing title" || len(refreshed.Tracks) != 1 ||
		refreshed.Tracks[0].ID != initial.Tracks[0].ID || refreshed.Tracks[0].StreamURL != fixture.tracks[0].StreamURL {
		t.Fatalf("work metadata or stable track ID changed: %+v", refreshed)
	}

	for _, audio := range [][]asmrone.RemoteAudioTrack{
		nil, {{RelPath: "track.wav", StreamURL: "file:///invalid"}},
	} {
		fixture.tracks = audio
		if err := saveLiveAsmrOneWork(ctx, store, fixture, workno); !errors.Is(err, ErrLiveWorkUnavailable) {
			t.Fatalf("invalid response error = %v", err)
		}
		current, err := store.GetRemoteWorkDetail(ctx, workno, 1, db.ASMRoneSource)
		if err != nil || !reflect.DeepEqual(current, refreshed) {
			t.Fatalf("invalid upstream changed work data: %+v, %v", current, err)
		}
	}
}

type liveASMR18Fixture struct {
	work  *asmr18.Work
	urls  []string
	probe bool
}

func (fixture *liveASMR18Fixture) FetchWithOptions(_ context.Context, pageURL string, options asmr18.FetchOptions) (*asmr18.Work, error) {
	fixture.urls = append(fixture.urls, pageURL)
	fixture.probe = options.ProbeDuration
	return fixture.work, nil
}

func TestSaveLiveASMR18WorkSavesSelectedTracksWithoutProbing(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "otoha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const pageURL = "https://asmr18.fans/allages/rj01234567/"
	const workno = "RJ01234567"
	fixture := &liveASMR18Fixture{work: &asmr18.Work{
		Metadata: dlsite.Metadata{Workno: workno, Title: "Online HLS"},
		Tracks: []asmr18.Track{{
			Key: "part1", Title: "Part 1", URL: "https://cdn3.cloudintech.net/file/RJ01234567/main.m3u8",
			Chapters: []asmr18.Chapter{{Title: "Introduction", Start: 0}},
		}},
	}}

	saved, err := saveLiveASMR18Work(t.Context(), store, fixture, pageURL)
	if err != nil || saved != workno || !reflect.DeepEqual(fixture.urls, []string{pageURL}) || fixture.probe {
		t.Fatalf("work/request/probe/error = %q/%v/%v/%v", saved, fixture.urls, fixture.probe, err)
	}
	detail, err := store.GetRemoteWorkDetail(t.Context(), workno, 1, db.ASMR18Source)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ASMR18SourceURL != pageURL || len(detail.Tracks) != 1 ||
		detail.Tracks[0].RelPath != "ASMR18/part1.m3u8" || len(detail.Tracks[0].Chapters) != 1 {
		t.Fatalf("unexpected saved source: %+v", detail)
	}
}

func TestSaveLiveASMR18WorkRefreshesSignedPlaylistForExistingChapters(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const pageURL = asmr18.BaseURL + "/allages/rj01784580/"
	const apiURL = asmr18.BaseURL + "/wp-content/themes/ASMR18/api/play.php?v=RJ01784580"
	const chapters = `<div id="chapter"><a data-value="0">Intro</a><a data-value="351">Second</a></div>`
	const playlist = "RJ01784580.m3u8"
	player := `<script>src='https://cdn3.cloudintech.net/file/RJ01784580/` + playlist + `'</script>`
	var directory string
	client := asmr18.NewWithTransport(metadataRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case pageURL:
			return metadataHTTPResponse(req, http.StatusOK, "<h1>Work</h1>"+player+chapters), nil
		case apiURL:
			return metadataHTTPResponse(req, http.StatusOK, `{"u":"`+directory+`"}`), nil
		default:
			return nil, errors.New("unexpected media request")
		}
	}), 0)
	ctx := t.Context()
	workno, err := saveLiveASMR18Work(ctx, store, client, pageURL)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := store.GetRemoteWorkDetail(ctx, workno, 1, db.ASMR18Source)
	if err != nil || len(initial.Tracks) != 2 || initial.Tracks[1].SourceTrackID == nil {
		t.Fatalf("expected two chapters on the original stream: %+v, %v", initial, err)
	}
	player = `<video data-hls="MDg1NDg3MTBKUg" data-file="OHUzbS4wODU0ODcxMEpS"></video>`
	var wantURL string
	for _, directory = range []string{
		"https://cdn3.cloudintech.net/s/test_-token/1900000000/RJ01784580/",
		"https://hls.asmr18.fans/s/fresh_-token/1900000001/RJ01784580/",
		"",
	} {
		_, err := saveLiveASMR18Work(ctx, store, client, pageURL)
		if directory == "" {
			if !errors.Is(err, ErrLiveWorkUnavailable) {
				t.Fatalf("missing playback directory returned %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		} else {
			wantURL = directory + playlist
		}
		for _, original := range initial.Tracks {
			track, err := store.ResolveTrack(ctx, original.ID)
			if err != nil || track.StreamURL != wantURL || track.Title != original.Title ||
				!reflect.DeepEqual(track.SourceTrackID, original.SourceTrackID) ||
				!reflect.DeepEqual(track.StartSeconds, original.StartSeconds) {
				t.Fatalf("chapter %d after refresh: %+v, %v", original.ID, track, err)
			}
		}
	}
}
