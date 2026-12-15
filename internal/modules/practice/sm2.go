package practice

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// ReviewEvent is a minimal timestamped review/attempt event for SM-2 replay.
type ReviewEvent struct {
	ID    string
	At    time.Time
	Grade string // again | hard | good | easy
}

// ScheduleState is the deterministic SM-2 spaced repetition state computed purely by replay.
type ScheduleState struct {
	Reps       int        `json:"reps"`
	Lapses     int        `json:"lapses"`
	Interval   float64    `json:"interval_days"`
	Ease       float64    `json:"ease"`
	LastAt     *time.Time `json:"last_at,omitempty"`
	DueAt      *time.Time `json:"due_at,omitempty"`
	LastGrade  string     `json:"last_grade,omitempty"`
	TotalCount int        `json:"total_count"`
}

// ReplaySM2 computes SM-2 state deterministically from an unordered slice of review events.
// Events are sorted by (At UTC, ID) so two devices merging offline reviews always converge.
func ReplaySM2(events []ReviewEvent) ScheduleState {
	st := ScheduleState{
		Ease: 2.5,
	}
	if len(events) == 0 {
		return st
	}
	sorted := make([]ReviewEvent, len(events))
	copy(sorted, events)
	sort.Slice(sorted, func(i, j int) bool {
		ti, tj := sorted[i].At.UTC(), sorted[j].At.UTC()
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return sorted[i].ID < sorted[j].ID
	})

	for _, ev := range sorted {
		st.TotalCount++
		grade := NormalizeGrade(ev.Grade)
		st.LastGrade = grade
		at := ev.At.UTC()
		st.LastAt = &at

		switch grade {
		case "again":
			st.Reps = 0
			st.Lapses++
			st.Interval = 1
			st.Ease = math.Max(1.3, st.Ease-0.2)
		case "hard":
			if st.Reps == 0 {
				st.Interval = 1
			} else {
				st.Interval = math.Max(1, math.Round(st.Interval*1.2))
			}
			st.Reps++
			st.Ease = math.Max(1.3, st.Ease-0.15)
		case "easy":
			if st.Reps == 0 {
				st.Interval = 4
			} else if st.Reps == 1 {
				st.Interval = math.Max(4, math.Round(6*1.3))
			} else {
				st.Interval = math.Max(st.Interval+1, math.Round(st.Interval*st.Ease*1.3))
			}
			st.Reps++
			st.Ease = st.Ease + 0.15
		default: // "good"
			if st.Reps == 0 {
				st.Interval = 1
			} else if st.Reps == 1 {
				st.Interval = 6
			} else {
				st.Interval = math.Max(st.Interval+1, math.Round(st.Interval*st.Ease))
			}
			st.Reps++
		}
		due := at.Add(time.Duration(st.Interval*24) * time.Hour)
		st.DueAt = &due
	}
	st.Ease = math.Round(st.Ease*100) / 100
	return st
}

// NormalizeGrade maps arbitrary input into one of again|hard|good|easy.
func NormalizeGrade(g string) string {
	switch g {
	case "again", "hard", "good", "easy":
		return g
	default:
		return "good"
	}
}

// EnforceGradeCap caps self-evaluation when hints or reference answers were used,
// preventing false mastery.
func EnforceGradeCap(grade string, hintsUsed int, usedAnswer bool) string {
	g := NormalizeGrade(grade)
	if usedAnswer {
		return "again"
	}
	if hintsUsed > 0 && (g == "easy" || g == "good") {
		return "hard"
	}
	return g
}

// calendarDay numbers the calendar day of t in loc, so two days can be compared and subtracted.
func calendarDay(t time.Time, loc *time.Location) int {
	y, m, d := t.In(loc).Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// IsDue reports whether the item is due on now's calendar day (in now's location) or earlier.
// Intervals are whole days, so a card reviewed late last night is already due this morning.
func (s ScheduleState) IsDue(now time.Time) bool {
	return s.DueAt != nil && calendarDay(*s.DueAt, now.Location()) <= calendarDay(now, now.Location())
}

// OverdueDays returns whole calendar days overdue (0 if due today or not yet due).
func (s ScheduleState) OverdueDays(now time.Time) int {
	if s.DueAt == nil {
		return 0
	}
	return max(0, calendarDay(now, now.Location())-calendarDay(*s.DueAt, now.Location()))
}

var clozeIndexRe = regexp.MustCompile(`\{\{c(\d+)::`)

// ParseClozeIndices extracts sorted unique cloze indices ({{c1::...}}, {{c2::...}}) from text.
// Returns [1] if no explicit cloze markers are found on a cloze card.
func ParseClozeIndices(text string) []int {
	matches := clozeIndexRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return []int{1}
	}
	seen := map[int]bool{}
	var out []int
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err == nil && n > 0 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	if len(out) == 0 {
		return []int{1}
	}
	return out
}
