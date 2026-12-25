package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/SiIverAsh/otoha/internal/db"
)

// QueueTrack contains the metadata needed to play one saved playlist item.
// Audio and subtitles are addressed by ID, without exposing upstream URLs.
type QueueTrack struct {
	ID            int64        `json:"id"`
	Workno        string       `json:"workno"`
	WorkTitle     string       `json:"workTitle"`
	WorkVAs       []string     `json:"workVas"`
	WorkCircle    string       `json:"workCircle"`
	WorkTags      []string     `json:"workTags"`
	AgeCategory   int          `json:"age_category"`
	Title         string       `json:"title"`
	RelPath       string       `json:"rel_path"`
	Duration      *float64     `json:"duration"`
	SourceTrackID *int64       `json:"source_track_id,omitempty"`
	StartSeconds  *float64     `json:"start_seconds,omitempty"`
	EndSeconds    *float64     `json:"end_seconds,omitempty"`
	Chapters      []db.Chapter `json:"chapters"`
	IsRemote      bool         `json:"is_remote"`
	StreamIsHLS   bool         `json:"streamIsHLS"`
}

// PlaylistQueue restores visible items from this user's session in playback
// order. The current work and each joined track must pass the age filter.
func (s *Service) PlaylistQueue(ctx context.Context, userID, sessionID int64, ageMode string) ([]QueueTrack, error) {
	ageFilter := ageSQLFilter(ageMode)
	query := fmt.Sprintf(`
		WITH saved AS (
			SELECT lh.queue_ctx
			FROM listen_history lh
			INNER JOIN work w ON w.workno = lh.workno
			WHERE lh.id = ? AND lh.user_id = ? AND %s
		)
		SELECT tr.id, tr.workno, w.title, COALESCE(w.circle_name, ''), COALESCE(w.age_category, 0),
			COALESCE(tr.display_title, ''), tr.rel_path,
			COALESCE(tr.duration, source.duration - tr.start_seconds),
			tr.source_track_id, tr.start_seconds, COALESCE(tr.end_seconds, tr.start_seconds + tr.duration),
			COALESCE(st.kind IN ('asmrone', 'asmr18'), 0),
			COALESCE(st.kind = 'asmr18', 0),
			(SELECT json_group_array(p.name ORDER BY p.id) FROM work_person wp
				INNER JOIN person p ON p.id = wp.person_id WHERE wp.workno = w.workno AND wp.role = 'va'),
			(SELECT json_group_array(t.name ORDER BY t.id) FROM work_tag wt
				INNER JOIN tag t ON t.id = wt.tag_id WHERE wt.workno = w.workno),
			(SELECT json_group_array(json_object('title', c.title, 'start', c.start) ORDER BY c.ord)
				FROM track_chapter c WHERE c.track_id = tr.id)
		FROM saved
		CROSS JOIN json_each(saved.queue_ctx, '$.track_ids') item
		INNER JOIN track tr ON tr.id = item.value
		INNER JOIN work w ON w.workno = tr.workno
		LEFT JOIN track source ON source.id = tr.source_track_id
		LEFT JOIN storage st ON st.id = tr.storage_id
		WHERE %s
		ORDER BY item.key`, ageFilter, ageFilter)
	rows, err := s.store.DB().QueryContext(ctx, query, sessionID, userID)
	if err != nil {
		return nil, fmt.Errorf("query history queue: %w", err)
	}
	defer func() { _ = rows.Close() }()
	tracks := []QueueTrack{}
	for rows.Next() {
		var track QueueTrack
		var vas, tags, chapters []byte
		if err := rows.Scan(&track.ID, &track.Workno, &track.WorkTitle, &track.WorkCircle,
			&track.AgeCategory, &track.Title, &track.RelPath, &track.Duration, &track.SourceTrackID,
			&track.StartSeconds, &track.EndSeconds, &track.IsRemote, &track.StreamIsHLS,
			&vas, &tags, &chapters); err != nil {
			return nil, fmt.Errorf("scan history queue: %w", err)
		}
		if err := json.Unmarshal(vas, &track.WorkVAs); err != nil {
			return nil, fmt.Errorf("decode queue actors: %w", err)
		}
		if err := json.Unmarshal(tags, &track.WorkTags); err != nil {
			return nil, fmt.Errorf("decode queue tags: %w", err)
		}
		if err := json.Unmarshal(chapters, &track.Chapters); err != nil {
			return nil, fmt.Errorf("decode queue chapters: %w", err)
		}
		tracks = append(tracks, track)
	}
	return tracks, rows.Err()
}

// PlaybackForWork returns the last resumable item for this account and source.
// An empty source follows the library's default source selection.
func PlaybackForWork(ctx context.Context, store *db.Store, userID int64, workno string, source db.WorkSource) (*db.HistoryEntry, error) {
	var entry db.HistoryEntry
	err := store.DB().QueryRowContext(ctx, `
		SELECT lh.id, lh.workno, lh.track_id, COALESCE(lh.position, 0), COALESCE(lh.queue_ctx, '')
		FROM listen_history lh
		INNER JOIN track tr ON tr.id = lh.track_id AND tr.workno = lh.workno
		LEFT JOIN storage st ON st.id = tr.storage_id
		WHERE lh.user_id = ? AND lh.workno = ? AND (? = '' OR st.kind = ?)
		ORDER BY lh.last_at DESC, lh.id DESC LIMIT 1`,
		userID, workno, source, source,
	).Scan(&entry.ID, &entry.Workno, &entry.TrackID, &entry.Position, &entry.QueueCtx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load work playback position: %w", err)
	}
	return &entry, nil
}
