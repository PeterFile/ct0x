package platform

import (
	"slices"
	"time"

	"agentworkspace/internal/domain"
)

type scheduleClock struct {
	rule         domain.ScheduleRule
	location     *time.Location
	hour, minute int
}

func newScheduleClock(rule domain.ScheduleRule, after time.Time) (scheduleClock, error) {
	c := scheduleClock{rule: rule}
	invalid := domain.Problem{Code: domain.Invalid, Message: "请核对定时工作的时间、时区和重复规则"}
	if rule.Kind == "once" || rule.Kind == "interval" {
		if rule.Time != "" || rule.Timezone != "" || rule.Day != 0 || len(rule.Weekdays) > 0 {
			return c, invalid
		}
		if rule.Kind == "interval" {
			if rule.IntervalMinutes < 1 || rule.IntervalMinutes > 525600 {
				return c, invalid
			}
			if rule.At == nil && !after.IsZero() {
				first := after.Add(time.Duration(rule.IntervalMinutes) * time.Minute)
				rule.At = &first
			}
		} else if rule.IntervalMinutes != 0 {
			return c, invalid
		}
		if rule.At == nil || !rule.At.After(after) || rule.At.UTC().Year() > 9998 {
			return c, domain.Problem{Code: domain.Invalid, Message: "请设置将来的首次运行时间"}
		}
		first := rule.At.UTC()
		c.rule.At = &first
		return c, nil
	}
	if rule.At != nil || rule.IntervalMinutes != 0 || rule.Timezone == "" || rule.Timezone == "Local" || len(rule.Timezone) > 128 ||
		(rule.Kind != "weekly" && len(rule.Weekdays) > 0) || (rule.Kind != "monthly" && rule.Day != 0) {
		return c, invalid
	}
	switch rule.Kind {
	case "daily":
	case "weekly":
		if len(rule.Weekdays) == 0 || len(rule.Weekdays) > 7 {
			return c, invalid
		}
		for i, d := range rule.Weekdays {
			if d < 0 || d > 6 || slices.Contains(rule.Weekdays[:i], d) {
				return c, invalid
			}
		}
	case "monthly":
		if rule.Day < 1 || rule.Day > 31 {
			return c, invalid
		}
	default:
		return c, invalid
	}
	at, err := time.Parse("15:04", rule.Time)
	if err != nil || len(rule.Time) != 5 {
		return c, invalid
	}
	c.hour, c.minute = at.Hour(), at.Minute()
	c.location, err = time.LoadLocation(rule.Timezone)
	if err != nil {
		return c, invalid
	}
	return c, nil
}

func (c scheduleClock) next(after time.Time) time.Time {
	rule := c.rule
	if rule.At != nil {
		if rule.At.After(after) {
			return *rule.At
		}
		if rule.Kind == "once" {
			return time.Time{}
		}
		step := int64(rule.IntervalMinutes) * 60
		elapsed := after.Unix() - rule.At.Unix()
		if after.Nanosecond() < rule.At.Nanosecond() {
			elapsed--
		}
		return time.Unix(rule.At.Unix()+(elapsed/step+1)*step, int64(rule.At.Nanosecond())).UTC()
	}
	y, m, d := after.In(c.location).Date()
	wall := time.Date(y, m, d, c.hour, c.minute, 0, 0, time.UTC)
	for ; wall.Year() <= 9999; wall = wall.AddDate(0, 0, 1) {
		if rule.Kind == "monthly" && wall.Day() != rule.Day || rule.Kind == "weekly" && !slices.Contains(rule.Weekdays, int(wall.Weekday())) {
			continue
		}
		at := civilSlot(wall, c.location)
		if at.After(after) {
			return at
		}
	}
	return time.Time{}
}

func civilSlot(wall time.Time, location *time.Location) time.Time {
	var earliest time.Time
	for _, delta := range []int{-1, 0, 1} {
		_, offset := wall.AddDate(0, 0, delta).In(location).Zone()
		slot := wall.Add(-time.Duration(offset) * time.Second)
		_, actual := slot.In(location).Zone()
		if actual == offset && (earliest.IsZero() || slot.Before(earliest)) {
			earliest = slot
		}
	}
	return earliest
}

func (c scheduleClock) due(first, now time.Time) (last, next time.Time, missed int64) {
	if c.rule.Kind == "interval" {
		step := time.Duration(c.rule.IntervalMinutes) * time.Minute
		next = c.next(now)
		last = next.Add(-step)
		return last, next, (last.Unix() - first.Unix()) / int64(step/time.Second)
	}
	last = first
	for {
		next = c.next(last)
		if next.IsZero() || next.After(now) {
			return
		}
		last = next
		missed++
	}
}
