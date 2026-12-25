package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
)

// QueueSnapshot stores the exact ordered track IDs and active index so resuming a work
// with parallel directories (e.g. `SE有り` vs `SE無し`) never mixes versions (§9.5).
type QueueSnapshot struct {
	Playlist     bool    `json:"playlist,omitempty"`
	PlaybackRate float64 `json:"playback_rate,omitempty"`
	TrackIDs     []int64 `json:"track_ids"`
	CurrentIndex int     `json:"current_index"`
	FolderScope  string  `json:"folder_scope,omitempty"`
}

// HeartbeatRequest represents a 30s periodic or event-triggered playback heartbeat (§9.5).
type HeartbeatRequest struct {
	UserID        int64          `json:"user_id"`
	Workno        string         `json:"workno"`
	TrackID       int64          `json:"track_id"`
	Position      float64        `json:"position"`
	ListenedDelta float64        `json:"listened_delta"`
	TrackDuration float64        `json:"track_duration,omitempty"`
	Queue         *QueueSnapshot `json:"queue,omitempty"`
	Incognito     bool           `json:"incognito,omitempty"`
	NowUnix       int64          `json:"-"`
}

// HeartbeatResult returns updated session & auto-advanced progress status.
type HeartbeatResult struct {
	Recorded     bool   `json:"recorded"`
	SessionID    int64  `json:"session_id,omitempty"`
	Progress     string `json:"progress,omitempty"`
	AutoAdvanced bool   `json:"auto_advanced,omitempty"`
}

// Service manages session-aggregated listen history, privacy controls, and retention (§9.5 & §9.6).
type Service struct {
	store *db.Store
	cfg   *config.Config
}

func NewService(store *db.Store, cfg *config.Config) *Service {
	return &Service{store: store, cfg: cfg}
}

