package scrape

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/search"
)

type incrementalAsmrOneSource struct {
	pages      [][]*dlsite.Metadata
	pagination asmrone.PaginationInfo
	pageCalls  []int
	trackCalls []int
	tracks     func(int) (*asmrone.TracksBundle, error)
}

func (s *incrementalAsmrOneSource) FetchWorksPage(_ context.Context, page, pageSize int, order, sortDirection string, subtitleOnly bool) ([]*dlsite.Metadata, asmrone.PaginationInfo, error) {
	s.pageCalls = append(s.pageCalls, page)
	if pageSize != asmrOneIncrementalPageSize || order != "create_date" || sortDirection != "desc" || subtitleOnly {
		return nil, asmrone.PaginationInfo{}, errors.New("unexpected catalog order or filters")
	}
	if page > len(s.pages) {
		return nil, s.pagination, nil
	}
	return s.pages[page-1], s.pagination, nil
}

func (s *incrementalAsmrOneSource) FetchTracks(_ context.Context, id int) (*asmrone.TracksBundle, error) {
	s.trackCalls = append(s.trackCalls, id)
	return s.tracks(id)
}

func incrementalAsmrOneWork(id int) *dlsite.Metadata {
	return &dlsite.Metadata{Workno: fmt.Sprintf("RJ%06d", id), AsmrOneID: id, Title: fmt.Sprintf("Audio work %d", id)}
}

func incrementalAsmrOneTracks(_ int) (*asmrone.TracksBundle, error) {
	return &asmrone.TracksBundle{
		AudioTracks: []asmrone.RemoteAudioTrack{{
			RelPath: "audio.wav", StreamURL: "https://audio.example/audio.wav", SubtitleURL: "https://audio.example/audio.lrc",
		}},
		Attachments: []asmrone.RemoteAttachment{{Type: "image", RelPath: "jacket.jpg"}},
	}, nil
}

func openIncrementalAsmrOneStore(t *testing.T) (*db.Store, *search.Engine) {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	index := search.Open(filepath.Join(dir, "index.bleve"))
	t.Cleanup(func() { index.Close() })
	return store, index
}

