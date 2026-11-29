package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

const asmrOneSourceCondition = `(COALESCE(w.asmrone_id, 0) > 0 OR EXISTS (
	SELECT 1 FROM track tr JOIN storage st ON st.id = tr.storage_id
	WHERE tr.workno = w.workno AND st.kind = 'asmrone'
))`

// ListAsmrOneWorknos returns catalog and legacy track-only ASMR.one bindings.
func (s *Store) ListAsmrOneWorknos(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.workno FROM work w WHERE `+asmrOneSourceCondition)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var worknos []string
	for rows.Next() {
		var workno string
		if err := rows.Scan(&workno); err != nil {
			return nil, err
		}
		worknos = append(worknos, workno)
	}
	return worknos, rows.Err()
}

// SaveNewAsmrOneWork atomically imports a new ASMR.one binding and its tracks.
// A binding added by another caller wins, and other sources keep their metadata.
func (s *Store) SaveNewAsmrOneWork(ctx context.Context, meta *dlsite.Metadata, tracks []RemoteTrackInput, remoteFilesJSON string) (bool, error) {
	return s.saveAsmrOneWork(ctx, meta, tracks, remoteFilesJSON, true)
}

// SaveAsmrOneWork saves the opened ASMR.one work and refreshes its tracks in
// one transaction. Existing work metadata and other sources are preserved.
func (s *Store) SaveAsmrOneWork(ctx context.Context, meta *dlsite.Metadata, tracks []RemoteTrackInput, remoteFilesJSON string) error {
	_, err := s.saveAsmrOneWork(ctx, meta, tracks, remoteFilesJSON, false)
	return err
}

func (s *Store) saveAsmrOneWork(ctx context.Context, meta *dlsite.Metadata, tracks []RemoteTrackInput, remoteFilesJSON string, onlyNew bool) (bool, error) {
	workno := dlsite.NormalizeWorkno(meta.Workno)
	if workno == "" || meta.AsmrOneID <= 0 || len(tracks) == 0 {
		return false, fmt.Errorf("invalid ASMR.one import for %q: work number, source ID and audio tracks are required", meta.Workno)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var bound bool
	err = tx.QueryRowContext(ctx, `SELECT `+asmrOneSourceCondition+` FROM work w WHERE w.workno = ?`, workno).Scan(&bound)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := saveMetadataTx(ctx, tx, meta, "", true); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case bound && onlyNew:
		return false, nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO storage(kind, name, root, config)
		VALUES ('asmrone', 'asmr.one', 'https://asmr.one', '{"remote":true}')
		ON CONFLICT(name) DO NOTHING
	`); err != nil {
		return false, err
	}
	var storageID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM storage WHERE name = 'asmr.one' AND kind = 'asmrone'`).Scan(&storageID); err != nil {
		return false, fmt.Errorf("resolve ASMR.one storage: %w", err)
	}
	if err := saveRemoteTracksTx(ctx, tx, workno, storageID, tracks); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work SET asmrone_id = ?, remote_files_json = ? WHERE workno = ?`, meta.AsmrOneID, remoteFilesJSON, workno); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
