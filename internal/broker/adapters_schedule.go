package broker

import (
	"context"
	"errors"
	"time"
)

type ScheduleRangeRequest struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type ScheduleItemDTO struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	AllDay bool      `json:"all_day"`
	Source string    `json:"source,omitempty"`
}

type ScheduleEventLookupResult struct {
	Item  ScheduleItemDTO `json:"item"`
	Found bool            `json:"found"`
}

type ProjectSummaryItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	GithubRepo string `json:"github_repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Dirty      bool   `json:"dirty"`
	Archived   bool   `json:"archived,omitempty"`
}

// ScheduleCalendarAdapter routes cross-module calendar lookups (`notes` -> `schedule`) through
// CapabilityBroker (`schedule.occurrences.v1`, `schedule.next_occurrence.v1`) so disabling `schedule`
// degrades cleanly via Gate 1 without holding a direct `*schedule.Module` struct pointer.
type ScheduleCalendarAdapter struct {
	Broker   *Broker
	CallerID string
	LocFn    func() *time.Location
}

func (b *Broker) ScheduleCalendarFor(callerID string, locFn func() *time.Location) *ScheduleCalendarAdapter {
	b.DeclareConsumer(callerID, "schedule.occurrences.v1")
	b.DeclareConsumer(callerID, "schedule.next_occurrence.v1")
	return &ScheduleCalendarAdapter{Broker: b, CallerID: callerID, LocFn: locFn}
}

func (a *ScheduleCalendarAdapter) Range(from, to time.Time) ([]ScheduleItemDTO, error) {
	if a == nil || a.Broker == nil {
		return nil, nil
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "schedule.occurrences.v1", ScheduleRangeRequest{
		From: from,
		To:   to,
	})
	if errors.Is(err, ErrCapabilityUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, _ := res.([]ScheduleItemDTO)
	return items, nil
}

func (a *ScheduleCalendarAdapter) Event(id string) (ScheduleItemDTO, bool) {
	if a == nil || a.Broker == nil {
		return ScheduleItemDTO{}, false
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "schedule.next_occurrence.v1", id)
	if err != nil {
		return ScheduleItemDTO{}, false
	}
	out, ok := res.(ScheduleEventLookupResult)
	if !ok || !out.Found {
		return ScheduleItemDTO{}, false
	}
	return out.Item, true
}

func (a *ScheduleCalendarAdapter) Location() *time.Location {
	if a != nil && a.LocFn != nil {
		if loc := a.LocFn(); loc != nil {
			return loc
		}
	}
	return time.Local
}