// RecordHeartbeat records a playback heartbeat if history is enabled and not in incognito mode.
func (s *Service) RecordHeartbeat(ctx context.Context, req HeartbeatRequest) (*HeartbeatResult, error) {
	snap := s.cfg.Snapshot()

	// Always allow browser to fill missing track header duration (§4.3), independent of user history.
	if req.TrackID > 0 && req.TrackDuration > 0 {
		_ = s.store.UpdateTrackDuration(ctx, req.TrackID, req.TrackDuration)
	}

	// §9.6: Global privacy toggle & temporary incognito mode write ZERO rows!
	if !snap.HistoryEnabled || req.Incognito {
		return &HeartbeatResult{Recorded: false}, nil
	}

	userID := req.UserID
	if userID <= 0 {
		userID = 1
	}
	workno := strings.ToUpper(strings.TrimSpace(req.Workno))
	if workno == "" {
		return nil, errors.New("workno is required")
	}
	now := req.NowUnix
	if now <= 0 {
		now = time.Now().Unix()
	}
	if req.Position < 0 {
		req.Position = 0
	}
	if req.ListenedDelta < 0 {
		req.ListenedDelta = 0
	}
	// Clamp implausible single-heartbeat listened delta (e.g. clock jump) to 5 minutes
	if req.ListenedDelta > 300 {
		req.ListenedDelta = 300
	}

	var queueJSON string
	if req.Queue != nil && len(req.Queue.TrackIDs) > 0 {
		if raw, err := json.Marshal(req.Queue); err == nil {
			queueJSON = string(raw)
		}
	}

	mergeWindow := int64(snap.SessionMergeSec)
	if mergeWindow <= 0 {
		mergeWindow = 1800 // 30 minutes (§9.5)
	}

	conn := s.store.DB()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Update per-track play_position (§9.5)
	if req.TrackID > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO play_position (user_id, track_id, position, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(user_id, track_id) DO UPDATE SET
				position = excluded.position,
				updated_at = excluded.updated_at
		`, userID, req.TrackID, req.Position, now); err != nil {
			return nil, err
		}
	}

	// 2. Session aggregation: merge if latest session for (user_id, workno) has last_at within 30 minutes (§9.5)
	var sessionID int64
	var prevLastAt int64
	err = tx.QueryRowContext(ctx, `
		SELECT id, last_at FROM listen_history
		WHERE user_id = ? AND workno = ?
		ORDER BY last_at DESC, id DESC LIMIT 1
	`, userID, workno).Scan(&sessionID, &prevLastAt)

	if err == nil && now-prevLastAt >= 0 && now-prevLastAt < mergeWindow {
		var trackArg any
		if req.TrackID > 0 {
			trackArg = req.TrackID
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE listen_history SET
				track_id  = COALESCE(?, track_id),
				last_at   = ?,
				position  = ?,
				listened  = COALESCE(listened, 0) + ?,
				queue_ctx = CASE WHEN ? != '' THEN ? ELSE queue_ctx END
			WHERE id = ?
		`, trackArg, now, req.Position, req.ListenedDelta, queueJSON, queueJSON, sessionID); err != nil {
			return nil, err
		}
	} else if err == nil || errors.Is(err, sql.ErrNoRows) {
		var trackArg any
		if req.TrackID > 0 {
			trackArg = req.TrackID
		}
		res, insErr := tx.ExecContext(ctx, `
			INSERT INTO listen_history (user_id, workno, track_id, started_at, last_at, position, listened, queue_ctx)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, userID, workno, trackArg, now, now, req.Position, req.ListenedDelta, queueJSON)
		if insErr != nil {
			return nil, insErr
		}
		sessionID, _ = res.LastInsertId()
	} else {
		return nil, err
	}

	// 3. Drive user_state.progress from cumulative `listened` (NOT seek `position`, §9.5)
	progress, autoAdvanced, err := advanceProgressTx(ctx, tx, userID, workno, req.ListenedDelta, req.Queue, now)
	if err != nil {
		return nil, err
	}

	// 4. Retention policy pruning (§9.6: max days & max entries)
	if snap.HistoryMaxDays > 0 {
		cutoff := now - int64(snap.HistoryMaxDays)*86400
		_, _ = tx.ExecContext(ctx, `DELETE FROM listen_history WHERE user_id = ? AND last_at < ?`, userID, cutoff)
	}
	if snap.HistoryMaxEntries > 0 {
		_, _ = tx.ExecContext(ctx, `
			DELETE FROM listen_history
			WHERE user_id = ? AND id NOT IN (
				SELECT id FROM listen_history WHERE user_id = ? ORDER BY last_at DESC, id DESC LIMIT ?
			)
		`, userID, userID, snap.HistoryMaxEntries)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &HeartbeatResult{
		Recorded:     true,
		SessionID:    sessionID,
		Progress:     progress,
		AutoAdvanced: autoAdvanced,
	}, nil
}

func advanceProgressTx(ctx context.Context, tx *sql.Tx, userID int64, workno string, delta float64, queue *QueueSnapshot, now int64) (string, bool, error) {
	var curProgress sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT progress FROM user_state WHERE user_id = ? AND workno = ?`, userID, workno).Scan(&curProgress)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}

	prog := curProgress.String
	// Start listening automatically if unmarked or marked
	if delta > 0 && (prog == "" || prog == "marked") {
		prog = "listening"
		if exists {
			if _, err := tx.ExecContext(ctx, `UPDATE user_state SET progress = 'listening', updated_at = ? WHERE user_id = ? AND workno = ?`, now, userID, workno); err != nil {
				return "", false, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `INSERT INTO user_state (user_id, workno, progress, updated_at) VALUES (?, ?, 'listening', ?)`, userID, workno, now); err != nil {
				return "", false, err
			}
		}
	}

	if prog != "listening" {
		return prog, false, nil
	}

	var totalListened float64
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(listened), 0) FROM listen_history WHERE user_id = ? AND workno = ?`, userID, workno).Scan(&totalListened)
	if totalListened <= 0 {
		return prog, false, nil
	}

	// Calculate reference duration from active queue if available (handles SE有り/SE無し parallel versions!)
	var targetDuration sql.NullFloat64
	if queue != nil && len(queue.TrackIDs) > 0 {
		ph := make([]string, len(queue.TrackIDs))
		args := make([]any, len(queue.TrackIDs))
		for i, id := range queue.TrackIDs {
			ph[i] = "?"
			args[i] = id
		}
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
			SELECT CASE
				WHEN COUNT(CASE WHEN tr.source_track_id IS NOT NULL AND tr.duration IS NULL
					AND COALESCE(source.duration, 0) <= tr.start_seconds THEN 1 END) > 0 THEN NULL
				ELSE COALESCE(SUM(COALESCE(tr.duration, source.duration - tr.start_seconds)), 0)
			END
			FROM track tr LEFT JOIN track source ON source.id = tr.source_track_id
			WHERE tr.id IN (%s) AND tr.workno = ?
		`, strings.Join(ph, ",")), append(args, workno)...).Scan(&targetDuration); err != nil {
			return prog, false, err
		}
		if !targetDuration.Valid {
			return prog, false, nil
		}
	}
	if targetDuration.Float64 <= 0 {
		if err := tx.QueryRowContext(ctx, `
			SELECT CASE
				WHEN COUNT(CASE WHEN tr.source_track_id IS NOT NULL AND tr.duration IS NULL THEN 1 END) > 0 THEN NULL
				ELSE COALESCE(SUM(tr.duration), 0)
			END
			FROM track tr
			LEFT JOIN track source ON source.id = tr.source_track_id
			WHERE tr.workno = ? AND COALESCE(source.duration, 0) <= 0
		`, workno).Scan(&targetDuration); err != nil {
			return prog, false, err
		}
	}

	if targetDuration.Valid && targetDuration.Float64 > 0 && totalListened >= targetDuration.Float64*0.85 {
		if _, err := tx.ExecContext(ctx, `UPDATE user_state SET progress = 'listened', updated_at = ? WHERE user_id = ? AND workno = ?`, now, userID, workno); err != nil {
			return prog, false, err
		}
		return "listened", true, nil
	}
	return prog, false, nil
}

