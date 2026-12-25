package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// Backup contains one account's retained history and per-track positions.
// Identity is assigned by the authenticated request, never by the file.
type Backup struct {
	Sessions  []SavedSession  `json:"sessions"`
	Positions []SavedPosition `json:"positions"`
	Progress  []SavedProgress `json:"progress"`
}

// SavedSession is a portable representation of one listening session.
type SavedSession struct {
	Workno   string         `json:"workno"`
	TrackID  int64          `json:"track_id"`
	Started  int64          `json:"started"`
	Last     int64          `json:"last"`
	Position float64        `json:"position"`
	Listened float64        `json:"listened"`
	Queue    *QueueSnapshot `json:"queue,omitempty"`
	Title    string         `json:"track_title,omitempty"`
	Duration float64        `json:"duration,omitempty"`
}

// SavedPosition binds a position to both a track and its work.
type SavedPosition struct {
	Workno   string  `json:"workno"`
	TrackID  int64   `json:"track_id"`
	Position float64 `json:"position"`
	Updated  int64   `json:"updated"`
}

// SavedProgress contains the user's listening status, independent of reviews.
type SavedProgress struct {
	Workno string `json:"workno"`
	Value  string `json:"value"`
}

// Summary contains only display metadata. Storage paths and media links
// are intentionally excluded from the personal data report.
type Summary struct {
	Title    string   `json:"title"`
	Circle   string   `json:"circle_name"`
	Release  string   `json:"release_date"`
	Actors   []string `json:"vas"`
	Tags     []string `json:"tags"`
	OneID    int      `json:"asmrone_id"`
	Category string   `json:"live_category,omitempty"`
}

func rollbackBackup(ctx context.Context, tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.ErrorContext(ctx, "roll back listening backup", "error", err)
	}
}

// Export reads all four sets in the same SQLite snapshot.
func (s *Service) Export(ctx context.Context, userID int64) (Backup, map[string]Summary, error) {
	tx, err := s.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Backup{}, nil, err
	}
	defer rollbackBackup(ctx, tx)
	sessions, err := readSessions(ctx, tx, userID)
	if err != nil {
		return Backup{}, nil, err
	}
	positions, err := readPositions(ctx, tx, userID)
	if err != nil {
		return Backup{}, nil, err
	}
	progress, err := readProgress(ctx, tx, userID)
	if err != nil {
		return Backup{}, nil, err
	}
	works, err := readSummaries(ctx, tx, userID)
	if err != nil {
		return Backup{}, nil, err
	}
	return Backup{Sessions: sessions, Positions: positions, Progress: progress}, works, tx.Commit()
}

func readSessions(ctx context.Context, tx *sql.Tx, userID int64) ([]SavedSession, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT lh.workno, COALESCE(tr.id, 0), lh.started_at, lh.last_at,
			COALESCE(lh.position, 0), COALESCE(lh.listened, 0), COALESCE(lh.queue_ctx, ''),
			COALESCE(NULLIF(tr.display_title, ''), tr.rel_path, ''), COALESCE(tr.duration, 0)
		FROM listen_history lh
		INNER JOIN work w ON w.workno = lh.workno
		LEFT JOIN track tr ON tr.id = lh.track_id AND tr.workno = lh.workno
		WHERE lh.user_id = ? ORDER BY lh.last_at DESC, lh.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	sessions := []SavedSession{}
	for rows.Next() {
		var item SavedSession
		var queue string
		if err := rows.Scan(&item.Workno, &item.TrackID, &item.Started, &item.Last,
			&item.Position, &item.Listened, &queue, &item.Title, &item.Duration); err != nil {
			return nil, err
		}
		if queue != "" && item.TrackID > 0 {
			if err := json.Unmarshal([]byte(queue), &item.Queue); err != nil {
				return nil, fmt.Errorf("read queue for %s: %w", item.Workno, err)
			}
		}
		// Legacy playlist heartbeats could retain the previous track's
		// queue. Keep the actual position even when that queue is stale.
		if q := item.Queue; q != nil &&
			(q.CurrentIndex < 0 || q.CurrentIndex >= len(q.TrackIDs) || q.TrackIDs[q.CurrentIndex] != item.TrackID) {
			q.CurrentIndex = slices.Index(q.TrackIDs, item.TrackID)
			if q.CurrentIndex < 0 {
				item.Queue = nil
			}
		}
		if item.Title != "" {
			item.Title = path.Base(strings.ReplaceAll(item.Title, "\\", "/"))
		}
		sessions = append(sessions, item)
	}
	return sessions, rows.Err()
}

func readPositions(ctx context.Context, tx *sql.Tx, userID int64) ([]SavedPosition, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT tr.workno, pp.track_id, pp.position, COALESCE(pp.updated_at, 0)
		FROM play_position pp INNER JOIN track tr ON tr.id = pp.track_id
		WHERE pp.user_id = ? ORDER BY pp.track_id`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	positions := []SavedPosition{}
	for rows.Next() {
		var item SavedPosition
		if err := rows.Scan(&item.Workno, &item.TrackID, &item.Position, &item.Updated); err != nil {
			return nil, err
		}
		positions = append(positions, item)
	}
	return positions, rows.Err()
}

func readProgress(ctx context.Context, tx *sql.Tx, userID int64) ([]SavedProgress, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT workno, progress FROM user_state
		WHERE user_id = ? AND progress <> '' ORDER BY workno`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	progress := []SavedProgress{}
	for rows.Next() {
		var item SavedProgress
		if err := rows.Scan(&item.Workno, &item.Value); err != nil {
			return nil, err
		}
		progress = append(progress, item)
	}
	return progress, rows.Err()
}

