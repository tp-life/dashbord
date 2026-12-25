package schedule

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Repeat rules of a schedule event or todo.
const (
	RepeatNone     = "none"
	RepeatDaily    = "daily"
	RepeatWeekdays = "weekdays" // Monday to Friday
	RepeatWorkdays = "workdays" // legal workdays of China: holidays off, make-up days on
	RepeatWeekly   = "weekly"
	RepeatMonthly  = "monthly"
	RepeatYearly   = "yearly"
)

var validRepeat = map[string]bool{
	RepeatNone:     true,
	RepeatDaily:    true,
	RepeatWeekdays: true,
	RepeatWorkdays: true,
	RepeatWeekly:   true,
	RepeatMonthly:  true,
	RepeatYearly:   true,
}

// NoReminder disables the reminder of an event or todo.
const NoReminder = -1

// MaxRepeatInterval bounds "every N days / weeks / months / years".
const MaxRepeatInterval = 99

// RepeatRule is the cycle of a repeating event or todo.
type RepeatRule struct {
	Repeat    string
	Interval  int   // every N units; 0 and 1 both mean every unit
	Days      []int // weekly only: ISO weekdays (1 = Monday … 7 = Sunday); empty = the start's weekday
	AnchorDay int   // original day of month of a monthly/yearly todo (0 = the due date's own day)
}

// Step is the effective interval.
func (r RepeatRule) Step() int {
	if r.Interval < 1 || r.Repeat == RepeatWeekdays || r.Repeat == RepeatWorkdays {
		return 1
	}
	return r.Interval
}

// ISOWeekday numbers weekdays 1 (Monday) to 7 (Sunday).
func ISOWeekday(t time.Time) int { return (int(t.Weekday())+6)%7 + 1 }

// WeekdayStep returns the day n days after s0 and whether a weekly rule with selected weekdays
// occurs on it. Weeks start on Monday and are counted from the week of s0.
func (r RepeatRule) WeekdayStep(s0 time.Time, n int) (time.Time, bool) {
	t := s0.AddDate(0, 0, n)
	if ((ISOWeekday(s0)-1+n)/7)%r.Step() != 0 {
		return t, false
	}
	wd := ISOWeekday(t)
	for _, d := range r.Days {
		if d == wd {
			return t, true
		}
	}
	return t, false
}

func normalizeRepeat(repeat string, interval *int, days *[]int) error {
	if *interval < 0 || *interval > MaxRepeatInterval {
		return errors.New("重复间隔应在 1 到 99 之间")
	}
	if *interval == 0 || repeat == RepeatNone || repeat == RepeatWeekdays || repeat == RepeatWorkdays {
		*interval = 1
	}
	if repeat != RepeatWeekly {
		*days = []int{}
		return nil
	}
	seen := map[int]bool{}
	out := []int{}
	for _, d := range *days {
		if d < 1 || d > 7 {
			return errors.New("重复的星期无效")
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Ints(out)
	*days = out
	return nil
}

func formatRepeatDays(days []int) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = strconv.Itoa(d)
	}
	return strings.Join(parts, ",")
}

func parseRepeatDays(s string) []int {
	out := []int{}
	for _, p := range strings.Split(s, ",") {
		if d, err := strconv.Atoi(p); err == nil && d >= 1 && d <= 7 {
			out = append(out, d)
		}
	}
	return out
}

// SortedUniqueStrings normalizes and sorts unique non-empty trimmed strings.
func SortedUniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func normalizeExDates(in []string) []string {
	out := []string{}
	for _, d := range SortedUniqueStrings(in) {
		if _, err := time.Parse(time.DateOnly, d); err == nil {
			out = append(out, d)
		}
	}
	return out
}

func marshalExDates(in []string) string {
	b, _ := json.Marshal(normalizeExDates(in))
	return string(b)
}

func parseExDates(raw string) []string {
	var out []string
	_ = json.Unmarshal([]byte(raw), &out)
	return normalizeExDates(out)
}
