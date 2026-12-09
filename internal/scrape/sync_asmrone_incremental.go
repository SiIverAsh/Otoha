package scrape

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/search"
)

const (
	asmrOneIncrementalPageSize = 100
	incrementalNoNewPageLimit  = 3
)

// AsmrOneIncrementalProgress reports catalog pages and imported audio tracks.
type AsmrOneIncrementalProgress struct {
	CurrentPage int
	TotalPages  int
	Imported    int
	Tracks      int
	Failures    int
}

// SyncNewAsmrOneWorks imports new ASMR.one sources from the latest catalog
// pages and stops after three consecutive pages without a discovery.
func SyncNewAsmrOneWorks(ctx context.Context, store *db.Store, index *search.Engine, cfg *config.Config, progress func(AsmrOneIncrementalProgress)) (AsmrOneIncrementalProgress, error) {
	snapshot := cfg.Snapshot()
	source, err := newAsmrOneSource(&snapshot)
	if err != nil {
		return AsmrOneIncrementalProgress{}, err
	}
	return syncNewAsmrOneWorks(ctx, store, index, source, progress)
}

func syncNewAsmrOneWorks(ctx context.Context, store *db.Store, index *search.Engine, source asmrOneSource, notify func(AsmrOneIncrementalProgress)) (AsmrOneIncrementalProgress, error) {
	var progress AsmrOneIncrementalProgress
	worknos, err := store.ListAsmrOneWorknos(ctx)
	if err != nil {
		return progress, fmt.Errorf("list existing ASMR.one works: %w", err)
	}
	bound := make(map[string]bool, len(worknos))
	for _, workno := range worknos {
		bound[workno] = true
	}
	attemptedIDs := make(map[int]bool)
	discoveredWorknos := make(map[string]struct{})
	trackFailures := make(map[string]error)
	pagesWithoutNew := 0
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return progress, err
		}
		works, pagination, err := source.FetchWorksPage(ctx, page, asmrOneIncrementalPageSize, "create_date", "desc", false)
		if err != nil {
			return progress, fmt.Errorf("fetch ASMR.one catalog page %d: %w", page, err)
		}
		progress.CurrentPage = page
		if pagination.TotalCount > 0 {
			pageSize := pagination.PageSize
			if pageSize <= 0 {
				pageSize = asmrOneIncrementalPageSize
			}
			progress.TotalPages = (pagination.TotalCount-1)/pageSize + 1
		}
		var existing []string
		foundNewWork := false
		for _, work := range works {
			if err := ctx.Err(); err != nil {
				return progress, err
			}
			if bound[work.Workno] {
				existing = append(existing, work.Workno)
				continue
			}
			if _, discovered := discoveredWorknos[work.Workno]; !discovered {
				discoveredWorknos[work.Workno] = struct{}{}
				foundNewWork = true
			}
			if work.AsmrOneID <= 0 {
				trackFailures[work.Workno] = errors.New("catalog entry has no source ID")
				progress.Failures = len(trackFailures)
				continue
			}
			if attemptedIDs[work.AsmrOneID] {
				continue
			}
			attemptedIDs[work.AsmrOneID] = true
			bundle, err := source.FetchTracks(ctx, work.AsmrOneID)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return progress, ctxErr
			}
			if err != nil {
				trackFailures[work.Workno] = err
				progress.Failures = len(trackFailures)
				continue
			}
			tracks, attachments := asmrOneTrackInputs(bundle)
			tracks = slices.DeleteFunc(tracks, func(track db.RemoteTrackInput) bool { return track.StreamURL == "" })
			if len(tracks) == 0 {
				trackFailures[work.Workno] = errors.New("no playable audio tracks available")
				progress.Failures = len(trackFailures)
				continue
			}
			imported, err := store.SaveNewAsmrOneWork(ctx, work, tracks, attachments)
			if err != nil {
				return progress, fmt.Errorf("import ASMR.one work %s: %w", work.Workno, err)
			}
			bound[work.Workno] = true
			delete(trackFailures, work.Workno)
			progress.Failures = len(trackFailures)
			if !imported {
				existing = append(existing, work.Workno)
				continue
			}
			progress.Imported++
			progress.Tracks += len(tracks)
			if index != nil {
				// Once committed, finish the local index write even if canceled.
				if err := indexSearchDocuments(context.WithoutCancel(ctx), store, index, []string{work.Workno}); err != nil {
					return progress, fmt.Errorf("index new ASMR.one work %s: %w", work.Workno, err)
				}
			}
		}
		if err := repairMissingSearchDocuments(ctx, store, index, existing); err != nil {
			return progress, fmt.Errorf("index ASMR.one catalog page %d: %w", page, err)
		}
		if notify != nil {
			notify(progress)
		}
		if foundNewWork {
			pagesWithoutNew = 0
		} else {
			pagesWithoutNew++
		}
		atEnd := len(works) == 0 || (progress.TotalPages > 0 && page >= progress.TotalPages)
		if atEnd || pagesWithoutNew >= incrementalNoNewPageLimit {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return progress, err
	}
	for workno, err := range trackFailures {
		return progress, fmt.Errorf("fetch audio tracks for %d ASMR.one works (including %s: %w)", progress.Failures, workno, err)
	}
	return progress, nil
}
