package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceSyncStatusSavesLatestResult(t *testing.T) {
	dataDir := t.TempDir()
	status, err := loadSourceSyncStatus(dataDir)
	if err != nil || status != (sourceSyncStatus{}) {
		t.Fatalf("missing status: got %+v, %v", status, err)
	}

	status.LastAttemptAt = 100
	status.AsmrOne.record(111, 3, 12, nil)
	status.ASMR18.record(112, 0, 0, nil)
	if err := status.save(dataDir); err != nil {
		t.Fatal(err)
	}

	status.LastAttemptAt = 800
	status.AsmrOne.record(810, 1, 4, errors.New("request failed"))
	status.ASMR18.record(811, 2, 5, nil)
	if err := status.save(dataDir); err != nil {
		t.Fatal(err)
	}

	reloaded, err := loadSourceSyncStatus(dataDir)
	if err != nil || reloaded != status {
		t.Fatalf("reloaded status = %+v, %v; want %+v", reloaded, err, status)
	}
}

func TestSourceSyncOutcomePreservesSuccessOnIncompleteAttempt(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{name: "upstream failure", err: errors.New("upstream failure"), want: "error"},
		{name: "cancellation", err: fmt.Errorf("request interrupted: %w", context.Canceled), want: "cancelled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var outcome sourceSyncOutcome
			outcome.record(100, 2, 4, nil)
			if outcome.Outcome != "done" || outcome.LastSuccessAt != 100 {
				t.Fatalf("successful attempt = %+v", outcome)
			}
			outcome.record(200, 1, 3, test.err)
			want := sourceSyncOutcome{LastSuccessAt: 100, Outcome: test.want, Works: 1, Tracks: 3}
			if outcome != want {
				t.Fatalf("incomplete attempt = %+v; want %+v", outcome, want)
			}
		})
	}
}

func TestSourceSyncStatusReportsMalformedFile(t *testing.T) {
	dataDir := t.TempDir()
	path := sourceSyncStatusPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"last_attempt_at":24,`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := loadSourceSyncStatus(dataDir)
	if err == nil || status != (sourceSyncStatus{}) {
		t.Fatalf("malformed status: got %+v, %v", status, err)
	}
}

func TestSourceSyncStatusRemovesTemporaryFileAfterFailedReplace(t *testing.T) {
	dataDir := t.TempDir()
	path := sourceSyncStatusPath(dataDir)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (sourceSyncStatus{LastAttemptAt: 100}).save(dataDir); err == nil {
		t.Fatal("saving over a directory unexpectedly succeeded")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("unexpected files after failed save: %v", entries)
	}
}
