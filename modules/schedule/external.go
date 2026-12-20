package schedule

import (
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
)

// ExternalItem is a dated item another module contributes to the calendar.
type ExternalItem struct {
	ScheduleEvent
	Source      string // task | milestone | market | plugin
	Ref         string
	ProjectName string
	Done        bool
	Link        *events.Link
	owner       int
}

// ExternalSource is implemented by external adapters or Broker-backed calendar item providers.
type ExternalSource interface {
	CalendarItems(from, to time.Time) ([]ExternalItem, error)
	SetItemReminded(it ExternalItem, occ time.Time) error
	ProjectName(id string) string
}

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
			ScheduleEvent: it.ScheduleEvent,
			Start:         it.StartAt,
			End:           it.EndAt,
			Source:        it.Source,
			Ref:           it.Ref,
			ProjectName:   it.ProjectName,
			Done:          it.Done,
		}
		if it.Source == "plugin" {
			o.Link = it.Link
		}
		out = append(out, o)
	}
	return out
}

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
		out = append(out, dueReminder{
			at: reminderTime(&it.ScheduleEvent, occ, allDayAt),
			ev: events.Event{
				Type:     EventTypeScheduleReminder,
				Source:   m.ID(),
				Severity: events.SeverityInfo,
				Summary:  summary,
				Detail:   m.describe(&it.ScheduleEvent, occ, now),
				Link:     it.Link,
				Persist:  true,
			},
		})
	}
	return out
}

// GatedSource wraps an ExternalSource with an owning module ID and an enabled predicate.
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

// Sources combines multiple ExternalSources into one.
type Sources []ExternalSource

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

func (s Sources) SetItemReminded(it ExternalItem, occ time.Time) error {
	if it.owner < 0 || it.owner >= len(s) {
		return nil
	}
	return s[it.owner].SetItemReminded(it, occ)
}

func (s Sources) ProjectName(id string) string {
	for _, src := range s {
		if n := src.ProjectName(id); n != "" {
			return n
		}
	}
	return ""
}