func TestSyncNewAsmrOneWorksSkipsBindingsAndFindsLaterWorks(t *testing.T) {
	ctx := context.Background()
	store, index := openIncrementalAsmrOneStore(t)
	existing := incrementalAsmrOneWork(1)
	if err := store.SaveMetadata(ctx, existing, "", true); err != nil {
		t.Fatal(err)
	}
	legacy := &dlsite.Metadata{Workno: "RJ000002", Title: "Saved before source IDs"}
	if err := store.SaveMetadata(ctx, legacy, "", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRemoteTracks(ctx, legacy.Workno, []db.RemoteTrackInput{{RelPath: "legacy.wav", StreamURL: "https://audio.example/legacy.wav"}}, ""); err != nil {
		t.Fatal(err)
	}
	otherSource := &dlsite.Metadata{Workno: "RJ000003", Title: "Keep this title"}
	if _, err := store.SaveASMR18Work(ctx, otherSource, "https://asmr18.fans/allages/rj000003/", []db.RemoteTrackInput{{RelPath: "existing.m3u8", StreamURL: "https://audio.example/existing.m3u8"}}); err != nil {
		t.Fatal(err)
	}
	alternate := incrementalAsmrOneWork(3)
	alternate.AsmrOneID = 99
	source := &incrementalAsmrOneSource{
		pages: [][]*dlsite.Metadata{
			{existing, incrementalAsmrOneWork(2)},
			{incrementalAsmrOneWork(3), incrementalAsmrOneWork(4)},
			{alternate},
		},
		pagination: asmrone.PaginationInfo{PageSize: 2, TotalCount: 5},
		tracks: func(id int) (*asmrone.TracksBundle, error) {
			if id == 3 {
				return &asmrone.TracksBundle{}, nil
			}
			return incrementalAsmrOneTracks(id)
		},
	}
	progress, err := syncNewAsmrOneWorks(ctx, store, index, source, nil)
	if err != nil || progress.CurrentPage != 3 || progress.TotalPages != 3 || progress.Imported != 2 || progress.Tracks != 2 || progress.Failures != 0 {
		t.Fatalf("unexpected incremental result: %+v, %v", progress, err)
	}
	if !slices.Equal(source.pageCalls, []int{1, 2, 3}) || !slices.Equal(source.trackCalls, []int{3, 4, 99}) {
		t.Fatalf("unexpected catalog page or track requests: %v, %v", source.pageCalls, source.trackCalls)
	}
	detail, err := store.GetWorkDetail(ctx, otherSource.Workno, 1)
	if err != nil || detail.Title != otherSource.Title || detail.AsmrOneID != 99 || detail.ASMR18SourceURL == "" || detail.RemoteFilesJSON == "" || len(detail.Tracks) != 2 {
		t.Fatalf("unexpected merged work: %+v, %v", detail, err)
	}
	detail, err = store.GetWorkDetail(ctx, existing.Workno, 1)
	if err != nil || len(detail.Tracks) != 0 {
		t.Fatalf("catalog-only binding was modified: %+v, %v", detail, err)
	}
	missing, err := index.MissingWorknos(ctx, []string{existing.Workno, legacy.Workno, otherSource.Workno, "RJ000004"})
	if err != nil || len(missing) != 0 {
		t.Fatalf("unexpected missing search documents %v, %v", missing, err)
	}
	source.trackCalls = nil
	progress, err = syncNewAsmrOneWorks(ctx, store, index, source, nil)
	if err != nil || progress.Imported != 0 || len(source.trackCalls) != 0 {
		t.Fatalf("second sync requested tracks: %+v, %v, %v", progress, err, source.trackCalls)
	}
}

func TestSyncNewAsmrOneWorksStopsAfterThreePagesWithoutDiscoveries(t *testing.T) {
	t.Run("three known pages", func(t *testing.T) {
		ctx := t.Context()
		store, index := openIncrementalAsmrOneStore(t)
		known := incrementalAsmrOneWork(1)
		if err := store.SaveMetadata(ctx, known, "", true); err != nil {
			t.Fatal(err)
		}
		source := &incrementalAsmrOneSource{
			pages: [][]*dlsite.Metadata{
				{known}, {known}, {known}, {incrementalAsmrOneWork(2)},
			},
			pagination: asmrone.PaginationInfo{PageSize: 1, TotalCount: 4},
			tracks:     incrementalAsmrOneTracks,
		}
		progress, err := syncNewAsmrOneWorks(ctx, store, index, source, nil)
		if err != nil || progress.CurrentPage != 3 || progress.Imported != 0 {
			t.Fatalf("unexpected incremental result: %+v, %v", progress, err)
		}
		if !slices.Equal(source.pageCalls, []int{1, 2, 3}) || len(source.trackCalls) != 0 {
			t.Fatalf("unexpected catalog page or track requests: %v, %v", source.pageCalls, source.trackCalls)
		}
	})

	t.Run("unavailable discovery resets the count once", func(t *testing.T) {
		ctx := t.Context()
		store, index := openIncrementalAsmrOneStore(t)
		known := incrementalAsmrOneWork(1)
		if err := store.SaveMetadata(ctx, known, "", true); err != nil {
			t.Fatal(err)
		}
		unavailable := incrementalAsmrOneWork(2)
		alternate := incrementalAsmrOneWork(2)
		alternate.AsmrOneID = 3
		source := &incrementalAsmrOneSource{
			pages: [][]*dlsite.Metadata{
				{known}, {known}, {unavailable}, {unavailable}, {alternate}, {known},
				{incrementalAsmrOneWork(4)},
			},
			pagination: asmrone.PaginationInfo{PageSize: 1, TotalCount: 7},
			tracks: func(_ int) (*asmrone.TracksBundle, error) {
				return nil, dlsite.ErrWorkNotFound
			},
		}
		progress, err := syncNewAsmrOneWorks(ctx, store, index, source, nil)
		if !errors.Is(err, dlsite.ErrWorkNotFound) || progress.CurrentPage != 6 || progress.Failures != 1 {
			t.Fatalf("unexpected incremental result: %+v, %v", progress, err)
		}
		if !slices.Equal(source.pageCalls, []int{1, 2, 3, 4, 5, 6}) || !slices.Equal(source.trackCalls, []int{2, 3}) {
			t.Fatalf("unexpected catalog page or track requests: %v, %v", source.pageCalls, source.trackCalls)
		}
	})
}

func TestSyncNewAsmrOneWorksRollsBackWhenAudioWriteFails(t *testing.T) {
	ctx := context.Background()
	store, index := openIncrementalAsmrOneStore(t)
	if _, err := store.DB().ExecContext(ctx, `
		CREATE TRIGGER reject_track BEFORE INSERT ON track
		BEGIN SELECT RAISE(ABORT, 'test track write error'); END
	`); err != nil {
		t.Fatal(err)
	}
	source := &incrementalAsmrOneSource{
		pages:      [][]*dlsite.Metadata{{incrementalAsmrOneWork(1)}},
		pagination: asmrone.PaginationInfo{PageSize: 1, TotalCount: 1},
		tracks:     incrementalAsmrOneTracks,
	}
	progress, err := syncNewAsmrOneWorks(ctx, store, index, source, nil)
	if err == nil || progress.Imported != 0 {
		t.Fatalf("track write failure counted as import: %+v, %v", progress, err)
	}
	if _, err := store.GetWorkDetail(ctx, "RJ000001", 1); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("metadata survived the failed transaction: %v", err)
	}
}

func TestSyncNewAsmrOneWorksRetriesUnavailableTracks(t *testing.T) {
	ctx := context.Background()
	store, index := openIncrementalAsmrOneStore(t)
	source := &incrementalAsmrOneSource{
		pages:      [][]*dlsite.Metadata{{incrementalAsmrOneWork(1), incrementalAsmrOneWork(2)}},
		pagination: asmrone.PaginationInfo{PageSize: 2, TotalCount: 4},
		tracks: func(id int) (*asmrone.TracksBundle, error) {
			if id == 1 {
				return &asmrone.TracksBundle{AudioTracks: []asmrone.RemoteAudioTrack{{RelPath: "unavailable.wav"}}}, nil
			}
			return incrementalAsmrOneTracks(id)
		},
	}
	progress, err := syncNewAsmrOneWorks(ctx, store, index, source, nil)
	if err == nil || progress.Imported != 1 || progress.Failures != 1 || !slices.Equal(source.pageCalls, []int{1, 2}) {
		t.Fatalf("expected one retriable failure and empty-page stop: %+v, %v, %v", progress, err, source.pageCalls)
	}
	if _, err := store.GetWorkDetail(ctx, "RJ000001", 1); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("unavailable work was saved: %v", err)
	}
	source.trackCalls = nil
	source.tracks = incrementalAsmrOneTracks
	progress, err = syncNewAsmrOneWorks(ctx, store, index, source, nil)
	if err != nil || progress.Imported != 1 || progress.Failures != 0 || !slices.Equal(source.trackCalls, []int{1}) {
		t.Fatalf("unexpected retry: %+v, %v, %v", progress, err, source.trackCalls)
	}
}
