package hot

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// HotAdapter syncs hot radar user configuration:
// - source (hot_sources: enabled, sort, interval_s, options; keyed by natural source ID)
// - keyword (hot_keywords: word, kind; keyed by deterministic UUIDv5)
// - settings (app_settings["hot"])
//
// Regenerable cache tables (hot_items, hot_samples, hot_clusters, hot_ai, hot_seen) and
// runtime circuit-breaker health are strictly excluded.
type HotAdapter struct {
	st *Store
}

func NewHotAdapter(st *Store) *HotAdapter {
	return &HotAdapter{st: st}
}

func (a *HotAdapter) Module() string { return SyncModHot }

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

func toHotSourcePayload(c HotSourceConfig) hotSourcePayload {
	return hotSourcePayload{Enabled: c.Enabled, Sort: c.Sort, IntervalS: c.IntervalS, Options: c.Options}
}

var hotSourceFields = []string{"enabled", "sort", "interval_s", "options"}

func hotSourceFieldHashes(p hotSourcePayload) map[string]string {
	h1, _ := syncer.CanonicalHash(p.Enabled)
	h2, _ := syncer.CanonicalHash(p.Sort)
	h3, _ := syncer.CanonicalHash(p.IntervalS)
	h4, _ := syncer.CanonicalHash(p.Options)
	return map[string]string{"enabled": h1, "sort": h2, "interval_s": h3, "options": h4}
}

func (a *HotAdapter) hotSourceFieldHLCs(id string, p hotSourcePayload) map[string]string {
	cur := hotSourceFieldHashes(p)
	out := map[string]string{}
	prev, _ := a.st.GetSyncState(SyncModHot, "source", id)
	for _, f := range hotSourceFields {
		out["h:"+f] = cur[f]
		if prev == nil || prev.FieldHLCs["h:"+f] != cur[f] {
			out[f] = ""
			continue
		}
		if v := prev.FieldHLCs[f]; v != "" {
			out[f] = v
		} else {
			out[f] = prev.BaseHLC
		}
	}
	return out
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
		out = append(out, syncer.ChangeRecord{
			EntityType: "source",
			EntityID:   s.ID,
			FieldHLCs:  a.hotSourceFieldHLCs(s.ID, p),
			Hash:       h,
			Payload:    raw,
		})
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
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toHotSourcePayload(*s)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{
			EntityType: "source",
			EntityID:   s.ID,
			Hash:       h,
			FieldHLCs:  a.hotSourceFieldHLCs(s.ID, p),
			Payload:    raw,
		}, nil
	case "keyword":
		k, err := a.st.GetHotKeyword(entityID)
		if errors.Is(err, ErrNotFound) {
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

func (a *HotAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "settings":
		var cfg HotSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModHot, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetHotSettings()
				if err != nil {
					return false, "", nil, "热点雷达设置", nil
				}
				raw, h := syncer.MarshalAndHash(cur)
				return true, h, raw, "热点雷达设置", nil
			},
			RemoteLabel: func() string { return "热点雷达设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveHotSettings(cfg)
				return err == nil, err
			},
		})

	case "keyword":
		var p hotKeywordPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModHot, EntityType: "keyword", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetHotKeyword(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := hotKeywordPayload{Word: cur.Word, Kind: cur.Kind}
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Word, nil
			},
			RemoteLabel: func() string { return p.Word },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertHotKeyword(HotKeyword{ID: rec.EntityID, Word: p.Word, Kind: p.Kind})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteHotKeyword(rec.EntityID) },
		})

	case "source":
		var remote hotSourcePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &remote); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		local, err := a.st.GetHotSource(rec.EntityID)
		if errors.Is(err, ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localP hotSourcePayload
		var localRaw json.RawMessage
		var localHash string
		if local != nil {
			localP = toHotSourcePayload(*local)
			localRaw, localHash = syncer.MarshalAndHash(localP)
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   local != nil,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: true,
		})
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			h := rec.Hash
			if rec.Deleted {
				h = "deleted"
			}
			return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal:
			_ = a.st.SyncDeleteHotSource(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModHot, EntityType: "source", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "local", Label: "热点数据源 " + rec.EntityID,
					LocalPayload: localRaw, RemotePayload: nil,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			baseHash := rec.Hash
			if rec.Deleted {
				baseHash = "deleted"
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
		case syncer.DecisionApplyRemote:
			remHashes := hotSourceFieldHashes(remote)
			newFields := map[string]string{}
			for _, f := range hotSourceFields {
				v := rec.FieldHLCs[f]
				if v == "" {
					v = rec.HLC
				}
				newFields[f] = v
				newFields["h:"+f] = remHashes[f]
			}
			if err := a.st.SyncUpsertHotSource(HotSourceConfig{
				ID: rec.EntityID, Enabled: remote.Enabled, Sort: remote.Sort, IntervalS: remote.IntervalS, Options: remote.Options,
			}); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModHot, EntityType: "source", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "remote", Label: "热点数据源 " + rec.EntityID,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			remHashes := hotSourceFieldHashes(remote)
			locHashes := hotSourceFieldHashes(localP)
			newFields := map[string]string{}
			for _, f := range hotSourceFields {
				v := rec.FieldHLCs[f]
				if v == "" {
					v = rec.HLC
				}
				newFields[f] = v
				newFields["h:"+f] = remHashes[f]
			}
			merged := remote
			keptLocal := false
			collided := false
			for _, f := range hotSourceFields {
				if locHashes[f] == remHashes[f] {
					continue
				}
				locFHLC := dec.LocalHLC
				if base != nil && !base.LocalDirty {
					if v := base.FieldHLCs[f]; v != "" {
						locFHLC = v
					}
				}
				locChanged := base == nil || base.FieldHLCs["h:"+f] == "" || locHashes[f] != base.FieldHLCs["h:"+f]
				remChanged := base == nil || base.FieldHLCs["h:"+f] == "" || remHashes[f] != base.FieldHLCs["h:"+f]
				if !locChanged && remChanged {
					continue
				}
				if locChanged && !remChanged {
					keptLocal = true
				} else {
					collided = true
					if syncer.CompareHLC(newFields[f], locFHLC) >= 0 {
						continue
					}
					keptLocal = true
				}
				switch f {
				case "enabled":
					merged.Enabled = localP.Enabled
				case "sort":
					merged.Sort = localP.Sort
				case "interval_s":
					merged.IntervalS = localP.IntervalS
				case "options":
					merged.Options = localP.Options
				}
				newFields["h:"+f] = locHashes[f]
				if syncer.CompareHLC(locFHLC, newFields[f]) > 0 {
					newFields[f] = locFHLC
				}
			}
			if err := a.st.SyncUpsertHotSource(HotSourceConfig{
				ID: rec.EntityID, Enabled: merged.Enabled, Sort: merged.Sort, IntervalS: merged.IntervalS, Options: merged.Options, UpdatedAt: time.Now().UTC().Unix(),
			}); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if collided {
				winner := "remote"
				if keptLocal {
					winner = "local"
				}
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModHot, EntityType: "source", EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: "热点数据源 " + rec.EntityID,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			mergedHash, _ := syncer.CanonicalHash(merged)
			needsPush := mergedHash != rec.Hash
			newHash := mergedHash
			if needsPush {
				newHash = rec.Hash
			}
			return syncer.ApplyResult{
				Applied:      true,
				NeedsPush:    needsPush,
				NewHash:      newHash,
				NewHLC:       dec.BestHLC,
				NewFieldHLCs: newFields,
				Conflict:     conf,
				NotifyChange: true,
			}, nil
		}
	}
	return syncer.ApplyResult{}, nil
}

