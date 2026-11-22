package db

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// ASMR18TrackTitleCandidate identifies a split ASMR18 stream with placeholder
// track names. ID and StreamURL refer to the original media stream.
type ASMR18TrackTitleCandidate struct {
	ID            int64
	Workno        string
	StreamURL     string
	NeedsDuration bool
	GenericTitles int

	sourceDuration float64
	tracks         []asmr18TitleTrack
}

type asmr18TitleTrack struct {
	id       int64
	order    int
	ordinal  trackTitleOrdinal
	start    sql.NullFloat64
	end      sql.NullFloat64
	duration float64
}

// ListASMR18TrackTitleCandidates finds split streams with numbered titles.
// With no explicit RJ numbers it checks all saved ASMR18 splits.
func (s *Store) ListASMR18TrackTitleCandidates(ctx context.Context, worknos []string) ([]ASMR18TrackTitleCandidate, error) {
	if len(worknos) == 0 {
		return loadASMR18TrackTitleCandidates(ctx, s.db, "", nil)
	}
	args := make([]any, 0, len(worknos))
	placeholders := make([]string, 0, len(worknos))
	for _, workno := range worknos {
		wno := dlsite.NormalizeWorkno(workno)
		if !strings.HasPrefix(wno, "RJ") {
			return nil, fmt.Errorf("expected an RJ number, got %q", workno)
		}
		args = append(args, wno)
		placeholders = append(placeholders, "?")
	}
	return loadASMR18TrackTitleCandidates(ctx, s.db, " AND source.workno IN ("+strings.Join(placeholders, ", ")+")", args)
}

// MatchesKnownDurations checks the numbered cues and all available track
// durations. An open-ended final track can still require a media probe.
func (candidate ASMR18TrackTitleCandidate) MatchesKnownDurations(entries []dlsite.TrackListEntry) bool {
	return candidate.matchesTrackList(entries, 0)
}

// EnrichASMR18TrackTitles renames only numbered child tracks after rechecking
// the actual stored timelines. probedDuration is the HLS media duration when
// the final track is open-ended and has no stored duration evidence.
func (s *Store) EnrichASMR18TrackTitles(ctx context.Context, candidate ASMR18TrackTitleCandidate, entries []dlsite.TrackListEntry, probedDuration float64, dryRun bool) (int, error) {
	if !(probedDuration >= 0) || math.IsInf(probedDuration, 0) {
		return 0, fmt.Errorf("invalid probed duration for %s", candidate.Workno)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	args := []any{candidate.ID, candidate.Workno}
	currentCandidates, err := loadASMR18TrackTitleCandidates(ctx, tx, ` AND source.id = ? AND source.workno = ?`, args)
	if err != nil || len(currentCandidates) == 0 {
		return 0, err
	}
	current := currentCandidates[0]
	if current.StreamURL != candidate.StreamURL {
		return 0, fmt.Errorf("%s ASMR18 stream changed while matching track titles", candidate.Workno)
	}
	if (current.NeedsDuration && probedDuration <= 0) || !current.matchesTrackList(entries, probedDuration) {
		return 0, nil
	}
	titles := make(map[int64]string, current.GenericTitles)
	for index, track := range current.tracks {
		if !track.ordinal.isGeneric {
			continue
		}
		title := strings.TrimSpace(entries[index].Title)
		published, err := parseTrackTitleOrdinal(title)
		if err != nil {
			return 0, err
		}
		if published.isGeneric {
			continue
		}
		titles[track.id] = title
	}
	if dryRun || len(titles) == 0 {
		return len(titles), nil
	}
	if err := writeTrackTitleUpdates(ctx, tx, titles); err != nil {
		return 0, err
	}
	return len(titles), nil
}

func loadASMR18TrackTitleCandidates(ctx context.Context, querier trackTitleQuerier, filter string, args []any) ([]ASMR18TrackTitleCandidate, error) {
	rows, err := querier.QueryContext(ctx, `
		SELECT source.id, source.workno, source.stream_url, COALESCE(source.duration, 0),
			child.id, COALESCE(child.ord, 0), child.display_title, child.start_seconds,
			child.end_seconds, COALESCE(child.duration, 0)
		FROM track child JOIN track source ON source.id = child.source_track_id
		JOIN storage st ON st.id = source.storage_id
		WHERE st.kind = 'asmr18' AND source.workno GLOB 'RJ[0-9]*'
		AND source.source_track_id IS NULL AND COALESCE(source.stream_url, '') != ''
		AND source.workno = child.workno AND source.storage_id = child.storage_id
		`+filter+`
		ORDER BY source.workno, source.id, child.ord
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []ASMR18TrackTitleCandidate
	var current ASMR18TrackTitleCandidate
	for rows.Next() {
		var next ASMR18TrackTitleCandidate
		var track asmr18TitleTrack
		var title string
		if err := rows.Scan(&next.ID, &next.Workno, &next.StreamURL, &next.sourceDuration, &track.id, &track.order, &title, &track.start, &track.end, &track.duration); err != nil {
			return nil, err
		}
		if next.ID != current.ID {
			candidates = appendASMR18TrackTitleCandidate(candidates, current)
			current = next
		}
		track.ordinal, err = parseASMR18TrackTitleOrdinal(title)
		if err != nil {
			return nil, err
		}
		if track.ordinal.isGeneric {
			current.GenericTitles++
		}
		current.tracks = append(current.tracks, track)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return appendASMR18TrackTitleCandidate(candidates, current), nil
}

func appendASMR18TrackTitleCandidate(candidates []ASMR18TrackTitleCandidate, candidate ASMR18TrackTitleCandidate) []ASMR18TrackTitleCandidate {
	if candidate.GenericTitles == 0 {
		return candidates
	}
	last := candidate.tracks[len(candidate.tracks)-1]
	candidate.NeedsDuration = candidate.sourceDuration <= 0 && last.duration <= 0 && !last.end.Valid
	return append(candidates, candidate)
}

func (candidate ASMR18TrackTitleCandidate) matchesTrackList(entries []dlsite.TrackListEntry, probedDuration float64) bool {
	if len(entries) != len(candidate.tracks) || !hasTimedTrackList(entries) {
		return false
	}
	var ordinalShift int
	var hasOrdinalShift bool
	var start float64
	for index, track := range candidate.tracks {
		if track.order != index+1 || !track.start.Valid || track.start.Float64 != start {
			return false
		}
		if track.ordinal.isGeneric {
			shift := track.order - track.ordinal.number
			if (shift != 0 && shift != 1) || (hasOrdinalShift && ordinalShift != shift) {
				return false
			}
			ordinalShift, hasOrdinalShift = shift, true
		}
		published := entries[index].DurationSeconds
		if track.duration > 0 && !trackTitleDurationMatches(track.duration, published) {
			return false
		}
		if track.end.Valid && !matchesASMR18TitleEnd(start, track.end.Float64, published) {
			return false
		}
		if index == len(candidate.tracks)-1 {
			return (candidate.sourceDuration <= 0 || matchesASMR18TitleEnd(start, candidate.sourceDuration, published)) &&
				(probedDuration <= 0 || matchesASMR18TitleEnd(start, probedDuration, published))
		}
		if !track.end.Valid {
			return false
		}
		start = track.end.Float64
	}
	return false
}

func matchesASMR18TitleEnd(start, end, published float64) bool {
	return end > start && trackTitleDurationMatches(end-start, published)
}
