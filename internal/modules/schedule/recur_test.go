package schedule

import (
	"testing"
	"time"

	"dashbord/internal/store"
)

var shanghai = time.FixedZone("CST", 8*3600)

func ev(repeat string, start time.Time, dur time.Duration) *store.ScheduleEvent {
	return &store.ScheduleEvent{ID: "e", Title: "t", Repeat: repeat, StartAt: start, EndAt: start.Add(dur), RemindMinutes: store.NoReminder}
}

func day(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, shanghai)
}

func TestStartsRules(t *testing.T) {
	cases := []struct {
		name   string
		e      *store.ScheduleEvent
		from   time.Time
		to     time.Time
		expect []time.Time
	}{
		{"none inside", ev(store.RepeatNone, day(2026, 12, 1, 10, 0), time.Hour), day(2026, 12, 1, 0, 0), day(2026, 12, 2, 0, 0), []time.Time{day(2026, 12, 1, 10, 0)}},
		{"none outside", ev(store.RepeatNone, day(2026, 12, 1, 10, 0), time.Hour), day(2026, 12, 2, 0, 0), day(2026, 12, 3, 0, 0), nil},
		{"daily far future", ev(store.RepeatDaily, day(2020, 1, 1, 9, 0), 0), day(2026, 12, 1, 0, 0), day(2026, 12, 3, 0, 0), []time.Time{day(2026, 12, 1, 9, 0), day(2026, 12, 2, 9, 0)}},
		// 2026-12-04 is a Friday
		{"weekdays skip weekend", ev(store.RepeatWeekdays, day(2026, 12, 3, 9, 0), 0), day(2026, 12, 3, 0, 0), day(2026, 12, 8, 0, 0), []time.Time{day(2026, 12, 3, 9, 0), day(2026, 12, 4, 9, 0), day(2026, 12, 7, 9, 0)}},
		{"weekly", ev(store.RepeatWeekly, day(2026, 11, 2, 10, 0), 0), day(2026, 11, 20, 0, 0), day(2026, 12, 8, 0, 0), []time.Time{day(2026, 11, 23, 10, 0), day(2026, 11, 30, 10, 0), day(2026, 12, 7, 10, 0)}},
		{"monthly 31st skips short months", ev(store.RepeatMonthly, day(2026, 1, 31, 8, 0), 0), day(2026, 1, 1, 0, 0), day(2026, 6, 1, 0, 0), []time.Time{day(2026, 1, 31, 8, 0), day(2026, 3, 31, 8, 0), day(2026, 5, 31, 8, 0)}},
		{"yearly feb 29", ev(store.RepeatYearly, day(2024, 2, 29, 8, 0), 0), day(2025, 1, 1, 0, 0), day(2029, 1, 1, 0, 0), []time.Time{day(2028, 2, 29, 8, 0)}},
	}
	for _, c := range cases {
		got := Starts(c.e, c.from, c.to, shanghai)
		if len(got) != len(c.expect) {
			t.Fatalf("%s: got %v want %v", c.name, got, c.expect)
		}
		for i := range got {
			if !got[i].Equal(c.expect[i]) {
				t.Fatalf("%s: [%d] got %v want %v", c.name, i, got[i], c.expect[i])
			}
		}
	}
}

func TestRepeatUntil(t *testing.T) {
	e := ev(store.RepeatDaily, day(2026, 12, 1, 9, 0), 0)
	u := day(2026, 12, 3, 23, 59)
	e.RepeatUntil = &u
	if got := Starts(e, day(2026, 11, 1, 0, 0), day(2027, 1, 1, 0, 0), shanghai); len(got) != 3 {
		t.Fatalf("got %d occurrences, want 3", len(got))
	}
}

func TestOverlappingIncludesRunningEvent(t *testing.T) {
	e := ev(store.RepeatNone, day(2026, 12, 1, 23, 0), 2*time.Hour)
	if got := Overlapping(e, day(2026, 12, 2, 0, 0), day(2026, 12, 3, 0, 0), shanghai); len(got) != 1 {
		t.Fatalf("event running across midnight should overlap the next day, got %v", got)
	}
}

func TestDueReminder(t *testing.T) {
	e := ev(store.RepeatDaily, day(2026, 12, 1, 10, 0), time.Hour)
	e.RemindMinutes = 10
	// reminder time 09:50; checking (09:49, 09:50] fires
	occ, ok := DueReminder(e, day(2026, 12, 2, 9, 49), day(2026, 12, 2, 9, 50), shanghai, 0)
	if !ok || !occ.Equal(day(2026, 12, 2, 10, 0)) {
		t.Fatalf("expected reminder for 12-02 10:00, got %v %v", occ, ok)
	}
	// already reminded
	e.RemindedAt = &occ
	if _, ok := DueReminder(e, day(2026, 12, 2, 9, 49), day(2026, 12, 2, 9, 50), shanghai, 0); ok {
		t.Fatal("reminder must not fire twice")
	}
	// not yet due
	e.RemindedAt = nil
	if _, ok := DueReminder(e, day(2026, 12, 2, 9, 40), day(2026, 12, 2, 9, 49), shanghai, 0); ok {
		t.Fatal("reminder fired early")
	}
	// disabled
	e.RemindMinutes = store.NoReminder
	if _, ok := DueReminder(e, day(2026, 12, 2, 9, 49), day(2026, 12, 2, 9, 50), shanghai, 0); ok {
		t.Fatal("disabled reminder fired")
	}
}
