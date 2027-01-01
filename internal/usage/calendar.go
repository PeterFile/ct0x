package usage

import (
	"time"

	"agentworkspace/internal/domain"
)

type Period struct {
	FirstDay, LastDay time.Time
	Start, End        time.Time
}

func CalendarPeriod(q domain.UsageQuery) Period {
	zone := q.Location
	if zone == nil {
		zone = time.Local
	}
	period := Period{FirstDay: calendarDay(q.From), LastDay: calendarDay(q.To)}
	if !period.FirstDay.IsZero() {
		period.Start = dayStart(period.FirstDay, zone)
	}
	if !period.LastDay.IsZero() {
		period.End = dayStart(period.LastDay.AddDate(0, 0, 1), zone)
	}
	return period
}

func calendarDay(value time.Time) time.Time {
	y, m, d := value.Date()
	if value.Hour() != 0 && value.Equal(time.Date(y, m, d+1, 0, 0, 0, 0, value.Location())) {
		d++
	}
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func dayStart(day time.Time, zone *time.Location) time.Time {
	cursor := day.Add(-24 * time.Hour).In(zone)
	for {
		_, offset := cursor.Zone()
		_, next := cursor.ZoneBounds()
		midnight := day.Add(-time.Duration(offset) * time.Second)
		if midnight.Before(cursor) {
			return cursor.UTC()
		}
		if !next.After(cursor) || midnight.Before(next) {
			return midnight
		}
		cursor = next
	}
}
