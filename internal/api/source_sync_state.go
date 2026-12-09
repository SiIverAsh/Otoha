package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type sourceSyncStatus struct {
	LastAttemptAt int64             `json:"last_attempt_at"`
	AsmrOne       sourceSyncOutcome `json:"asmrone"`
	ASMR18        sourceSyncOutcome `json:"asmr18"`
}

type sourceSyncOutcome struct {
	LastSuccessAt int64  `json:"last_success_at"`
	Outcome       string `json:"outcome"`
	Works         int    `json:"works"`
	Tracks        int    `json:"tracks"`
}

func (outcome *sourceSyncOutcome) record(finishedAt int64, works, tracks int, syncErr error) {
	outcome.Works = works
	outcome.Tracks = tracks
	switch {
	case syncErr == nil:
		outcome.Outcome = "done"
		outcome.LastSuccessAt = finishedAt
	case errors.Is(syncErr, context.Canceled):
		outcome.Outcome = "cancelled"
	default:
		outcome.Outcome = "error"
	}
}

func sourceSyncStatusPath(dataDir string) string {
	return filepath.Join(dataDir, "cache", "source-sync-status.json")
}

func loadSourceSyncStatus(dataDir string) (sourceSyncStatus, error) {
	raw, err := os.ReadFile(sourceSyncStatusPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return sourceSyncStatus{}, nil
	}
	if err != nil {
		return sourceSyncStatus{}, fmt.Errorf("read source sync status: %w", err)
	}

	var status sourceSyncStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return sourceSyncStatus{}, fmt.Errorf("decode source sync status: %w", err)
	}
	return status, nil
}

func (status sourceSyncStatus) save(dataDir string) (err error) {
	path := sourceSyncStatusPath(dataDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create source sync status directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".source-sync-status-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary source sync status: %w", err)
	}
	defer func() {
		if err != nil {
			if cleanupErr := os.Remove(temp.Name()); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove temporary source sync status: %w", cleanupErr))
			}
		}
	}()

	writeErr := json.NewEncoder(temp).Encode(status)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return fmt.Errorf("write temporary source sync status: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("replace source sync status: %w", err)
	}
	return nil
}
