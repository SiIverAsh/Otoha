package scrape

import (
	"context"
	"errors"
	"fmt"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// TrackTitleWork identifies the sources that need labels for one RJ.
type TrackTitleWork struct {
	Workno  string
	AsmrOne bool
	ASMR18  []db.ASMR18TrackTitleCandidate
}

// TrackTitleResult records the outcome of checking one work.
type TrackTitleResult struct {
	NoTimedList      bool
	AsmrOneTitles    int
	ASMR18Titles     int
	MismatchedGroups int
	UnmeasuredGroups int
}

// TrackTitleEnricher keeps one shared request limiter per upstream.
type TrackTitleEnricher struct {
	dlsite dlsiteTrackListSource
	media  interface {
		ProbeMediaDuration(context.Context, string) (float64, error)
	}
}

// NewTrackTitleEnricher opens clients for the official work page and HLS timings.
func NewTrackTitleEnricher(cfg *config.Config) (*TrackTitleEnricher, error) {
	snap := cfg.Snapshot()
	titles, err := NewTrackListClient(&snap)
	if err != nil {
		return nil, err
	}
	media, err := newASMR18Client(snap.ScraperProxy, asmr18.DefaultInterval)
	if err != nil {
		return nil, err
	}
	return &TrackTitleEnricher{dlsite: titles, media: media}, nil
}

// Enrich reads one DLsite track list and fills titles on matching existing tracks.
func (e *TrackTitleEnricher) Enrich(ctx context.Context, store *db.Store, work TrackTitleWork, dryRun bool) (TrackTitleResult, error) {
	var result TrackTitleResult
	entries, err := e.dlsite.FetchTrackList(ctx, work.Workno)
	if err != nil && !errors.Is(err, dlsite.ErrWorkNotFound) {
		return result, fmt.Errorf("fetch DLsite track list: %w", err)
	}
	if len(entries) < 2 {
		result.NoTimedList = true
		return result, nil
	}

	if work.AsmrOne {
		result.AsmrOneTitles, err = store.EnrichAsmrOneTrackTitles(ctx, work.Workno, entries, dryRun)
		if err != nil {
			return result, err
		}
	}
	for _, candidate := range work.ASMR18 {
		if !candidate.MatchesKnownDurations(entries) {
			result.MismatchedGroups++
			continue
		}
		var duration float64
		if candidate.NeedsDuration {
			duration, err = e.media.ProbeMediaDuration(ctx, candidate.StreamURL)
			if err != nil {
				return result, fmt.Errorf("verify ASMR18 final duration: %w", err)
			}
			if duration <= 0 {
				result.UnmeasuredGroups++
				continue
			}
		}
		count, err := store.EnrichASMR18TrackTitles(ctx, candidate, entries, duration, dryRun)
		if err != nil {
			return result, err
		}
		if count == 0 {
			result.MismatchedGroups++
		}
		result.ASMR18Titles += count
	}
	return result, nil
}

// IsTrackTitleAccessError reports whether an upstream has limited the batch.
func IsTrackTitleAccessError(err error) bool {
	return dlsite.IsTrackListAccessError(err) || blockingASMR18Error(err)
}
