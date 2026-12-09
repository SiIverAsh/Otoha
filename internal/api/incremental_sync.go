package api

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/SiIverAsh/otoha/internal/scrape"
)

// TriggerIncrementalSync starts a cancellable sync for both remote sources.
func (tm *TaskManager) TriggerIncrementalSync() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.startIncrementalSyncLocked(time.Now())
}

func (tm *TaskManager) startIncrementalSyncLocked(now time.Time) bool {
	if tm.sourceSyncStopping || tm.state.Running || tm.cancelFn != nil {
		return false
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	tm.cancelFn = cancel
	tm.sourceSyncDone = done
	tm.sourceSync.LastAttemptAt = now.Unix()
	tm.saveSourceSyncStatusLocked()
	tm.state = TaskSnapshot{
		Running:   true,
		Phase:     "syncing_sources",
		Message:   "正在检查 ASMR.one 和 ASMR18 的新作品…",
		StartedAt: now.Unix(),
		UpdatedAt: now.Unix(),
	}
	go func() {
		defer close(done)
		defer cancel()
		tm.runIncrementalSync(ctx)
	}()
	return true
}

// StopIncrementalSync prevents new checks and waits for the current sync to stop.
func (tm *TaskManager) StopIncrementalSync(ctx context.Context) error {
	tm.mu.Lock()
	tm.sourceSyncStopping = true
	done := tm.sourceSyncDone
	if tm.state.Phase == "syncing_sources" {
		tm.cancelFn()
	}
	tm.mu.Unlock()

	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (tm *TaskManager) saveSourceSyncStatusLocked() {
	if err := tm.sourceSync.save(tm.cfg.Snapshot().DataDir); err != nil {
		slog.Warn("could not persist source sync status", "error", err)
	}
}

type sourceSyncProgress struct {
	works   int
	tracks  int
	message string
}

func (tm *TaskManager) runIncrementalSync(ctx context.Context) {
	asmrOne := sourceSyncProgress{message: "ASMR.one 正在读取目录"}
	asmr18 := sourceSyncProgress{message: "ASMR18 正在读取分类"}
	publishProgress := func() {
		tm.publish(func(s *TaskSnapshot) {
			s.WorksScanned = asmrOne.works + asmr18.works
			s.TracksScanned = asmrOne.tracks + asmr18.tracks
			s.Message = asmrOne.message + " · " + asmr18.message
		})
	}
	publishProgress()

	var progressMu sync.Mutex
	update := func(target *sourceSyncProgress, progress sourceSyncProgress) {
		progressMu.Lock()
		defer progressMu.Unlock()
		*target = progress
		publishProgress()
	}

	var jobs sync.WaitGroup
	var asmrOneResult scrape.AsmrOneIncrementalProgress
	var asmr18Result scrape.ASMR18Progress
	var asmrOneErr, asmr18Err error
	asmr18Categories := map[string]string{"allages": "全年龄", "boys": "男性向", "girls": "女性向"}
	jobs.Go(func() {
		asmrOneResult, asmrOneErr = scrape.SyncNewAsmrOneWorks(ctx, tm.store, tm.search, tm.cfg, func(p scrape.AsmrOneIncrementalProgress) {
			update(&asmrOne, sourceSyncProgress{
				works:   p.Imported,
				tracks:  p.Tracks,
				message: fmt.Sprintf("ASMR.one 第 %d 页，新增 %d 部，失败 %d 部", p.CurrentPage, p.Imported, p.Failures),
			})
		})
	})
	jobs.Go(func() {
		asmr18Result, asmr18Err = scrape.SyncNewASMR18Works(ctx, tm.store, tm.search, tm.cfg, func(category string, p scrape.ASMR18Progress) {
			works := p.Inserted + p.Merged
			update(&asmr18, sourceSyncProgress{
				works:   works,
				tracks:  p.Tracks,
				message: fmt.Sprintf("ASMR18 %s第 %d 页，新增 %d 部，失败 %d 部", asmr18Categories[category], p.CurrentPage, works, p.Failures),
			})
		})
	})
	jobs.Wait()

	phase, title := "done", "增量同步完成"
	if ctx.Err() != nil {
		phase, title = "cancelled", "增量同步已取消"
	} else {
		var failedSources []string
		if asmrOneErr != nil {
			failedSources = append(failedSources, "ASMR.one")
			slog.ErrorContext(ctx, "ASMR.one incremental sync failed",
				"page", asmrOneResult.CurrentPage, "failed_works", asmrOneResult.Failures)
		}
		if asmr18Err != nil {
			failedSources = append(failedSources, "ASMR18")
			slog.ErrorContext(ctx, "ASMR18 incremental sync failed",
				"page", asmr18Result.CurrentPage, "failed_works", asmr18Result.Failures)
		}
		if len(failedSources) > 0 {
			phase, title = "error", strings.Join(failedSources, "、")+" 增量同步未完成"
		}
	}
	asmr18Works := asmr18Result.Inserted + asmr18Result.Merged
	finishedAt := time.Now().Unix()
	tm.publish(func(s *TaskSnapshot) {
		tm.sourceSync.AsmrOne.record(finishedAt, asmrOneResult.Imported, asmrOneResult.Tracks, asmrOneErr)
		tm.sourceSync.ASMR18.record(finishedAt, asmr18Works, asmr18Result.Tracks, asmr18Err)
		tm.saveSourceSyncStatusLocked()
		tm.cancelFn = nil
		s.Running = false
		s.Phase = phase
		s.WorksScanned = asmrOneResult.Imported + asmr18Works
		s.TracksScanned = asmrOneResult.Tracks + asmr18Result.Tracks
		s.Message = fmt.Sprintf(
			"%s · ASMR.one 新增 %d 部 / %d 条音轨 · ASMR18 新增 %d 部 / %d 条音轨",
			title, asmrOneResult.Imported, asmrOneResult.Tracks, asmr18Works, asmr18Result.Tracks,
		)
	})
}
