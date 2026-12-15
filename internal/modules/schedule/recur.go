package schedule

import (
	"slices"
	"time"

	"dashbord/internal/holidays"
	"dashbord/internal/store"
)

// maxSteps bounds the expansion of one event so a bad rule can never spin.
const maxSteps = 20000

// byWeekday reports whether a weekly rule selects its own weekdays and so steps day by day.
func byWeekday(r store.RepeatRule) bool { return r.Repeat == store.RepeatWeekly && len(r.Days) > 0 }

// nth returns the start of the n-th candidate occurrence (wall clock preserved across DST) and
// whether it exists: monthly/yearly rules skip months without that day (e.g. the 31st, Feb 29).
func nth(r store.RepeatRule, s0 time.Time, n int) (time.Time, bool) {
	every := r.Step()
	switch r.Repeat {
	case store.RepeatDaily:
		return s0.AddDate(0, 0, n*every), true
	case store.RepeatWeekdays:
		t := s0.AddDate(0, 0, n)
		return t, t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
	case store.RepeatWorkdays:
		t := s0.AddDate(0, 0, n)
		return t, holidays.IsWorkday(t)
	case store.RepeatWeekly:
		if byWeekday(r) {
			return r.WeekdayStep(s0, n)
		}
		return s0.AddDate(0, 0, 7*n*every), true
	case store.RepeatMonthly, store.RepeatYearly:
		y, m := s0.Year(), int(s0.Month())
		if r.Repeat == store.RepeatMonthly {
			m += n * every
		} else {
			y += n * every
		}
		t := time.Date(y, time.Month(m), s0.Day(), s0.Hour(), s0.Minute(), s0.Second(), 0, s0.Location())
		return t, t.Day() == s0.Day()
	default:
		return s0, n == 0
	}
}

// firstStep is a step index at or before the first occurrence that can start at or after from,
// so daily/weekly rules do not walk years of history.
func firstStep(r store.RepeatRule, s0, from time.Time) int {
	if !from.After(s0) {
		return 0
	}
	days := int(from.Sub(s0).Hours()/24) - 2 // DST slack
	if byWeekday(r) {
		return max(days, 0)
	}
	every := r.Step()
	switch r.Repeat {
	case store.RepeatDaily, store.RepeatWeekdays, store.RepeatWorkdays:
		return max(days/every, 0)
	case store.RepeatWeekly:
		return max(days/(7*every), 0)
	case store.RepeatMonthly:
		return max((days/31-1)/every, 0)
	case store.RepeatYearly:
		return max((days/366-1)/every, 0)
	}
	return 0
}

// DateKey is the local date an occurrence is identified by when it is skipped or replaced.
func DateKey(t time.Time, loc *time.Location) string { return t.In(loc).Format(time.DateOnly) }

// Starts returns the starts of e's occurrences with from <= start < to, in loc.
func Starts(e *store.ScheduleEvent, from, to time.Time, loc *time.Location) []time.Time {
	s0 := e.StartAt.In(loc)
	r := e.Rule()
	var out []time.Time
	for n, steps := firstStep(r, s0, from), 0; steps < maxSteps; n, steps = n+1, steps+1 {
		t, ok := nth(r, s0, n)
		if !t.Before(to) || (e.RepeatUntil != nil && t.After(*e.RepeatUntil)) {
			break
		}
		if ok && !t.Before(from) && !slices.Contains(e.ExDates, DateKey(t, loc)) {
			out = append(out, t)
		}
		if e.Repeat == store.RepeatNone || e.Repeat == "" {
			break
		}
	}
	return out
}

// Overlapping returns the starts of occurrences that overlap [from, to). Zero-length events
// count when they start inside the window.
func Overlapping(e *store.ScheduleEvent, from, to time.Time, loc *time.Location) []time.Time {
	dur := e.EndAt.Sub(e.StartAt)
	var out []time.Time
	for _, s := range Starts(e, from.Add(-dur), to, loc) {
		end := s.Add(dur)
		if end.After(from) || (dur == 0 && !s.Before(from)) {
			out = append(out, s)
		}
	}
	return out
}

// reminderLead is how long before an occurrence its reminder is due (negative: after its start).
func reminderLead(e *store.ScheduleEvent, allDayAt time.Duration) time.Duration {
	lead := time.Duration(e.RemindMinutes) * time.Minute
	if e.AllDay {
		lead -= allDayAt
	}
	return lead
}

// DueReminder returns the latest occurrence whose reminder time falls in (since, now] and that
// has not been reminded yet. All-day items remind at allDayAt on their day (or that many days before).
func DueReminder(e *store.ScheduleEvent, since, now time.Time, loc *time.Location, allDayAt time.Duration) (time.Time, bool) {
	if e.RemindMinutes < 0 {
		return time.Time{}, false
	}
	lead := reminderLead(e, allDayAt)
	starts := Starts(e, since.Add(lead).Add(time.Nanosecond), now.Add(lead).Add(time.Nanosecond), loc)
	for i := len(starts) - 1; i >= 0; i-- {
		s := starts[i]
		if e.RemindedAt == nil || s.After(*e.RemindedAt) {
			return s, true
		}
		break
	}
	return time.Time{}, false
}
