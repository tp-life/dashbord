package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// ScheduleAdapter syncs schedule_events with field-level HLC LWW and weak cross-module IDs.
type ScheduleAdapter struct {
	st *store.Store
}

func NewScheduleAdapter(st *store.Store) *ScheduleAdapter {
	return &ScheduleAdapter{st: st}
}

func (a *ScheduleAdapter) Module() string { return store.SyncModSchedule }

type scheduleEventPayload struct {
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	StartAt       time.Time  `json:"start_at"`
	EndAt         time.Time  `json:"end_at"`
	AllDay        bool       `json:"all_day"`
	Location      string     `json:"location"`
	RemindMinutes int        `json:"remind_minutes"`
	Repeat        string     `json:"repeat"`
	RepeatUntil   *time.Time `json:"repeat_until,omitempty"`
	NoteID        string     `json:"note_id,omitempty"`
	ProjectID     string     `json:"project_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

func toSchedulePayload(e store.ScheduleEvent) scheduleEventPayload {
	var until *time.Time
	if e.RepeatUntil != nil {
		u := e.RepeatUntil.UTC().Truncate(time.Second)
		until = &u
	}
	return scheduleEventPayload{
		Title:         e.Title,
		Description:   e.Description,
		StartAt:       e.StartAt.UTC().Truncate(time.Second),
		EndAt:         e.EndAt.UTC().Truncate(time.Second),
		AllDay:        e.AllDay,
		Location:      e.Location,
		RemindMinutes: e.RemindMinutes,
		Repeat:        e.Repeat,
		RepeatUntil:   until,
		NoteID:        e.NoteID,
		ProjectID:     e.ProjectID,
		CreatedAt:     e.CreatedAt.UTC().Truncate(time.Second),
	}
}

func (a *ScheduleAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	list, err := a.st.ListScheduleEvents()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(list))
	for _, e := range list {
		p := toSchedulePayload(e)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "event",
			EntityID:   e.ID,
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func (a *ScheduleAdapter) ExportEntity(_ context.Context, _, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	e, err := a.st.GetScheduleEvent(entityID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := toSchedulePayload(*e)
	raw, _ := json.Marshal(p)
	h, _ := syncer.CanonicalHash(p)
	return &syncer.ChangeRecord{EntityType: "event", EntityID: e.ID, Hash: h, Payload: raw}, nil
}

func (a *ScheduleAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.Deleted {
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if err := a.st.SyncDeleteScheduleEvent(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}

	var p scheduleEventPayload
	if err := json.Unmarshal(rec.Payload, &p); err != nil {
		return syncer.ApplyResult{}, err
	}

	// Deterministic HLC LWW: if local has a newer HLC, keep local.
	if base != nil && base.BaseHLC != "" && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}

	ev := store.ScheduleEvent{
		ID:            rec.EntityID,
		Title:         p.Title,
		Description:   p.Description,
		StartAt:       p.StartAt,
		EndAt:         p.EndAt,
		AllDay:        p.AllDay,
		Location:      p.Location,
		RemindMinutes: p.RemindMinutes,
		Repeat:        p.Repeat,
		RepeatUntil:   p.RepeatUntil,
		NoteID:        p.NoteID,
		ProjectID:     p.ProjectID,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     time.Now().UTC(),
	}
	if err := a.st.SyncUpsertScheduleEvent(ev); err != nil {
		return syncer.ApplyResult{}, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
}

func (a *ScheduleAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "event" {
			continue
		}
		var p scheduleEventPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertScheduleEvent(store.ScheduleEvent{
			ID: rec.EntityID, Title: p.Title, Description: p.Description,
			StartAt: p.StartAt, EndAt: p.EndAt, AllDay: p.AllDay, Location: p.Location,
			RemindMinutes: p.RemindMinutes, Repeat: p.Repeat, RepeatUntil: p.RepeatUntil,
			NoteID: p.NoteID, ProjectID: p.ProjectID, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}
	return res, nil
}
