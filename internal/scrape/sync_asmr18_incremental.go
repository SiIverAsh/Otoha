package scrape

import (
	"context"
	"errors"
	"fmt"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/search"
)

// SyncNewASMR18Works imports tracks for newly discovered ASMR18 works.
// It stops each category after three consecutive pages with no new work.
// Progress counts are cumulative across categories.
func SyncNewASMR18Works(ctx context.Context, store *db.Store, index *search.Engine, cfg *config.Config, progress func(category string, p ASMR18Progress)) (ASMR18Progress, error) {
	client, err := newASMR18Client(cfg.Snapshot().ScraperProxy, asmr18.DefaultInterval)
	if err != nil {
		return ASMR18Progress{}, err
	}
	return syncNewASMR18Works(ctx, store, index, client, progress)
}

func syncNewASMR18Works(ctx context.Context, store *db.Store, index *search.Engine, client asmr18Source, progress func(string, ASMR18Progress)) (ASMR18Progress, error) {
	var total ASMR18Progress
	var failures []error
	for _, category := range []string{"allages", "boys", "girls"} {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		p, err := syncASMR18(ctx, store, index, client, ASMR18Options{Category: category, onlyNew: true}, func(p ASMR18Progress) {
			if progress != nil {
				progress(category, addASMR18Progress(total, p))
			}
		})
		total = addASMR18Progress(total, p)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		failures = append(failures, fmt.Errorf("ASMR18 %s: %w", category, err))
		if blockingASMR18Error(err) {
			break
		}
	}
	return total, errors.Join(failures...)
}

func addASMR18Progress(previous, current ASMR18Progress) ASMR18Progress {
	current.Processed += previous.Processed
	current.Inserted += previous.Inserted
	current.Merged += previous.Merged
	current.Skipped += previous.Skipped
	current.Tracks += previous.Tracks
	current.Failures += previous.Failures
	return current
}
