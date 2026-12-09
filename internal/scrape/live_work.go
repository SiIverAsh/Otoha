package scrape

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/search"
)

// ErrLiveWorkUnavailable indicates that an online work or its tracks could not
// be loaded from its source.
var ErrLiveWorkUnavailable = errors.New("online work unavailable")

// LoadLiveAsmrOneWork retrieves a single ASMR.one work and its tracks and
// saves them for the local player.
func LoadLiveAsmrOneWork(ctx context.Context, store *db.Store, index *search.Engine, cfg *config.Config, workno string) error {
	snapshot := cfg.Snapshot()
	client, err := newAsmrOneSource(&snapshot)
	if err != nil {
		return fmt.Errorf("%w: configure ASMR.one: %w", ErrLiveWorkUnavailable, err)
	}
	if err := saveLiveAsmrOneWork(ctx, store, client, workno); err != nil {
		return err
	}
	return indexLiveWork(ctx, store, index, workno)
}

type liveAsmrOneSource interface {
	Fetch(context.Context, string) (*dlsite.Metadata, error)
	FetchTracks(context.Context, int) (*asmrone.TracksBundle, error)
}

func saveLiveAsmrOneWork(ctx context.Context, store *db.Store, client liveAsmrOneSource, workno string) error {
	metadata, err := client.Fetch(ctx, workno)
	if err != nil {
		return fmt.Errorf("%w: ASMR.one work details: %w", ErrLiveWorkUnavailable, err)
	}
	if metadata.AsmrOneID <= 0 {
		return fmt.Errorf("%w: ASMR.one work details lack a source ID", ErrLiveWorkUnavailable)
	}
	bundle, err := client.FetchTracks(ctx, metadata.AsmrOneID)
	if err != nil {
		return fmt.Errorf("%w: ASMR.one tracks: %w", ErrLiveWorkUnavailable, err)
	}
	tracks, attachments := asmrOneTrackInputs(bundle)
	if len(tracks) == 0 {
		return fmt.Errorf("%w: ASMR.one returned no audio tracks", ErrLiveWorkUnavailable)
	}
	for _, track := range tracks {
		stream, err := url.Parse(track.StreamURL)
		if err != nil || stream.Host == "" || stream.User != nil ||
			(stream.Scheme != "http" && stream.Scheme != "https") ||
			strings.TrimSpace(track.RelPath) == "" {
			return fmt.Errorf("%w: ASMR.one returned an invalid audio track", ErrLiveWorkUnavailable)
		}
	}
	return store.SaveAsmrOneWork(ctx, metadata, tracks, attachments)
}

// LoadLiveASMR18Work retrieves one ASMR18 work page and saves its tracks for
// the local player without probing or downloading its media.
func LoadLiveASMR18Work(ctx context.Context, store *db.Store, index *search.Engine, cfg *config.Config, pageURL string) error {
	client, err := newASMR18Client(cfg.Snapshot().ScraperProxy, asmr18.DefaultInterval)
	if err != nil {
		return fmt.Errorf("%w: configure ASMR18: %w", ErrLiveWorkUnavailable, err)
	}
	workno, err := saveLiveASMR18Work(ctx, store, client, pageURL)
	if err != nil {
		return err
	}
	return indexLiveWork(ctx, store, index, workno)
}

type liveASMR18Source interface {
	FetchWithOptions(context.Context, string, asmr18.FetchOptions) (*asmr18.Work, error)
}

func saveLiveASMR18Work(ctx context.Context, store *db.Store, client liveASMR18Source, pageURL string) (string, error) {
	work, err := client.FetchWithOptions(ctx, pageURL, asmr18.FetchOptions{})
	if err != nil {
		return "", fmt.Errorf("%w: ASMR18 work details: %w", ErrLiveWorkUnavailable, err)
	}
	if _, err := store.SaveASMR18Work(ctx, &work.Metadata, pageURL, asmr18TrackInputs(work.Tracks)); err != nil {
		return "", err
	}
	return work.Metadata.Workno, nil
}

func asmr18TrackInputs(tracks []asmr18.Track) []db.RemoteTrackInput {
	inputs := make([]db.RemoteTrackInput, 0, len(tracks))
	for i, track := range tracks {
		input := db.RemoteTrackInput{
			Title: track.Title, RelPath: "ASMR18/" + track.Key + ".m3u8",
			StreamURL: track.URL, Ord: i + 1, Duration: track.Duration,
		}
		for _, chapter := range track.Chapters {
			input.Chapters = append(input.Chapters, db.Chapter{Title: chapter.Title, Start: chapter.Start})
		}
		inputs = append(inputs, input)
	}
	return inputs
}

func indexLiveWork(ctx context.Context, store *db.Store, index *search.Engine, workno string) error {
	if index == nil {
		return nil
	}
	// Index the committed work even if the reader navigates away.
	return indexSearchDocuments(context.WithoutCancel(ctx), store, index, []string{workno})
}