func ageSQLFilter(ageMode string) string {
	switch ageMode {
	case "general", "":
		return "w.age_category = 1"
	case "sfw_unrated":
		return "COALESCE(w.age_category, 0) IN (0, 1)"
	case "r15":
		return "COALESCE(w.age_category, 0) IN (1, 2)"
	case "r18":
		return "w.age_category = 3"
	case "all":
		return "1=1"
	default:
		return "w.age_category = 1"
	}
}

// ListHistory returns paginated session history ordered by last_at DESC while strictly enforcing
// age_category filtering so hidden R18 works never leak titles (§9.5 & §9.6).
func (s *Service) ListHistory(ctx context.Context, userID int64, ageMode string, page, pageSize int) ([]db.HistoryEntry, int, error) {
	return s.SortedHistory(ctx, userID, ageMode, page, pageSize, "")
}

// SortedHistory pages sessions by release date, keeping undated works last.
func (s *Service) SortedHistory(ctx context.Context, userID int64, ageMode string, page, pageSize int, order string) ([]db.HistoryEntry, int, error) {
	return s.HistoryPage(ctx, userID, ageMode, PageOptions{Page: page, PageSize: pageSize, ReleaseOrder: order})
}

// Grouping determines whether to display every session or each work once.
type Grouping uint8

const (
	// BySession preserves all sessions in the account's listening history.
	BySession Grouping = iota
	// ByWork displays each work's most recent session, including its queue.
	ByWork
)

// PageOptions applies ordering and pagination after grouping visible entries.
type PageOptions struct {
	Page, PageSize int
	ReleaseOrder   string
	LocalFilter    string
	Grouping       Grouping
}

// Use literal substrings so SQL wildcards in titles match themselves.
// EXISTS keeps multiple matching tags or voices from duplicating sessions.
const localHistoryFilter = `(
	?2 = '' OR instr(lower(w.workno), lower(?2)) OR instr(lower(w.title), lower(?2))
	OR instr(lower(w.circle_name), lower(?2)) OR instr(lower(w.series_name), lower(?2))
	OR EXISTS (
		SELECT 1 FROM work_person wp INNER JOIN person p ON p.id = wp.person_id
		WHERE wp.workno = w.workno AND wp.role = 'va' AND instr(lower(p.name), lower(?2))
	)
	OR EXISTS (
		SELECT 1 FROM work_tag wt INNER JOIN tag t ON t.id = wt.tag_id
		WHERE wt.workno = w.workno AND instr(lower(t.name), lower(?2))
	)
)`

