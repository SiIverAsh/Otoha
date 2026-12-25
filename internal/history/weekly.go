package history

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Credit sums listening time for one distinct creator.
type Credit struct {
	Name    string
	Seconds float64
}

// WeeklyListening includes the listener's local Monday through today or Sunday.
type WeeklyListening struct {
	Start, End                                     time.Time
	Seconds, Hidden, MissingActors, MissingCircles float64
	Actors, Circles                                []Credit
}

// TotalListening counts all retained listening for the current rating filter.
func (s *Service) TotalListening(ctx context.Context, userID int64, ageMode string) (float64, error) {
	var seconds float64
	err := s.store.DB().QueryRowContext(ctx, `
		SELECT COALESCE(SUM(lh.listened), 0) FROM listen_history lh
		INNER JOIN work w ON w.workno = lh.workno
		WHERE lh.user_id = ? AND `+ageSQLFilter(ageMode), userID).Scan(&seconds)
	return seconds, err
}

func sortedCredits(totals map[string]float64) []Credit {
	result := make([]Credit, 0, len(totals))
	for name, seconds := range totals {
		result = append(result, Credit{Name: name, Seconds: seconds})
	}
	slices.SortFunc(result, func(a, b Credit) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.Name, b.Name))
	})
	return result
}

// WeeklyRanking credits each voice the full duration, without duplicating
// that time in the week's total or the circle ranking.
func (s *Service) WeeklyRanking(ctx context.Context, userID int64, ageMode string, today time.Time, selected string) (WeeklyListening, error) {
	date, err := time.ParseInLocation(time.DateOnly, selected, today.Location())
	if err != nil || date.After(today) || date.Year() < 1 {
		date = today
	}
	start := date.AddDate(0, 0, -(int(date.Weekday())+6)%7)
	end := start.AddDate(0, 0, 6)
	if end.After(today) {
		end = today
	}
	week := WeeklyListening{Start: start, End: end}
	rows, err := s.store.DB().QueryContext(ctx, fmt.Sprintf(`
		WITH totals AS (
			SELECT workno, SUM(listened) AS seconds FROM listen_history
			WHERE user_id = ? AND last_at >= ? AND last_at < ? AND listened > 0
			GROUP BY workno
		)
		SELECT DISTINCT w.workno, totals.seconds, COALESCE((%s), 0),
			TRIM(COALESCE(w.circle_name, '')), TRIM(COALESCE(p.name, ''))
		FROM totals INNER JOIN work w ON w.workno = totals.workno
		LEFT JOIN work_person wp ON wp.workno = w.workno AND wp.role = 'va'
		LEFT JOIN person p ON p.id = wp.person_id
		ORDER BY w.workno
	`, ageSQLFilter(ageMode)), userID, start.Unix(), end.AddDate(0, 0, 1).Unix())
	if err != nil {
		return WeeklyListening{}, err
	}
	defer func() { _ = rows.Close() }()
	actors, circles := make(map[string]float64), make(map[string]float64)
	var previous string
	var credited bool
	for rows.Next() {
		var workno, circle, actor string
		var seconds float64
		var visible bool
		if err := rows.Scan(&workno, &seconds, &visible, &circle, &actor); err != nil {
			return WeeklyListening{}, err
		}
		if previous != workno {
			previous, credited = workno, false
			week.Seconds += seconds
			if !visible {
				week.Hidden += seconds
				continue
			}
			if circle != "" && !strings.EqualFold(circle, "N/A") {
				circles[circle] += seconds
			} else {
				week.MissingCircles += seconds
			}
			week.MissingActors += seconds
		}
		if visible && actor != "" && !strings.EqualFold(actor, "N/A") {
			actors[actor] += seconds
			if !credited {
				week.MissingActors -= seconds
				credited = true
			}
		}
	}
	week.Actors, week.Circles = sortedCredits(actors), sortedCredits(circles)
	return week, rows.Err()
}