func (a *HotAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "settings":
		var cfg HotSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveHotSettings(cfg); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModHot, "settings", "hot", false)
		return nil
	case "keyword":
		if deleted {
			_ = a.st.SyncDeleteHotKeyword(entityID)
			a.st.RecordSyncChange(SyncModHot, "keyword", entityID, true)
			return nil
		}
		var p hotKeywordPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertHotKeyword(HotKeyword{ID: entityID, Word: p.Word, Kind: p.Kind}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModHot, "keyword", entityID, false)
		return nil
	case "source":
		if deleted {
			_ = a.st.SyncDeleteHotSource(entityID)
			a.st.RecordSyncChange(SyncModHot, "source", entityID, true)
			return nil
		}
		var p hotSourcePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertHotSource(HotSourceConfig{
			ID: entityID, Enabled: p.Enabled, Sort: p.Sort, IntervalS: p.IntervalS, Options: p.Options, UpdatedAt: time.Now().UTC().Unix(),
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModHot, "source", entityID, false)
		return nil
	}
	return nil
}

func (a *HotAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepSources := map[string]bool{}
	keepKeywords := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "source":
			keepSources[rec.EntityID] = true
		case "keyword":
			keepKeywords[rec.EntityID] = true
		}
	}
	if srcs, err := a.st.ListHotSources(); err == nil {
		for _, s := range srcs {
			if !keepSources[s.ID] {
				_ = a.st.SyncDeleteHotSource(s.ID)
			}
		}
	}
	if kws, err := a.st.ListHotKeywords(); err == nil {
		for _, k := range kws {
			if !keepKeywords[k.ID] {
				_ = a.st.SyncDeleteHotKeyword(k.ID)
			}
		}
	}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "source":
			var p hotSourcePayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				if a.st.SyncUpsertHotSource(HotSourceConfig{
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
				if a.st.SyncUpsertHotKeyword(HotKeyword{ID: rec.EntityID, Word: p.Word, Kind: p.Kind}) == nil {
					res.Restored++
					continue
				}
			}
			res.Skipped++
		case "settings":
			var cfg HotSettings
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
