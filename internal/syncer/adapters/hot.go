package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// HotAdapter syncs hot radar user configuration:
// - source (hot_sources: enabled, sort, interval_s, options; keyed by natural source ID)
// - keyword (hot_keywords: word, kind; keyed by deterministic UUIDv5)
// - settings (app_settings["hot"])
//
// Regenerable cache.db tables (hot_items, hot_samples, hot_clusters, hot_ai, hot_seen) and
// runtime circuit-breaker health are strictly excluded.
type HotAdapter struct {
	st *store.Store
}

func NewHotAdapter(st *store.Store) *HotAdapter {
	return &HotAdapter{st: st}
}

func (a *HotAdapter) Module() string { return store.SyncModHot }

type hotSourcePayload struct {
	Enabled   bool   `json:"enabled"`
	Sort      int    `json:"sort"`
	IntervalS int    `json:"interval_s,omitempty"`
	Options   string `json:"options,omitempty"`
}

type hotKeywordPayload struct {
	Word string `json:"word"`
	Kind string `json:"kind"`
}

func toHotSourcePayload(c store.HotSourceConfig) hotSourcePayload {
	return hotSourcePayload{Enabled: c.Enabled, Sort: c.Sort, IntervalS: c.IntervalS, Options: c.Options}
}

func (a *HotAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	sources, err := a.st.ListHotSources()
	if err != nil {
		return nil, err
	}
	for _, s := range sources {
		p := toHotSourcePayload(s)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "source", EntityID: s.ID, Hash: h, Payload: raw})
	}
	kws, err := a.st.ListHotKeywords()
	if err != nil {
		return nil, err
	}
	for _, k := range kws {
		p := hotKeywordPayload{Word: k.Word, Kind: k.Kind}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "keyword", EntityID: k.ID, Hash: h, Payload: raw})
	}
	if cfg, err := a.st.GetHotSettings(); err == nil {
		raw, _ := json.Marshal(cfg)
		h, _ := syncer.CanonicalHash(cfg)
		out = append(out, syncer.ChangeRecord{EntityType: "settings", EntityID: "hot", Hash: h, Payload: raw})
	}
	return out, nil
}

func (a *HotAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "source":
		s, err := a.st.GetHotSource(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toHotSourcePayload(*s)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "source", EntityID: s.ID, Hash: h, Payload: raw}, nil
	case "keyword":
		k, err := a.st.GetHotKeyword(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := hotKeywordPayload{Word: k.Word, Kind: k.Kind}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "keyword", EntityID: k.ID, Hash: h, Payload: raw}, nil
	case "settings":
		cfg, err := a.st.GetHotSettings()
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(cfg)
		h, _ := syncer.CanonicalHash(cfg)
		return &syncer.ChangeRecord{EntityType: "settings", EntityID: "hot", Hash: h, Payload: raw}, nil
	default:
		return nil, nil
	}
}

func (a *HotAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "settings":
		if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var cfg store.HotSettings
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetHotSettings(); err == nil {
			curH, _ := syncer.CanonicalHash(cur)
			if curH == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncSaveHotSettings(cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "keyword":
		if rec.Deleted {
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteHotKeyword(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p hotKeywordPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetHotKeyword(rec.EntityID); err == nil && cur != nil {
			curH, _ := syncer.CanonicalHash(hotKeywordPayload{Word: cur.Word, Kind: cur.Kind})
			if curH == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertHotKeyword(store.HotKeyword{ID: rec.EntityID, Word: p.Word, Kind: p.Kind}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "source":
		if rec.Deleted {
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteHotSource(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var remote hotSourcePayload
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		local, err := a.st.GetHotSource(rec.EntityID)
		if errors.Is(err, store.ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		if local == nil {
			if err := a.st.SyncUpsertHotSource(store.HotSourceConfig{
				ID: rec.EntityID, Enabled: remote.Enabled, Sort: remote.Sort, IntervalS: remote.IntervalS, Options: remote.Options,
			}); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		localP := toHotSourcePayload(*local)
		localH, _ := syncer.CanonicalHash(localP)
		if localH == rec.Hash {
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
		// Field-level merge when local was modified offline: preserve fields changed locally if remote didn't change them (or newer local wins).
		if base != nil && base.LocalDirty {
			// Compare timestamps if available; preserve non-zero local IntervalS/Options when remote kept default and local changed.
			merged := localP
			if syncer.CompareHLC(rec.HLC, base.BaseHLC) > 0 {
				// Take remote's non-default/changed fields while preserving local changes where remote matches zero/default.
				if remote.Enabled != localP.Enabled && !rec.At.IsZero() && rec.At.Unix() >= local.UpdatedAt {
					merged.Enabled = remote.Enabled
				}
				if remote.IntervalS != 0 && localP.IntervalS == 0 {
					merged.IntervalS = remote.IntervalS
				}
				if remote.Options != "" && localP.Options == "" {
					merged.Options = remote.Options
				}
				if remote.Sort != 0 && localP.Sort == 0 {
					merged.Sort = remote.Sort
				}
			}
			if err := a.st.SyncUpsertHotSource(store.HotSourceConfig{
				ID: rec.EntityID, Enabled: merged.Enabled, Sort: merged.Sort, IntervalS: merged.IntervalS, Options: merged.Options, UpdatedAt: time.Now().UTC().Unix(),
			}); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if err := a.st.SyncUpsertHotSource(store.HotSourceConfig{
			ID: rec.EntityID, Enabled: remote.Enabled, Sort: remote.Sort, IntervalS: remote.IntervalS, Options: remote.Options,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{}, nil
}

func (a *HotAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "source":
			var p hotSourcePayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				if a.st.SyncUpsertHotSource(store.HotSourceConfig{
					ID: rec.EntityID, Enabled: p.Enabled, Sort: p.Sort, IntervalS: p.IntervalS, Options: p.Options,
				}) == nil {
					res.Restored++
					continue
				}
			}
			res.Skipped++
		case "keyword":
			var p hotKeywordPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				if a.st.SyncUpsertHotKeyword(store.HotKeyword{ID: rec.EntityID, Word: p.Word, Kind: p.Kind}) == nil {
					res.Restored++
					continue
				}
			}
			res.Skipped++
		case "settings":
			var cfg store.HotSettings
			if json.Unmarshal(rec.Payload, &cfg) == nil {
				if a.st.SyncSaveHotSettings(cfg) == nil {
					res.Restored++
					continue
				}
			}
			res.Skipped++
		}
	}
	return res, nil
}