// HistoryPage returns the selected entries and the total before pagination.
func (s *Service) HistoryPage(ctx context.Context, userID int64, ageMode string, opts PageOptions) ([]db.HistoryEntry, int, error) {
	if userID <= 0 {
		userID = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 30
	}
	count := "COUNT(*)"
	if opts.Grouping == ByWork {
		count = "COUNT(DISTINCT lh.workno)"
	}
	var total int
	countSQL := fmt.Sprintf(`
		SELECT %s
		FROM listen_history lh
		JOIN work w ON w.workno = lh.workno
		WHERE lh.user_id = ?1 AND %s AND %s
	`, count, ageSQLFilter(ageMode), localHistoryFilter)
	if err := s.store.DB().QueryRowContext(ctx, countSQL, userID, opts.LocalFilter).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count listening history: %w", err)
	}
	if total == 0 {
		return []db.HistoryEntry{}, 0, nil
	}
	opts.Page = min(max(opts.Page, 1), 1+(total-1)/opts.PageSize)
	entries, err := s.historyRows(ctx, userID, ageMode, opts)
	return entries, total, err
}

// ListRecent returns each work's latest session for the home page.
func (s *Service) ListRecent(ctx context.Context, userID int64, ageMode string, limit int) ([]db.HistoryEntry, error) {
	if userID <= 0 {
		userID = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 12
	}
	return s.historyRows(ctx, userID, ageMode, PageOptions{Page: 1, PageSize: limit, Grouping: ByWork})
}