func readSummaries(ctx context.Context, tx *sql.Tx, userID int64) (map[string]Summary, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT w.workno, w.title, COALESCE(w.circle_name, ''), COALESCE(w.release_date, ''),
			COALESCE(w.asmrone_id, 0), COALESCE(a.page_url, ''),
			(SELECT json_group_array(p.name ORDER BY p.id) FROM work_person wp
				INNER JOIN person p ON p.id = wp.person_id WHERE wp.workno = w.workno AND wp.role = 'va'),
			(SELECT json_group_array(t.name ORDER BY t.id) FROM work_tag wt
				INNER JOIN tag t ON t.id = wt.tag_id WHERE wt.workno = w.workno)
		FROM work w LEFT JOIN asmr18_work a ON a.workno = w.workno
		WHERE w.workno IN (
			SELECT workno FROM listen_history WHERE user_id = ?
			UNION SELECT workno FROM user_state WHERE user_id = ? AND progress <> ''
			UNION SELECT tr.workno FROM play_position pp INNER JOIN track tr ON tr.id = pp.track_id
				WHERE pp.user_id = ?
		)`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	works := make(map[string]Summary)
	for rows.Next() {
		var item Summary
		var workno, address string
		var actors, tags []byte
		if err := rows.Scan(&workno, &item.Title, &item.Circle, &item.Release, &item.OneID, &address, &actors, &tags); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(actors, &item.Actors); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(tags, &item.Tags); err != nil {
			return nil, err
		}
		if address != "" {
			item.Category = path.Base(path.Dir(strings.TrimRight(address, "/")))
		}
		works[workno] = item
	}
	return works, rows.Err()
}

// ErrInvalidBackup indicates missing, invalid or mismatched library records.
var ErrInvalidBackup = errors.New("invalid personal backup")

func (b Backup) validate() error {
	if b.Sessions == nil || b.Positions == nil || b.Progress == nil {
		return ErrInvalidBackup
	}
	for _, item := range b.Sessions {
		if !dlsite.IsValidWorkno(item.Workno) || item.TrackID < 0 || item.Started < 0 ||
			item.Last < item.Started || item.Listened < 0 || item.Position < 0 {
			return ErrInvalidBackup
		}
		if q := item.Queue; q != nil {
			if q.CurrentIndex < 0 || q.CurrentIndex >= len(q.TrackIDs) || q.TrackIDs[q.CurrentIndex] != item.TrackID ||
				(q.PlaybackRate != 0 && (q.PlaybackRate < 0.5 || q.PlaybackRate > 3)) {
				return ErrInvalidBackup
			}
			for _, id := range q.TrackIDs {
				if id <= 0 {
					return ErrInvalidBackup
				}
			}
		}
	}
	for _, item := range b.Positions {
		if !dlsite.IsValidWorkno(item.Workno) || item.TrackID <= 0 || item.Position < 0 || item.Updated < 0 {
			return ErrInvalidBackup
		}
	}
	for _, item := range b.Progress {
		if !dlsite.IsValidWorkno(item.Workno) || !db.ValidProgress[item.Value] {
			return ErrInvalidBackup
		}
	}
	return nil
}

// Restore replaces history for the signed-in account only. References must
// resolve in this library. Ratings, reviews and other accounts are preserved.
func (s *Service) Restore(ctx context.Context, userID int64, backup Backup) error {
	if err := backup.validate(); err != nil {
		return err
	}
	tx, err := s.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollbackBackup(ctx, tx)
	if _, err := tx.ExecContext(ctx, "DELETE FROM listen_history WHERE user_id = ?", userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM play_position WHERE user_id = ?", userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE user_state SET progress = '' WHERE user_id = ?", userID); err != nil {
		return err
	}
	if err := insertPersonal(ctx, tx, userID, backup); err != nil {
		return err
	}
	return tx.Commit()
}

func insertPersonal(ctx context.Context, tx *sql.Tx, userID int64, backup Backup) error {
	// Insert in chronological order so tied timestamps retain their order.
	for i := len(backup.Sessions) - 1; i >= 0; i-- {
		item := backup.Sessions[i]
		var queue string
		if item.Queue != nil {
			raw, err := json.Marshal(item.Queue)
			if err != nil {
				return err
			}
			queue = string(raw)
		}
		if err := requireInsert(tx.ExecContext(ctx, `
			INSERT INTO listen_history (user_id, workno, track_id, started_at, last_at, position, listened, queue_ctx)
			SELECT ?, w.workno, NULLIF(?,0), ?, ?, ?, ?, ? FROM work w
			WHERE w.workno = ? AND (? = 0 OR EXISTS (
				SELECT 1 FROM track WHERE workno = w.workno AND id = ?
			))`, userID, item.TrackID, item.Started, item.Last, item.Position, item.Listened,
			queue, item.Workno, item.TrackID, item.TrackID)); err != nil {
			return err
		}
	}
	for _, item := range backup.Positions {
		if err := requireInsert(tx.ExecContext(ctx, `
			INSERT INTO play_position (user_id, track_id, position, updated_at)
			SELECT ?, id, ?, ? FROM track WHERE id = ? AND workno = ?`,
			userID, item.Position, item.Updated, item.TrackID, item.Workno)); err != nil {
			return err
		}
	}
	for _, item := range backup.Progress {
		if err := requireInsert(tx.ExecContext(ctx, `
			INSERT INTO user_state (user_id, workno, progress)
			SELECT ?, workno, ? FROM work WHERE workno = ?
			ON CONFLICT(user_id, workno) DO UPDATE SET progress = excluded.progress`,
			userID, item.Value, item.Workno)); err != nil {
			return err
		}
	}
	return nil
}

func requireInsert(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalidBackup
	}
	return nil
}
