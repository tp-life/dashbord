package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// WarningsAdapter syncs self-warnings ("warning") and their append-only timeline events ("warning_event").
// Computed fields (streak_days, relapse_count, derived status) and the local note reference index
// (warning_note_refs) are strictly excluded from export so second sync uploads 0 bytes.
type WarningsAdapter struct {
	st *store.Store
}

func NewWarningsAdapter(st *store.Store) *WarningsAdapter {
	return &WarningsAdapter{st: st}
}

func (a *WarningsAdapter) Module() string { return store.SyncModWarnings }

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

func toWarningPayload(w store.Warning) warningPayload {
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

func toWarningEventPayload(ev store.WarningEvent) warningEventPayload {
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
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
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

func (a *WarningsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "warning_event" {
		if rec.Deleted {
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
		if err := a.st.SyncUpsertWarningEvent(store.WarningEvent{
			ID: rec.EntityID, WarningID: p.WarningID, Kind: p.Kind, Note: p.Note, PausedUntil: p.PausedUntil, At: p.At,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType != "warning" {
		return syncer.ApplyResult{}, nil
	}

	if rec.Deleted {
		if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if err := a.st.SyncDeleteWarning(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	var remote warningPayload
	if err := json.Unmarshal(rec.Payload, &remote); err != nil {
		return syncer.ApplyResult{}, err
	}
	local, err := a.st.GetWarningRawForSync(rec.EntityID)
	if errors.Is(err, store.ErrNotFound) {
		local = nil
	} else if err != nil {
		return syncer.ApplyResult{}, err
	}

	if local == nil {
		w := store.Warning{
			ID: rec.EntityID, Text: remote.Text, Detail: remote.Detail, Level: remote.Level,
			Scenes: remote.Scenes, SourceKind: remote.SourceKind, SourceNoteID: remote.SourceNoteID,
			SortOrder: remote.SortOrder, CreatedAt: remote.CreatedAt, UpdatedAt: time.Now().UTC(),
		}
		if evs, _ := a.st.ListWarningEvents(rec.EntityID); len(evs) > 0 {
			store.ReplayWarningState(&w, evs, time.Now())
		}
		if err := a.st.SyncUpsertWarning(w); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	localP := toWarningPayload(*local)
	localHash, _ := syncer.CanonicalHash(localP)
	if localHash == rec.Hash {
		bestHLC := rec.HLC
		if base != nil && syncer.CompareHLC(base.BaseHLC, bestHLC) > 0 {
			bestHLC = base.BaseHLC
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: bestHLC}, nil
	}

	// Guard against blindly clobbering newer unpushed local edits (AGENTS.md 1.2-5).
	if base != nil && base.LocalDirty && !local.UpdatedAt.IsZero() && !rec.At.IsZero() && local.UpdatedAt.After(rec.At) {
		return syncer.ApplyResult{Applied: false}, nil
	}
	if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}

	merged := *local
	merged.Text = remote.Text
	merged.Detail = remote.Detail
	merged.Level = remote.Level
	merged.Scenes = remote.Scenes
	merged.SourceKind = remote.SourceKind
	merged.SourceNoteID = remote.SourceNoteID
	merged.SortOrder = remote.SortOrder
	merged.CreatedAt = remote.CreatedAt
	merged.UpdatedAt = time.Now().UTC()
	if evs, _ := a.st.ListWarningEvents(rec.EntityID); len(evs) > 0 {
		store.ReplayWarningState(&merged, evs, time.Now())
	}
	if err := a.st.SyncUpsertWarning(merged); err != nil {
		return syncer.ApplyResult{}, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
}

func (a *WarningsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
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
		if err := a.st.SyncUpsertWarning(store.Warning{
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
		if err := a.st.SyncUpsertWarningEvent(store.WarningEvent{
			ID: rec.EntityID, WarningID: p.WarningID, Kind: p.Kind, Note: p.Note, PausedUntil: p.PausedUntil, At: p.At,
		}); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}
	return res, nil
}
