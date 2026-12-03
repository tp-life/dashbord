package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// MarketAdapter syncs market_watchlist, market_note_links, market_alerts, and MarketSettings.
// In-memory quote/kline caches are never synced.
type MarketAdapter struct {
	st *store.Store
}

func NewMarketAdapter(st *store.Store) *MarketAdapter {
	return &MarketAdapter{st: st}
}

func (a *MarketAdapter) Module() string { return store.SyncModMarket }

type marketWatchPayload struct {
	Ref       string    `json:"ref"`
	Board     string    `json:"board"`
	Name      string    `json:"name"`
	Group     string    `json:"group"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

type marketAlertPayload struct {
	Ref            string     `json:"ref"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Value          float64    `json:"value"`
	Note           string     `json:"note"`
	Enabled        bool       `json:"enabled"`
	TriggeredAt    *time.Time `json:"triggered_at,omitempty"`
	TriggeredPrice float64    `json:"triggered_price,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (a *MarketAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	watches, err := a.st.ListMarketWatch("")
	if err != nil {
		return nil, err
	}
	for _, w := range watches {
		p := marketWatchPayload{
			Ref: w.Ref, Board: w.Board, Name: w.Name, Group: w.Group,
			SortOrder: w.SortOrder, CreatedAt: w.CreatedAt.UTC().Truncate(time.Second),
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "watch", EntityID: w.Ref, Hash: h, Payload: raw})
	}

	links, err := a.st.ListAllMarketNoteLinks()
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		l.CreatedAt = l.CreatedAt.UTC().Truncate(time.Second)
		raw, _ := json.Marshal(l)
		h, _ := syncer.CanonicalHash(l)
		out = append(out, syncer.ChangeRecord{EntityType: "note_link", EntityID: l.Ref + "|" + l.NoteID, Hash: h, Payload: raw})
	}

	alerts, err := a.st.ListMarketAlerts("")
	if err != nil {
		return nil, err
	}
	for _, al := range alerts {
		var trig *time.Time
		if al.TriggeredAt != nil {
			t := al.TriggeredAt.UTC().Truncate(time.Second)
			trig = &t
		}
		p := marketAlertPayload{
			Ref: al.Ref, Name: al.Name, Kind: al.Kind, Value: al.Value, Note: al.Note,
			Enabled: al.Enabled, TriggeredAt: trig, TriggeredPrice: al.TriggeredPrice,
			CreatedAt: al.CreatedAt.UTC().Truncate(time.Second),
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "alert", EntityID: al.ID, Hash: h, Payload: raw})
	}

	if cfg, err := a.st.GetMarketSettings(); err == nil {
		raw, _ := json.Marshal(cfg)
		h, _ := syncer.CanonicalHash(cfg)
		out = append(out, syncer.ChangeRecord{EntityType: "settings", EntityID: "market", Hash: h, Payload: raw})
	}
	return out, nil
}

func (a *MarketAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	all, err := a.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].EntityType == entityType && all[i].EntityID == entityID {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (a *MarketAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)

	switch rec.EntityType {
	case "settings":
		if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var cfg store.MarketSettings
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		if err := a.st.SyncSaveMarketSettings(cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "watch":
		if rec.Deleted {
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteMarketWatch(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p marketWatchPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if err := a.st.SyncUpsertMarketWatch(store.MarketWatch{
			Ref: p.Ref, Board: p.Board, Name: p.Name, Group: p.Group, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "note_link":
		ref, noteID, ok := strings.Cut(rec.EntityID, "|")
		if !ok {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if rec.Deleted {
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteMarketNoteLink(ref, noteID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var l store.MarketNoteLink
		_ = json.Unmarshal(rec.Payload, &l)
		if err := a.st.SyncUpsertMarketNoteLink(ref, noteID, l.CreatedAt); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "alert":
		if rec.Deleted {
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteMarketAlert(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p marketAlertPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		// Monotonic triggered preference: if local already triggered and remote is still armed with older/concurrent HLC, keep triggered!
		if localAl, err := a.st.GetMarketAlert(rec.EntityID); err == nil {
			if localAl.TriggeredAt != nil && p.TriggeredAt == nil && localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		if err := a.st.SyncUpsertMarketAlert(store.MarketAlert{
			ID: rec.EntityID, Ref: p.Ref, Name: p.Name, Kind: p.Kind, Value: p.Value, Note: p.Note,
			Enabled: p.Enabled, TriggeredAt: p.TriggeredAt, TriggeredPrice: p.TriggeredPrice, CreatedAt: p.CreatedAt,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *MarketAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "settings":
			var cfg store.MarketSettings
			if json.Unmarshal(rec.Payload, &cfg) == nil {
				_ = a.st.SyncSaveMarketSettings(cfg)
				res.Restored++
			}
		case "watch":
			var p marketWatchPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_ = a.st.SyncUpsertMarketWatch(store.MarketWatch{
					Ref: p.Ref, Board: p.Board, Name: p.Name, Group: p.Group, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
				})
				res.Restored++
			}
		case "note_link":
			var l store.MarketNoteLink
			if json.Unmarshal(rec.Payload, &l) == nil {
				_ = a.st.SyncUpsertMarketNoteLink(l.Ref, l.NoteID, l.CreatedAt)
				res.Restored++
			}
		case "alert":
			var p marketAlertPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_ = a.st.SyncUpsertMarketAlert(store.MarketAlert{
					ID: rec.EntityID, Ref: p.Ref, Name: p.Name, Kind: p.Kind, Value: p.Value, Note: p.Note,
					Enabled: p.Enabled, TriggeredAt: p.TriggeredAt, TriggeredPrice: p.TriggeredPrice, CreatedAt: p.CreatedAt,
				})
				res.Restored++
			}
		}
	}
	return res, nil
}
