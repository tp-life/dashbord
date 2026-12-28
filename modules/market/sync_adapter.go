package market

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// MarketAdapter syncs market_watchlist, market_note_links, market_alerts, and MarketSettings.
// In-memory quote/kline caches are never synced.
type MarketAdapter struct {
	st *Store
}

func NewMarketAdapter(st *Store) *MarketAdapter {
	return &MarketAdapter{st: st}
}

func (a *MarketAdapter) Module() string { return SyncModMarket }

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
	CooldownMin    int        `json:"cooldown_min,omitempty"`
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
			Enabled: al.Enabled, CooldownMin: al.CooldownMin, TriggeredAt: trig, TriggeredPrice: al.TriggeredPrice,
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

func (a *MarketAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "settings":
		var cfg MarketSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModMarket, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetMarketSettings()
				if err != nil {
					return false, "", nil, "行情设置", nil
				}
				raw, h := syncer.MarshalAndHash(cur)
				return true, h, raw, "行情设置", nil
			},
			RemoteLabel: func() string { return "行情设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveMarketSettings(cfg)
				return err == nil, err
			},
		})

	case "watch":
		var p marketWatchPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModMarket, EntityType: "watch", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				list, err := a.st.ListMarketWatch("")
				if err != nil {
					return false, "", nil, "", err
				}
				for _, w := range list {
					if w.Ref == rec.EntityID {
						lp := marketWatchPayload{
							Ref: w.Ref, Board: w.Board, Name: w.Name, Group: w.Group,
							SortOrder: w.SortOrder, CreatedAt: w.CreatedAt.UTC().Truncate(time.Second),
						}
						raw, h := syncer.MarshalAndHash(lp)
						lbl := w.Name
						if lbl == "" {
							lbl = w.Ref
						}
						return true, h, raw, lbl, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string {
				if p.Name != "" {
					return p.Name
				}
				return p.Ref
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertMarketWatch(MarketWatch{
					Ref: p.Ref, Board: p.Board, Name: p.Name, Group: p.Group, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteMarketWatch(rec.EntityID) },
		})

	case "note_link":
		ref, noteID, ok := strings.Cut(rec.EntityID, "|")
		if !ok {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var l MarketNoteLink
		if !rec.Deleted {
			_ = json.Unmarshal(rec.Payload, &l)
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModMarket, EntityType: "note_link", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				links, err := a.st.ListAllMarketNoteLinks()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, cur := range links {
					if cur.Ref == ref && cur.NoteID == noteID {
						cur.CreatedAt = cur.CreatedAt.UTC().Truncate(time.Second)
						raw, h := syncer.MarshalAndHash(cur)
						return true, h, raw, ref, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return ref },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertMarketNoteLink(ref, noteID, l.CreatedAt)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteMarketNoteLink(ref, noteID) },
		})

	case "alert":
		var p marketAlertPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		// Preserve monotonic triggered preference when remote is still armed while local already triggered.
		if !rec.Deleted {
			if localAl, err := a.st.GetMarketAlert(rec.EntityID); err == nil && localAl != nil {
				localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
				if localAl.TriggeredAt != nil && p.TriggeredAt == nil && localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
					return syncer.ApplyResult{Applied: false}, nil
				}
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModMarket, EntityType: "alert", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				al, err := a.st.GetMarketAlert(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				var trig *time.Time
				if al.TriggeredAt != nil {
					t := al.TriggeredAt.UTC().Truncate(time.Second)
					trig = &t
				}
				lp := marketAlertPayload{
					Ref: al.Ref, Name: al.Name, Kind: al.Kind, Value: al.Value, Note: al.Note,
					Enabled: al.Enabled, CooldownMin: al.CooldownMin, TriggeredAt: trig, TriggeredPrice: al.TriggeredPrice,
					CreatedAt: al.CreatedAt.UTC().Truncate(time.Second),
				}
				raw, h := syncer.MarshalAndHash(lp)
				lbl := al.Name
				if lbl == "" {
					lbl = al.Ref
				}
				return true, h, raw, lbl, nil
			},
			RemoteLabel: func() string {
				if p.Name != "" {
					return p.Name
				}
				return p.Ref
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertMarketAlert(MarketAlert{
					ID: rec.EntityID, Ref: p.Ref, Name: p.Name, Kind: p.Kind, Value: p.Value, Note: p.Note,
					Enabled: p.Enabled, CooldownMin: p.CooldownMin, TriggeredAt: p.TriggeredAt, TriggeredPrice: p.TriggeredPrice, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteMarketAlert(rec.EntityID) },
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *MarketAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "settings":
		var cfg MarketSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveMarketSettings(cfg); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModMarket, "settings", "market", false)
		return nil
	case "watch":
		if deleted {
			_ = a.st.SyncDeleteMarketWatch(entityID)
			a.st.RecordSyncChange(SyncModMarket, "watch", entityID, true)
			return nil
		}
		var p marketWatchPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertMarketWatch(MarketWatch{
			Ref: p.Ref, Board: p.Board, Name: p.Name, Group: p.Group, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModMarket, "watch", entityID, false)
		return nil
	case "note_link":
		ref, noteID, ok := strings.Cut(entityID, "|")
		if !ok {
			return nil
		}
		if deleted {
			_ = a.st.SyncDeleteMarketNoteLink(ref, noteID)
			a.st.RecordSyncChange(SyncModMarket, "note_link", entityID, true)
			return nil
		}
		var l MarketNoteLink
		_ = json.Unmarshal(payload, &l)
		if err := a.st.SyncUpsertMarketNoteLink(ref, noteID, l.CreatedAt); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModMarket, "note_link", entityID, false)
		return nil
	case "alert":
		if deleted {
			_ = a.st.SyncDeleteMarketAlert(entityID)
			a.st.RecordSyncChange(SyncModMarket, "alert", entityID, true)
			return nil
		}
		var p marketAlertPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertMarketAlert(MarketAlert{
			ID: entityID, Ref: p.Ref, Name: p.Name, Kind: p.Kind, Value: p.Value, Note: p.Note,
			Enabled: p.Enabled, CooldownMin: p.CooldownMin, TriggeredAt: p.TriggeredAt, TriggeredPrice: p.TriggeredPrice, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModMarket, "alert", entityID, false)
		return nil
	}
	return nil
}

func (a *MarketAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepWatch := map[string]bool{}
	keepLinks := map[string]bool{}
	keepAlerts := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "watch":
			keepWatch[rec.EntityID] = true
		case "note_link":
			keepLinks[rec.EntityID] = true
		case "alert":
			keepAlerts[rec.EntityID] = true
		}
	}
	if alerts, err := a.st.ListMarketAlerts(""); err == nil {
		for _, al := range alerts {
			if !keepAlerts[al.ID] {
				_ = a.st.SyncDeleteMarketAlert(al.ID)
			}
		}
	}
	if links, err := a.st.ListAllMarketNoteLinks(); err == nil {
		for _, l := range links {
			if !keepLinks[l.Ref+"|"+l.NoteID] {
				_ = a.st.SyncDeleteMarketNoteLink(l.Ref, l.NoteID)
			}
		}
	}
	if watches, err := a.st.ListMarketWatch(""); err == nil {
		for _, w := range watches {
			if !keepWatch[w.Ref] {
				_ = a.st.SyncDeleteMarketWatch(w.Ref)
			}
		}
	}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "settings":
			var cfg MarketSettings
			if json.Unmarshal(rec.Payload, &cfg) == nil {
				_ = a.st.SyncSaveMarketSettings(cfg)
				res.Restored++
			}
		case "watch":
			var p marketWatchPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_ = a.st.SyncUpsertMarketWatch(MarketWatch{
					Ref: p.Ref, Board: p.Board, Name: p.Name, Group: p.Group, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
				})
				res.Restored++
			}
		case "note_link":
			var l MarketNoteLink
			if json.Unmarshal(rec.Payload, &l) == nil {
				_ = a.st.SyncUpsertMarketNoteLink(l.Ref, l.NoteID, l.CreatedAt)
				res.Restored++
			}
		case "alert":
			var p marketAlertPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_ = a.st.SyncUpsertMarketAlert(MarketAlert{
					ID: rec.EntityID, Ref: p.Ref, Name: p.Name, Kind: p.Kind, Value: p.Value, Note: p.Note,
					Enabled: p.Enabled, CooldownMin: p.CooldownMin, TriggeredAt: p.TriggeredAt, TriggeredPrice: p.TriggeredPrice, CreatedAt: p.CreatedAt,
				})
				res.Restored++
			}
		}
	}
	return res, nil
}
