package db

import (
	"context"
	"database/sql"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/SiIverAsh/otoha/internal/dlsite"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

const (
	trackTitleDurationMinTolerance   = 1.1
	trackTitleDurationMaxTolerance   = 5.0
	trackTitleDurationToleranceRatio = 0.005
	numberedTrackLabel               = `(?i)^(?:(?:Track|Trk|Tr|Chapter|Ch|トラック|第)[ _.-]*)?([0-9]{1,4})(?:[ _.-]*[話章])?`
)

var (
	genericTrackLabel       = regexp.MustCompile(numberedTrackLabel + `(?:[ _.-]*(?:(?:SE|BGM|環境音)[ _]*(?:あり|なし|有り|無し)|\(No[ _]+SE\))(?:[ _.-]*ver\.?)?)?$`)
	plainNumberedTrackLabel = regexp.MustCompile(numberedTrackLabel + `$`)
	namedTrackLabel         = regexp.MustCompile(numberedTrackLabel + `[ ._、・:–—-]+.*\pL`)
)

type trackTitleOrdinal struct {
	number    int
	available bool
	isGeneric bool
}

type trackTitleQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func parseTrackTitleOrdinal(label string) (trackTitleOrdinal, error) {
	label = width.Fold.String(strings.TrimSpace(label))
	if generic := genericTrackLabel.FindStringSubmatch(label); generic != nil {
		return decodeTrackTitleOrdinal(generic, true)
	}
	return decodeTrackTitleOrdinal(namedTrackLabel.FindStringSubmatch(label), false)
}

func parseASMR18TrackTitleOrdinal(label string) (trackTitleOrdinal, error) {
	label = norm.NFKC.String(strings.TrimSpace(label))
	return decodeTrackTitleOrdinal(plainNumberedTrackLabel.FindStringSubmatch(label), true)
}

func decodeTrackTitleOrdinal(match []string, isGeneric bool) (trackTitleOrdinal, error) {
	if match == nil {
		return trackTitleOrdinal{}, nil
	}
	ordinal, err := strconv.Atoi(match[1])
	if err != nil {
		return trackTitleOrdinal{}, err
	}
	return trackTitleOrdinal{number: ordinal, available: true, isGeneric: isGeneric}, nil
}

func writeTrackTitleUpdates(ctx context.Context, tx *sql.Tx, titles map[int64]string) error {
	for trackID, title := range titles {
		if _, err := tx.ExecContext(ctx, `UPDATE track SET display_title = ? WHERE id = ?`, title, trackID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hasTimedTrackList(entries []dlsite.TrackListEntry) bool {
	if len(entries) < 2 {
		return false
	}
	for _, entry := range entries {
		if strings.TrimSpace(entry.Title) == "" || !(entry.DurationSeconds > 0) || math.IsInf(entry.DurationSeconds, 0) {
			return false
		}
	}
	return true
}

func trackTitleDurationMatches(duration, published float64) bool {
	allowance := published * trackTitleDurationToleranceRatio
	tolerance := min(trackTitleDurationMaxTolerance, max(trackTitleDurationMinTolerance, allowance))
	return math.Abs(duration-published) <= tolerance
}
