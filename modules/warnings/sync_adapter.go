package warnings

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// WarningsAdapter syncs self-warnings ("warning") and their append-only timeline events ("warning_event").
// Computed fields (streak_days, relapse_count, derived status) and the local note reference index
// (warning_note_refs) are strictly excluded from export so second sync uploads 0 bytes.
type WarningsAdapter struct {
	st *Store
}

func NewWarningsAdapter(st *Store) *WarningsAdapter {
	return &WarningsAdapter{st: st}
}

func (a *WarningsAdapter) Module() string { return SyncModWarnings }

// warningPayload holds ONLY portable editable metadata (status/reflection/resolved_at are derived
// from warning_events replay so offline concurrent events always converge deterministically!).
type warningPayload struct {
	Text         string    `json:"text"`
	Detail       string    `json:"detail"`
	Level        string    `json:"level"`
	Scenes       []string  `json:"scenes"`
	SourceKind   string    `json:"source_kind"`
	SourceNoteID string    `json:"source_note_id,omitempty"`
	SortOrder    int       `json:"sort"`
	CreatedAt    time.Time `json:"created_at"`
}

type warningEventPayload struct {
	WarningID   string     `json:"warning_id"`
	Kind        string     `json:"kind"`
	Note        string     `json:"note,omitempty"`
	PausedUntil *time.Time `json:"paused_until,omitempty"`
	At          time.Time  `json:"at"`
}

func toWarningPayload(w Warning) warningPayload {
	scenes := append([]string(nil), w.Scenes...)
	if scenes == nil {
		scenes = []string{}
	}
	sort.Strings(scenes)
	return warningPayload{
		Text:         w.Text,
		Detail:       w.Detail,
		Level:        w.Level,
		Scenes:       scenes,
		SourceKind:   w.SourceKind,
		SourceNoteID: w.SourceNoteID,
		SortOrder:    w.SortOrder,
		CreatedAt:    w.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toWarningEventPayload(ev WarningEvent) warningEventPayload {
	var pu *time.Time
	if ev.PausedUntil != nil && !ev.PausedUntil.IsZero() {
		t := ev.PausedUntil.UTC().Truncate(time.Second)
		pu = &t
	}
	return warningEventPayload{
		WarningID:   ev.WarningID,
		Kind:        ev.Kind,
		Note:        ev.Note,
		PausedUntil: pu,
		At:          ev.At.UTC().Truncate(time.Second),
	}
}

func (a *WarningsAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	warnings, err := a.st.ListAllWarningsForSync()
	if err != nil {
		return nil, err
	}
	evs, err := a.st.ListAllWarningEventsForSync()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(warnings)+len(evs))
	for _, w := range warnings {
		p := toWarningPayload(w)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "warning", EntityID: w.ID, Hash: h, Payload: raw})
	}
	for _, ev := range evs {
		p := toWarningEventPayload(ev)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "warning_event", EntityID: ev.ID, Hash: h, Payload: raw})
	}
	return out, nil
}

func (a *WarningsAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "warning":
		w, err := a.st.GetWarningRawForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toWarningPayload(*w)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "warning", EntityID: w.ID, Hash: h, Payload: raw}, nil
	case "warning_event":
		ev, err := a.st.GetWarningEventForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toWarningEventPayload(*ev)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "warning_event", EntityID: ev.ID, Hash: h, Payload: raw}, nil
	default:
		return nil, nil
	}
}

func (a *WarningsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "warning_event" {
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteWarningEvent(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p warningEventPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		// Append-only events are immutable once created -> idempotent upsert!
		if existing, err := a.st.GetWarningEventForSync(rec.EntityID); err == nil && existing != nil {
			curH, _ := syncer.CanonicalHash(toWarningEventPayload(*existing))
			if curH == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertWarningEvent(WarningEvent{
			ID: rec.EntityID, WarningID: p.WarningID, Kind: p.Kind, Note: p.Note, PausedUntil: p.PausedUntil, At: p.At,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType != "warning" {
		return syncer.ApplyResult{}, nil
	}

	var remote warningPayload
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModWarnings, EntityType: "warning", Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			local, err := a.st.GetWarningRawForSync(rec.EntityID)
			if errors.Is(err, ErrNotFound) {
				return false, "", nil, "", nil
			}
			if err != nil {
				return false, "", nil, "", err
			}
			lp := toWarningPayload(*local)
			raw, h := syncer.MarshalAndHash(lp)
			return true, h, raw, lp.Text, nil
		},
		RemoteLabel: func() string { return remote.Text },
		ApplyRemote: func() (bool, error) {
			w := Warning{
				ID: rec.EntityID, Text: remote.Text, Detail: remote.Detail, Level: remote.Level,
				Scenes: remote.Scenes, SourceKind: remote.SourceKind, SourceNoteID: remote.SourceNoteID,
				SortOrder: remote.SortOrder, CreatedAt: remote.CreatedAt, UpdatedAt: syncer.RecordTime(rec),
			}
			if evs, _ := a.st.ListWarningEvents(rec.EntityID); len(evs) > 0 {
				ReplayWarningState(&w, evs, time.Now())
			}
			err := a.st.SyncUpsertWarning(w)
			return err == nil, err
		},
		DeleteLocal: func() error { return a.st.SyncDeleteWarning(rec.EntityID) },
	})
}

func (a *WarningsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if entityType != "warning" {
		return nil
	}
	if deleted {
		if err := a.st.SyncDeleteWarning(entityID); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModWarnings, "warning", entityID, true)
		return nil
	}
	var p warningPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	w := Warning{
		ID: entityID, Text: p.Text, Detail: p.Detail, Level: p.Level,
		Scenes: p.Scenes, SourceKind: p.SourceKind, SourceNoteID: p.SourceNoteID,
		SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
	}
	if evs, _ := a.st.ListWarningEvents(entityID); len(evs) > 0 {
		ReplayWarningState(&w, evs, time.Now())
	}
	if err := a.st.SyncUpsertWarning(w); err != nil {
		return err
	}
	a.st.RecordSyncChange(SyncModWarnings, "warning", entityID, false)
	return nil
}

func (a *WarningsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	// Clear existing events & warnings so post-snapshot relapses/resolutions cannot corrupt replayed state.
	if evs, err := a.st.ListAllWarningEventsForSync(); err == nil {
		for _, ev := range evs {
			_ = a.st.SyncDeleteWarningEvent(ev.ID)
		}
	}
	if ws, err := a.st.ListAllWarningsForSync(); err == nil {
		for _, w := range ws {
			_ = a.st.SyncDeleteWarning(w.ID)
		}
	}
	// Restore warnings first, then events so ReplayWarningState always runs with parent present.
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "warning" {
			continue
		}
		var p warningPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertWarning(Warning{
			ID: rec.EntityID, Text: p.Text, Detail: p.Detail, Level: p.Level,
			Scenes: p.Scenes, SourceKind: p.SourceKind, SourceNoteID: p.SourceNoteID,
			SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "warning_event" {
			continue
		}
		var p warningEventPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertWarningEvent(WarningEvent{
			ID: rec.EntityID, WarningID: p.WarningID, Kind: p.Kind, Note: p.Note, PausedUntil: p.PausedUntil, At: p.At,
		}); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}
	return res, nil
}
