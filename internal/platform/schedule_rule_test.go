package platform

import (
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestScheduleCivil(t *testing.T) {
	for _, tc := range []struct {
		location, hour, after, want string
		day                         int
		weekdays                    []int
	}{
		{"America/New_York", "09:00", "2040-12-30T14:00:00Z", "2040-12-31T14:00:00Z", 0, nil},
		{"America/New_York", "09:00", "2040-12-31T14:00:00Z", "2041-01-01T14:00:00Z", 0, nil},
		{"Europe/Berlin", "09:00", "2040-12-30T08:00:00Z", "2040-12-31T08:00:00Z", 0, nil},
		{"America/New_York", "02:30", "2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z", 0, nil},
		{"America/New_York", "01:30", "2026-11-01T00:00:00Z", "2026-11-01T05:30:00Z", 0, nil},
		{"America/New_York", "01:30", "2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z", 0, nil},
		{"Europe/Berlin", "02:30", "2026-10-24T08:00:00Z", "2026-10-25T00:30:00Z", 0, nil},
		{"Australia/Lord_Howe", "01:45", "2026-04-04T03:00:00Z", "2026-04-04T14:45:00Z", 0, nil},
		{"Asia/Shanghai", "09:00", "2026-03-07T01:00:00Z", "2026-03-08T01:00:00Z", 0, []int{0, 1}},
		{"UTC", "09:00", "2026-01-31T09:00:00Z", "2026-03-31T09:00:00Z", 31, nil},
	} {
		rule := domain.ScheduleRule{Kind: "daily", Timezone: tc.location, Time: tc.hour, Day: tc.day, Weekdays: tc.weekdays}
		if rule.Day > 0 {
			rule.Kind = "monthly"
		}
		if len(rule.Weekdays) > 0 {
			rule.Kind = "weekly"
		}
		after, _ := time.Parse(time.RFC3339, tc.after)
		c, err := newScheduleClock(rule, after)
		if err != nil {
			t.Fatal(err)
		}
		got := c.next(after).Format(time.RFC3339)
		if got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}

func TestScheduleRuleBoundaries(t *testing.T) {
	start := time.Date(2026, 2, 3, 4, 5, 6, 123, time.UTC)
	for _, rule := range []domain.ScheduleRule{
		{}, {Kind: "once"}, {Kind: "once", At: &start}, {Kind: "interval"}, {Kind: "interval", IntervalMinutes: 525601},
		{Kind: "daily", Timezone: "Local", Time: "10:00"}, {Kind: "daily", Timezone: "UTC", Time: "9:00"},
		{Kind: "weekly", Timezone: "UTC", Time: "09:00", Weekdays: []int{1, 1}},
		{Kind: "weekly", Timezone: "UTC", Time: "09:00", Weekdays: []int{7}},
		{Kind: "daily", Timezone: "UTC", Time: "10:00", Day: 8},
		{Kind: "daily", Timezone: "Jupiter/Io", Time: "10:00"},
	} {
		if _, err := newScheduleClock(rule, start); !errors.Is(err, domain.Invalid) {
			t.Fatalf("accepted %+v: %v", rule, err)
		}
	}
	c, err := newScheduleClock(domain.ScheduleRule{Kind: "interval", IntervalMinutes: 1}, start)
	if err != nil {
		t.Fatal(err)
	}
	first := c.next(start)
	last, next, missed := c.due(first, start.Add(72*time.Hour))
	if !first.Equal(start.Add(time.Minute)) || !last.Equal(start.Add(72*time.Hour)) || !next.Equal(last.Add(time.Minute)) || missed != 4319 {
		t.Fatalf("first %v, last %v, next %v, missed %d", first, last, next, missed)
	}
	if got := c.next(first.Add(-time.Nanosecond)); !got.Equal(first) {
		t.Fatal(got)
	}
	once, err := newScheduleClock(domain.ScheduleRule{Kind: "once", At: &first}, start)
	if err != nil || !once.next(start).Equal(first) || !once.next(first).IsZero() {
		t.Fatal(once, err)
	}
}