func (s *Service) historyRows(ctx context.Context, userID int64, ageMode string, opts PageOptions) ([]db.HistoryEntry, error) {
	condition := ageSQLFilter(ageMode)
	if opts.Grouping == ByWork {
		// The work index finds the latest session before LIMIT. Imported
		// sessions may have larger IDs than more recent sessions.
		condition += ` AND lh.id = (
			SELECT newest.id FROM listen_history newest
			WHERE newest.user_id = lh.user_id AND newest.workno = lh.workno
			ORDER BY newest.last_at DESC, newest.id DESC LIMIT 1
		)`
	}
	orderBy := "lh.last_at DESC, lh.id DESC"
	switch opts.ReleaseOrder {
	case "asc":
		orderBy = "NULLIF(w.release_date, '') ASC NULLS LAST, " + orderBy
	case "desc":
		orderBy = "NULLIF(w.release_date, '') DESC NULLS LAST, " + orderBy
	}
	q := fmt.Sprintf(`
		SELECT
			lh.id, lh.user_id, lh.workno, w.title, COALESCE(w.circle_name, ''), COALESCE(w.age_category, 0),
			COALESCE(lh.track_id, 0), COALESCE(NULLIF(tr.display_title, ''), tr.rel_path, ''), COALESCE(tr.duration, 0),
			lh.started_at, lh.last_at, COALESCE(lh.position, 0), COALESCE(lh.listened, 0), COALESCE(lh.queue_ctx, '')
		FROM listen_history lh
		JOIN work w ON w.workno = lh.workno
		LEFT JOIN track tr ON tr.id = lh.track_id
		WHERE lh.user_id = ?1 AND %s AND %s
		ORDER BY %s
		LIMIT ?3 OFFSET ?4
	`, condition, localHistoryFilter, orderBy)
	offset := (opts.Page - 1) * opts.PageSize
	rows, err := s.store.DB().QueryContext(ctx, q, userID, opts.LocalFilter, opts.PageSize, offset)
	if err != nil {
		return nil, fmt.Errorf("read listening history: %w", err)
	}
	defer rows.Close()

	var out []db.HistoryEntry
	for rows.Next() {
		var e db.HistoryEntry
		if err := rows.Scan(
			&e.ID, &e.UserID, &e.Workno, &e.WorkTitle, &e.CircleName, &e.AgeCategory,
			&e.TrackID, &e.TrackName, &e.TrackDur,
			&e.StartedAt, &e.LastAt, &e.Position, &e.Listened, &e.QueueCtx,
		); err != nil {
			return nil, fmt.Errorf("scan listening history: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteEntry deletes a single history session and runs VACUUM + WAL truncate (§9.6).
func (s *Service) DeleteEntry(ctx context.Context, userID, entryID int64) error {
	return s.deleteHistory(ctx, userID, entryID, BySession)
}

// DeleteWorkHistory removes all sessions and track positions for the work
// identified by a session belonging to this user.
func (s *Service) DeleteWorkHistory(ctx context.Context, userID, entryID int64) error {
	return s.deleteHistory(ctx, userID, entryID, ByWork)
}

func (s *Service) deleteHistory(ctx context.Context, userID, entryID int64, grouping Grouping) (resultErr error) {
	if userID <= 0 {
		userID = 1
	}
	tx, err := s.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin history deletion: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("roll back history deletion: %w", err))
		}
	}()

	var workno string
	var trackID sql.NullInt64
	var lastAt int64
	err = tx.QueryRowContext(ctx, `
		SELECT workno, track_id, last_at FROM listen_history WHERE id = ? AND user_id = ?
	`, entryID, userID).Scan(&workno, &trackID, &lastAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("identify history entry: %w", err)
	}

	if grouping == ByWork {
		_, err = tx.ExecContext(ctx, `DELETE FROM play_position
			WHERE user_id = ? AND track_id IN (SELECT id FROM track WHERE workno = ?)`, userID, workno)
	} else if trackID.Valid {
		// Restored sessions can share a timestamp. Break ties by ID
		// exactly as the recent works query does.
		_, err = tx.ExecContext(ctx, `DELETE FROM play_position
			WHERE user_id = ?1 AND track_id = ?2 AND (updated_at IS NULL OR updated_at <= ?3)
			  AND NOT EXISTS (
				SELECT 1 FROM listen_history
				WHERE user_id = ?1 AND track_id = ?2 AND workno = ?4
				  AND (last_at, id) > (?3, ?5)
			  )`, userID, trackID.Int64, lastAt, workno, entryID)
	}
	if err != nil {
		return fmt.Errorf("delete resume positions: %w", err)
	}
	if grouping == ByWork {
		_, err = tx.ExecContext(ctx, "DELETE FROM listen_history WHERE user_id = ? AND workno = ?", userID, workno)
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM listen_history WHERE user_id = ? AND id = ?", userID, entryID)
	}
	if err != nil {
		return fmt.Errorf("delete listening history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit history deletion: %w", err)
	}
	return s.store.VacuumAndTruncateWAL(ctx)
}

// ClearOptions specifies optional time bounds when clearing history (§9 & §9.6).
type ClearOptions struct {
	FromUnix int64 // if >0, delete last_at >= FromUnix
	ToUnix   int64 // if >0, delete last_at <= ToUnix
}

// Clear deletes matching history (and play_position) and MUST execute VACUUM + WAL truncate
// so zero deleted bytes remain in the SQLite file (§9.6 & §12).
func (s *Service) Clear(ctx context.Context, userID int64, opts ClearOptions) (int64, error) {
	if userID <= 0 {
		userID = 1
	}
	where := []string{"user_id = ?"}
	args := []any{userID}
	posWhere := []string{"user_id = ?"}
	posArgs := []any{userID}

	if opts.FromUnix > 0 {
		where = append(where, "last_at >= ?")
		args = append(args, opts.FromUnix)
		posWhere = append(posWhere, "updated_at >= ?")
		posArgs = append(posArgs, opts.FromUnix)
	}
	if opts.ToUnix > 0 {
		where = append(where, "last_at <= ?")
		args = append(args, opts.ToUnix)
		posWhere = append(posWhere, "updated_at <= ?")
		posArgs = append(posArgs, opts.ToUnix)
	}

	res, err := s.store.DB().ExecContext(ctx, "DELETE FROM listen_history WHERE "+strings.Join(where, " AND "), args...)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	_, _ = s.store.DB().ExecContext(ctx, "DELETE FROM play_position WHERE "+strings.Join(posWhere, " AND "), posArgs...)

	if err := s.store.VacuumAndTruncateWAL(ctx); err != nil {
		return affected, err
	}
	return affected, nil
}
