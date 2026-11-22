package db

import (
	"context"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

type asmrOneTrackGroup struct {
	workno    string
	storageID int64
	workRel   string
	directory string
	extension string
}

type asmrOneNumberedTrack struct {
	id       int64
	ordinal  trackTitleOrdinal
	duration float64
	title    string
}

// ListAsmrOneTrackTitleCandidates lists RJ works with a complete measured
// ordinal group and at least one blank title, before requesting DLsite.
func (s *Store) ListAsmrOneTrackTitleCandidates(ctx context.Context) ([]string, error) {
	groups, err := loadAsmrOneTrackGroups(ctx, s.db, "")
	if err != nil {
		return nil, err
	}
	var worknos []string
	seen := make(map[string]bool)
	for group, tracks := range groups {
		if _, eligible := asmrOneTrackGroupStart(tracks); eligible && !seen[group.workno] {
			seen[group.workno] = true
			worknos = append(worknos, group.workno)
		}
	}
	slices.Sort(worknos)
	return worknos, nil
}

// HasAsmrOneTrackTitleCandidate reports whether a work has a group eligible
// for a DLsite title lookup.
func (s *Store) HasAsmrOneTrackTitleCandidate(ctx context.Context, workno string) (bool, error) {
	wno := dlsite.NormalizeWorkno(workno)
	if !strings.HasPrefix(wno, "RJ") {
		return false, fmt.Errorf("expected an RJ number, got %q", workno)
	}
	groups, err := loadAsmrOneTrackGroups(ctx, s.db, wno)
	if err != nil {
		return false, err
	}
	for _, tracks := range groups {
		if _, eligible := asmrOneTrackGroupStart(tracks); eligible {
			return true, nil
		}
	}
	return false, nil
}

// EnrichAsmrOneTrackTitles fills empty display titles for generic numbered
// ASMR.one tracks matched to a complete DLsite list by ordinal and duration.
// A dry run returns the number of eligible labels without saving them.
func (s *Store) EnrichAsmrOneTrackTitles(ctx context.Context, workno string, entries []dlsite.TrackListEntry, dryRun bool) (int, error) {
	wno := dlsite.NormalizeWorkno(workno)
	if !strings.HasPrefix(wno, "RJ") {
		return 0, fmt.Errorf("expected an RJ number, got %q", workno)
	}
	if !hasTimedTrackList(entries) {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	groups, err := loadAsmrOneTrackGroups(ctx, tx, wno)
	if err != nil {
		return 0, err
	}
	titles := make(map[int64]string)
	for _, tracks := range groups {
		firstOrdinal, matches := matchAsmrOneTrackList(tracks, entries)
		if !matches {
			continue
		}
		for _, track := range tracks {
			if track.ordinal.isGeneric && track.title == "" {
				titles[track.id] = strings.TrimSpace(entries[track.ordinal.number-firstOrdinal].Title)
			}
		}
	}
	if dryRun || len(titles) == 0 {
		return len(titles), nil
	}
	if err := writeTrackTitleUpdates(ctx, tx, titles); err != nil {
		return 0, err
	}
	return len(titles), nil
}

func loadAsmrOneTrackGroups(ctx context.Context, querier trackTitleQuerier, workno string) (map[asmrOneTrackGroup][]asmrOneNumberedTrack, error) {
	query := `
		SELECT t.workno, t.id, t.storage_id, t.work_rel, t.rel_path, COALESCE(t.duration, 0), t.display_title
		FROM track t JOIN storage st ON st.id = t.storage_id
		WHERE t.source_track_id IS NULL AND st.kind = 'asmrone' AND t.workno GLOB 'RJ[0-9]*'
		AND EXISTS (
			SELECT 1 FROM track untitled
			WHERE untitled.workno = t.workno AND untitled.storage_id = t.storage_id AND untitled.work_rel = t.work_rel
			AND untitled.source_track_id IS NULL AND untitled.display_title = '' AND untitled.duration > 0
		)`
	var args []any
	if workno != "" {
		query += ` AND t.workno = ?`
		args = append(args, workno)
	}
	rows, err := querier.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make(map[asmrOneTrackGroup][]asmrOneNumberedTrack)
	for rows.Next() {
		var relPath string
		var group asmrOneTrackGroup
		var track asmrOneNumberedTrack
		if err := rows.Scan(&group.workno, &track.id, &group.storageID, &group.workRel, &relPath, &track.duration, &track.title); err != nil {
			return nil, err
		}
		relPath = strings.ReplaceAll(relPath, "\\", "/")
		extension := path.Ext(relPath)
		group.directory, group.extension = path.Dir(relPath), strings.ToLower(extension)
		stem := strings.TrimSuffix(path.Base(relPath), extension)
		track.ordinal, err = parseTrackTitleOrdinal(stem)
		if err != nil {
			return nil, err
		}
		groups[group] = append(groups[group], track)
	}
	return groups, rows.Err()
}

func matchAsmrOneTrackList(tracks []asmrOneNumberedTrack, entries []dlsite.TrackListEntry) (int, bool) {
	if len(tracks) != len(entries) {
		return 0, false
	}
	firstOrdinal, eligible := asmrOneTrackGroupStart(tracks)
	if !eligible {
		return 0, false
	}
	for _, track := range tracks {
		if !trackTitleDurationMatches(track.duration, entries[track.ordinal.number-firstOrdinal].DurationSeconds) {
			return 0, false
		}
	}
	return firstOrdinal, true
}

func asmrOneTrackGroupStart(tracks []asmrOneNumberedTrack) (int, bool) {
	if len(tracks) < 2 {
		return 0, false
	}
	seenOrdinals := make([]bool, len(tracks)+1)
	hasBlankGenericTitle := false
	for _, track := range tracks {
		if !track.ordinal.available || track.ordinal.number > len(tracks) || !(track.duration > 0) || math.IsInf(track.duration, 0) {
			return 0, false
		}
		if seenOrdinals[track.ordinal.number] {
			return 0, false
		}
		seenOrdinals[track.ordinal.number] = true
		hasBlankGenericTitle = hasBlankGenericTitle || (track.ordinal.isGeneric && track.title == "")
	}
	// With N distinct numbers in [0, N], exactly one endpoint must be
	// absent to establish a complete zero-based or one-based sequence.
	if !hasBlankGenericTitle || seenOrdinals[0] == seenOrdinals[len(tracks)] {
		return 0, false
	}
	if seenOrdinals[0] {
		return 0, true
	}
	return 1, true
}
