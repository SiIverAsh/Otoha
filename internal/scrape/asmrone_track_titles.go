package scrape

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

type dlsiteTrackListSource interface {
	FetchTrackList(context.Context, string) ([]dlsite.TrackListEntry, error)
}

// NewTrackListClient applies the configured DLsite connection settings without
// initializing alternate metadata sources.
func NewTrackListClient(cfg *config.Config) (*dlsite.Client, error) {
	snap := cfg.Snapshot()
	return dlsite.NewClient(dlsite.ClientOptions{
		BaseURL:     snap.DLsiteBaseURL,
		UserAgent:   snap.ScraperUserAgent,
		ProxyURL:    snap.ScraperProxy,
		MinInterval: time.Duration(snap.ScraperIntervalSec * float64(time.Second)),
	})
}

// EnrichAsmrOneTrackTitles updates numbered ASMR.one files only after their
// order and durations match DLsite's track list.
func EnrichAsmrOneTrackTitles(ctx context.Context, store *db.Store, source dlsiteTrackListSource, workno string, dryRun bool) (int, error) {
	eligible, err := store.HasAsmrOneTrackTitleCandidate(ctx, workno)
	if err != nil || !eligible {
		return 0, err
	}
	entries, err := source.FetchTrackList(ctx, workno)
	if errors.Is(err, dlsite.ErrWorkNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("fetch DLsite track list for %s: %w", workno, err)
	}
	return store.EnrichAsmrOneTrackTitles(ctx, workno, entries, dryRun)
}
