package schedule

import (
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
)

// ExternalItem is a dated item another module contributes to the calendar (e.g. project tasks and
// milestones). It is read-only here: the owning module edits it and records its reminders.
type ExternalItem struct {
	// ScheduleEvent carries the timing and reminder settings; ID must be unique across sources
	// (e.g. "task:<id>") and Repeat is always none.
	store.ScheduleEvent
	Source      string // task | milestone | market
	Ref         string // the item's ID in its own module
	ProjectName string
	Done        bool
	Link        *events.Link
	// owner indexes the source within Sources (set by Sources.CalendarItems).
	owner int
}

// ExternalSource is implemented by modules that put items on the calendar.
type ExternalSource interface {
	// CalendarItems returns the items overlapping [from, to).
	CalendarItems(from, to time.Time) ([]ExternalItem, error)
	// SetItemReminded records that the item's reminder for the occurrence at occ was delivered.
	SetItemReminded(it ExternalItem, occ time.Time) error
	// ProjectName resolves the project a plain event is attached to ("" when unknown).
	ProjectName(id string) string
}

// maxLead is the longest reminder lead time, so a reminder check must look this far ahead.
const maxLead = 31 * 24 * time.Hour

func (m *Module) externalOccurrences(from, to time.Time) []Occurrence {
	if m.External == nil {
		return nil
	}
	items, err := m.External.CalendarItems(from, to)
	if err != nil {
		return nil
	}
	out := make([]Occurrence, 0, len(items))
	for _, it := range items {
		o := Occurrence{
			ScheduleEvent: it.ScheduleEvent, Start: it.StartAt, End: it.EndAt,
			Source: it.Source, Ref: it.Ref, ProjectName: it.ProjectName, Done: it.Done,
		}
		if it.Source == "plugin" {
			o.Link = it.Link
		}
		out = append(out, o)
	}
	return out
}

// checkExternalReminders delivers due reminders of external items (not done ones).
func (m *Module) checkExternalReminders(since, now time.Time, allDayAt time.Duration) []dueReminder {
	if m.External == nil {
		return nil
	}
	var out []dueReminder
	items, err := m.External.CalendarItems(since.Add(-24*time.Hour), now.Add(maxLead))
	if err != nil {
		return nil
	}
	for i := range items {
		it := &items[i]
		if it.Done {
			continue
		}
		occ, ok := DueReminder(&it.ScheduleEvent, since, now, m.Loc, allDayAt)
		if !ok || createdAfterReminder(&it.ScheduleEvent, occ, now, allDayAt) {
			continue
		}
		if err := m.External.SetItemReminded(*it, occ); err != nil {
			continue
		}
		summary := "日程提醒：" + it.Title
		if it.ProjectName != "" {
			summary = it.ProjectName + " · " + it.Title
		}
		out = append(out, dueReminder{at: reminderTime(&it.ScheduleEvent, occ, allDayAt), ev: events.Event{
			Type:     events.TypeScheduleReminder,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  summary,
			Detail:   m.describe(&it.ScheduleEvent, occ, now),
			Link:     it.Link,
		}})
	}
	return out
}

// GatedSource wraps an ExternalSource with an owning module ID and an enabled predicate so
// schedule.Sources skips items and reminders from disabled modules.
type GatedSource struct {
	ModuleID string
	Enabled  func(moduleID string) bool
	Source   ExternalSource
}

func (g GatedSource) active() bool {
	return g.Source != nil && (g.Enabled == nil || g.ModuleID == "" || g.Enabled(g.ModuleID))
}

func (g GatedSource) CalendarItems(from, to time.Time) ([]ExternalItem, error) {
	if !g.active() {
		return nil, nil
	}
	return g.Source.CalendarItems(from, to)
}

func (g GatedSource) SetItemReminded(it ExternalItem, occ time.Time) error {
	if !g.active() {
		return nil
	}
	return g.Source.SetItemReminded(it, occ)
}

func (g GatedSource) ProjectName(id string) string {
	if !g.active() {
		return ""
	}
	return g.Source.ProjectName(id)
}

// Sources combines several external sources (项目 tasks, 行情 report dates, …) into one.
type Sources []ExternalSource

// CalendarItems merges the items of every source; a failing source is skipped unless all fail.
func (s Sources) CalendarItems(from, to time.Time) ([]ExternalItem, error) {
	var out []ExternalItem
	var firstErr error
	failed := 0
	for i, src := range s {
		items, err := src.CalendarItems(from, to)
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for j := range items {
			items[j].owner = i
		}
		out = append(out, items...)
	}
	if failed == len(s) && failed > 0 {
		return nil, firstErr
	}
	return out, nil
}

// SetItemReminded forwards to the source the item came from.
func (s Sources) SetItemReminded(it ExternalItem, occ time.Time) error {
	if it.owner < 0 || it.owner >= len(s) {
		return nil
	}
	return s[it.owner].SetItemReminded(it, occ)
}

// ProjectName asks each source in turn.
func (s Sources) ProjectName(id string) string {
	for _, src := range s {
		if n := src.ProjectName(id); n != "" {
			return n
		}
	}
	return ""
}
