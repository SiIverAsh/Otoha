package history

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"
)

const activityWeeks = 20

// ActivityWork summarizes one work's recorded listening on the selected day.
type ActivityWork struct {
	Workno, Title string
	Seconds       float64
}

// Activity groups retained sessions by their local end date over the last 20 weeks.
type Activity struct {
	FirstDay, Today time.Time
	DailySeconds    map[string]float64
	TotalSeconds    float64
	SelectedDay     string
	Works           []ActivityWork
	Week            WeeklyListening
	LifetimeSeconds float64
}

// ListeningActivity sums measured listening time using the calendar of now's location.
func (s *Service) ListeningActivity(ctx context.Context, userID int64, ageMode string, now time.Time, selected string) (Activity, error) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	daysSinceMonday := (int(today.Weekday()) + 6) % 7
	first := today.AddDate(0, 0, -daysSinceMonday-7*(activityWeeks-1))
	activity := Activity{FirstDay: first, Today: today, DailySeconds: make(map[string]float64)}
	if day, err := time.ParseInLocation(time.DateOnly, selected, now.Location()); err == nil && !day.Before(first) && !day.After(today) {
		activity.SelectedDay = selected
	}

	query := fmt.Sprintf(`
		SELECT lh.last_at, lh.listened, w.workno, w.title
		FROM listen_history lh
		JOIN work w ON w.workno = lh.workno
		WHERE lh.user_id = ? AND lh.last_at >= ? AND lh.last_at < ?
		  AND lh.listened > 0 AND %s
	`, ageSQLFilter(ageMode))
	rows, err := s.store.DB().QueryContext(ctx, query, userID, first.Unix(), today.AddDate(0, 0, 1).Unix())
	if err != nil {
		return Activity{}, err
	}
	defer rows.Close()

	works := make(map[string]ActivityWork)
	for rows.Next() {
		var lastAt int64
		var work ActivityWork
		if err := rows.Scan(&lastAt, &work.Seconds, &work.Workno, &work.Title); err != nil {
			return Activity{}, err
		}
		date := time.Unix(lastAt, 0).In(now.Location()).Format(time.DateOnly)
		activity.TotalSeconds += work.Seconds
		activity.DailySeconds[date] += work.Seconds
		if date == activity.SelectedDay {
			work.Seconds += works[work.Workno].Seconds
			works[work.Workno] = work
		}
	}
	if err := rows.Err(); err != nil {
		return Activity{}, err
	}
	for _, work := range works {
		activity.Works = append(activity.Works, work)
	}
	slices.SortFunc(activity.Works, func(a, b ActivityWork) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.Workno, b.Workno))
	})
	return activity, nil
}
