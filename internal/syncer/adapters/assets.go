package adapters

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// AssetsAdapter syncs the 素材中心 module:
//   - source:       OSS bucket config (SecretKey gated by IncludeCredentials) & local volume logical definition
//   - tag_group:    tag dimension group (deterministic UUIDv5 by normalized name)
//   - tag:          tag (deterministic UUIDv5 by normalized name)
//   - asset:        media metadata + tag ID set (deterministic UUIDv5 by source_id + object_key), field-level HLC + set merge
//   - collection:   virtual album / project pack + member asset set (set-diff merge)
//   - marker:       video/audio timecode marker (independent entity so concurrent markers never overwrite)
//   - saved_filter: saved smart filter query
//
// Excluded: binary files (stay in OSS/local disk), asset_local_bindings (machine-local paths),
// asset_local_status (machine-local missing probes), assets_fts and cache.db media thumbnails/sprites/waveforms.
type AssetsAdapter struct {
	st *store.Store
}

func NewAssetsAdapter(st *store.Store) *AssetsAdapter { return &AssetsAdapter{st: st} }

func (a *AssetsAdapter) Module() string { return store.SyncModAssets }

var assetItemFields = []string{
	"identity", "title", "tech", "meta", "ai", "license", "note", "rating", "favorite", "origin", "trashed_at", "created_at",
}

func normalizeAssetSourcePayload(p *store.AssetSourceSync) {
	if p.AllowedPrefixes == nil {
		p.AllowedPrefixes = []string{}
	}
	sort.Strings(p.AllowedPrefixes)
	if p.CDNPresets == nil {
		p.CDNPresets = []store.AssetCDNPreset{}
	}
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
}

func normalizeAssetItemPayload(p *store.AssetItemSync) {
	p.ObjectKey = store.NormalizeAssetObjectKey(p.ObjectKey)
	if p.Meta == nil {
		p.Meta = map[string]any{}
	}
	p.TagIDs = uniqSorted(p.TagIDs)
	if p.RemoteModifiedAt != nil {
		t := p.RemoteModifiedAt.UTC().Truncate(time.Second)
		p.RemoteModifiedAt = &t
	}
	if p.TrashedAt != nil {
		t := p.TrashedAt.UTC().Truncate(time.Second)
		p.TrashedAt = &t
	}
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
}

func normalizeAssetCollectionPayload(p *store.AssetCollectionSync) {
	if p.ExportProfile == nil {
		p.ExportProfile = map[string]any{}
	}
	if p.Items == nil {
		p.Items = []store.AssetCollectionItemSync{}
	}
	for i := range p.Items {
		p.Items[i].AddedAt = p.Items[i].AddedAt.UTC().Truncate(time.Second)
	}
	sort.Slice(p.Items, func(i, j int) bool { return p.Items[i].AssetID < p.Items[j].AssetID })
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
}

func normalizeAssetSavedFilterPayload(p *store.AssetSavedFilterSync) {
	if p.Query == nil {
		p.Query = map[string]any{}
	}
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
}

func assetFieldHashes(p store.AssetItemSync) map[string]string {
	h := func(v any) string { s, _ := syncer.CanonicalHash(v); return s }
	return map[string]string{
		"identity": h([]any{p.SourceID, p.ObjectKey, p.Kind, p.Filename}),
		"title":    h(p.Title),
		"tech": h([]any{
			p.MimeType, p.SizeBytes, p.SHA256, p.ETag, p.RemoteModifiedAt,
			p.Width, p.Height, p.AspectRatio, p.DurationMs, p.FPS,
			p.VideoCodec, p.AudioCodec, p.Bitrate, p.DominantColor, p.MetaStatus,
		}),
		"meta":       h(p.Meta),
		"ai":         h([]any{p.AISummary, p.AIOCR}),
		"license":    h([]any{p.LicenseType, p.LicenseSourceURL, p.LicenseSourceName, p.AttributionText}),
		"note":       h(p.Note),
		"rating":     h(p.Rating),
		"favorite":   h(p.Favorite),
		"origin":     h(p.Origin),
		"trashed_at": h(p.TrashedAt),
		"created_at": h(p.CreatedAt),
	}
}

func copyAssetField(dst *store.AssetItemSync, src store.AssetItemSync, f string) {
	switch f {
	case "identity":
		dst.SourceID, dst.ObjectKey, dst.Kind, dst.Filename = src.SourceID, src.ObjectKey, src.Kind, src.Filename
	case "title":
		dst.Title = src.Title
	case "tech":
		dst.MimeType, dst.SizeBytes, dst.SHA256, dst.ETag, dst.RemoteModifiedAt =
			src.MimeType, src.SizeBytes, src.SHA256, src.ETag, src.RemoteModifiedAt
		dst.Width, dst.Height, dst.AspectRatio, dst.DurationMs, dst.FPS =
			src.Width, src.Height, src.AspectRatio, src.DurationMs, src.FPS
		dst.VideoCodec, dst.AudioCodec, dst.Bitrate, dst.DominantColor, dst.MetaStatus =
			src.VideoCodec, src.AudioCodec, src.Bitrate, src.DominantColor, src.MetaStatus
	case "meta":
		dst.Meta = src.Meta
	case "ai":
		dst.AISummary, dst.AIOCR = src.AISummary, src.AIOCR
	case "license":
		dst.LicenseType, dst.LicenseSourceURL, dst.LicenseSourceName, dst.AttributionText =
			src.LicenseType, src.LicenseSourceURL, src.LicenseSourceName, src.AttributionText
	case "note":
		dst.Note = src.Note
	case "rating":
		dst.Rating = src.Rating
	case "favorite":
		dst.Favorite = src.Favorite
	case "origin":
		dst.Origin = src.Origin
	case "trashed_at":
		dst.TrashedAt = src.TrashedAt
	case "created_at":
		dst.CreatedAt = src.CreatedAt
	}
}

func (a *AssetsAdapter) assetFieldHLCs(id string, p store.AssetItemSync) map[string]string {
	cur := assetFieldHashes(p)
	out := map[string]string{}
	prev, _ := a.st.GetSyncState(store.SyncModAssets, "asset", id)
	for _, f := range assetItemFields {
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
	out["set:tags"] = joinSet(p.TagIDs)
	return out
}

func (a *AssetsAdapter) remoteAssetFieldHLCs(rec syncer.ChangeRecord, p store.AssetItemSync) map[string]string {
	hashes := assetFieldHashes(p)
	out := map[string]string{}
	for _, f := range assetItemFields {
		v := rec.FieldHLCs[f]
		if v == "" {
			v = rec.HLC
		}
		out[f] = v
		out["h:"+f] = hashes[f]
	}
	out["set:tags"] = joinSet(p.TagIDs)
	return out
}

func (a *AssetsAdapter) assetRecord(id string, p store.AssetItemSync) syncer.ChangeRecord {
	normalizeAssetItemPayload(&p)
	raw, h := marshalAndHash(p)
	return syncer.ChangeRecord{EntityType: "asset", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.assetFieldHLCs(id, p)}
}

func collectionAssetIDs(items []store.AssetCollectionItemSync) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if it.AssetID != "" {
			out = append(out, it.AssetID)
		}
	}
	return uniqSorted(out)
}

func (a *AssetsAdapter) collectionRecord(id string, c store.AssetCollectionSync) syncer.ChangeRecord {
	normalizeAssetCollectionPayload(&c)
	raw, h := marshalAndHash(c)
	return syncer.ChangeRecord{
		EntityType: "collection",
		EntityID:   id,
		Hash:       h,
		Payload:    raw,
		FieldHLCs:  map[string]string{"set:items": joinSet(collectionAssetIDs(c.Items))},
	}
}

func (a *AssetsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	sources, sOrder, err := a.st.ListAssetSourcesForSync(opts.IncludeCredentials)
	if err != nil {
		return nil, err
	}
	for _, id := range sOrder {
		p := sources[id]
		normalizeAssetSourcePayload(&p)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "source", EntityID: id, Hash: h, Payload: raw})
	}

	groups, gOrder, err := a.st.ListAssetTagGroupsForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range gOrder {
		raw, h := marshalAndHash(groups[id])
		out = append(out, syncer.ChangeRecord{EntityType: "tag_group", EntityID: id, Hash: h, Payload: raw})
	}

	tags, tOrder, err := a.st.ListAssetTagsForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range tOrder {
		raw, h := marshalAndHash(tags[id])
		out = append(out, syncer.ChangeRecord{EntityType: "tag", EntityID: id, Hash: h, Payload: raw})
	}

	assets, aOrder, err := a.st.ListAssetsForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range aOrder {
		out = append(out, a.assetRecord(id, assets[id]))
	}

	colls, cOrder, err := a.st.ListAssetCollectionsForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range cOrder {
		out = append(out, a.collectionRecord(id, colls[id]))
	}

	markers, mOrder, err := a.st.ListAssetMarkersForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range mOrder {
		raw, h := marshalAndHash(markers[id])
		out = append(out, syncer.ChangeRecord{EntityType: "marker", EntityID: id, Hash: h, Payload: raw})
	}

	filters, fOrder, err := a.st.ListAssetSavedFiltersForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range fOrder {
		p := filters[id]
		normalizeAssetSavedFilterPayload(&p)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "saved_filter", EntityID: id, Hash: h, Payload: raw})
	}

	ignored, iOrder, err := a.st.ListAssetIgnoredKeysForSync()
	if err != nil {
		return nil, err
	}
	for _, id := range iOrder {
		raw, h := marshalAndHash(ignored[id])
		out = append(out, syncer.ChangeRecord{EntityType: "ignored_key", EntityID: id, Hash: h, Payload: raw})
	}

	return out, nil
}

func (a *AssetsAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "source":
		p, ok, err := a.st.GetAssetSourceForSync(entityID, opts.IncludeCredentials)
		if err != nil || !ok {
			return nil, err
		}
		normalizeAssetSourcePayload(&p)
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "source", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	case "tag_group":
		p, ok, err := a.st.GetAssetTagGroupForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "tag_group", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	case "tag":
		p, ok, err := a.st.GetAssetTagForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "tag", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	case "asset":
		p, ok, err := a.st.GetAssetForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		rec := a.assetRecord(entityID, p)
		return &rec, nil
	case "collection":
		p, ok, err := a.st.GetAssetCollectionForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		rec := a.collectionRecord(entityID, p)
		return &rec, nil
	case "marker":
		p, ok, err := a.st.GetAssetMarkerForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "marker", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	case "saved_filter":
		p, ok, err := a.st.GetAssetSavedFilterForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		normalizeAssetSavedFilterPayload(&p)
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "saved_filter", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	case "ignored_key":
		p, ok, err := a.st.GetAssetIgnoredKeyForSync(entityID)
		if err != nil || !ok {
			return nil, err
		}
		raw, h := marshalAndHash(p)
		rec := syncer.ChangeRecord{EntityType: "ignored_key", EntityID: entityID, Hash: h, Payload: raw}
		return &rec, nil
	}
	return nil, nil
}

func (a *AssetsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "source":
		var p store.AssetSourceSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			normalizeAssetSourcePayload(&p)
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "source", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetSourceForSync(rec.EntityID, opts.IncludeCredentials)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				normalizeAssetSourcePayload(&cur)
				raw, h := marshalAndHash(cur)
				return true, h, raw, "素材存储源「" + cur.Name + "」", nil
			},
			RemoteLabel: func() string { return "素材存储源「" + p.Name + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetSource(rec.EntityID, p, opts.IncludeCredentials)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetSource(rec.EntityID) },
		})

	case "tag_group":
		var g store.AssetTagGroupSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &g); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "tag_group", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetTagGroupForSync(rec.EntityID)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "素材标签组「" + cur.Name + "」", nil
			},
			RemoteLabel: func() string { return "素材标签组「" + g.Name + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetTagGroup(rec.EntityID, g)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetTagGroup(rec.EntityID) },
		})

	case "tag":
		var t store.AssetTagSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &t); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "tag", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetTagForSync(rec.EntityID)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "素材标签「" + cur.Name + "」", nil
			},
			RemoteLabel: func() string { return "素材标签「" + t.Name + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetTag(rec.EntityID, t)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetTag(rec.EntityID) },
		})

	case "asset":
		return a.applyAsset(rec, base, opts)

	case "collection":
		return a.applyCollection(rec, base, opts)

	case "marker":
		var m store.AssetMarkerSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &m); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "marker", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetMarkerForSync(rec.EntityID)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "时间码打点「" + cur.Label + "」", nil
			},
			RemoteLabel: func() string { return "时间码打点「" + m.Label + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetMarker(rec.EntityID, m)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetMarker(rec.EntityID) },
		})

	case "saved_filter":
		var f store.AssetSavedFilterSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &f); err != nil {
				return syncer.ApplyResult{}, err
			}
			normalizeAssetSavedFilterPayload(&f)
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "saved_filter", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetSavedFilterForSync(rec.EntityID)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				normalizeAssetSavedFilterPayload(&cur)
				raw, h := marshalAndHash(cur)
				return true, h, raw, "智能筛选「" + cur.Name + "」", nil
			},
			RemoteLabel: func() string { return "智能筛选「" + f.Name + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetSavedFilter(rec.EntityID, f)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetSavedFilter(rec.EntityID) },
		})

	case "ignored_key":
		var k store.AssetIgnoredKeySync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &k); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModAssets, EntityType: "ignored_key", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, ok, err := a.st.GetAssetIgnoredKeyForSync(rec.EntityID)
				if err != nil || !ok {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "忽略的素材「" + cur.ObjectKey + "」", nil
			},
			RemoteLabel: func() string { return "忽略的素材「" + k.ObjectKey + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertAssetIgnoredKey(rec.EntityID, k)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteAssetIgnoredKey(rec.EntityID) },
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *AssetsAdapter) applyAsset(rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var remote store.AssetItemSync
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		normalizeAssetItemPayload(&remote)
	}
	local, exists, err := a.st.GetAssetForSync(rec.EntityID)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	var localRaw json.RawMessage
	var localHash string
	if exists {
		normalizeAssetItemPayload(&local)
		localRaw, localHash = marshalAndHash(local)
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: exists, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	label := "素材 " + rec.EntityID
	if exists && local.Title != "" {
		label = "素材「" + local.Title + "」"
	} else if !rec.Deleted && remote.Title != "" {
		label = "素材「" + remote.Title + "」"
	}

	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		h := rec.Hash
		if rec.Deleted {
			h = "deleted"
		}
		res := syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}
		if !rec.Deleted {
			res.NewFieldHLCs = a.remoteAssetFieldHLCs(rec, remote)
		}
		return res, nil
	case syncer.DecisionDeleteLocal:
		if err := a.st.SyncDeleteAsset(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *store.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !rec.Deleted {
				remRaw = rec.Payload
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModAssets, EntityType: "asset", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "local", Label: label,
				LocalPayload: localRaw, RemotePayload: remRaw,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		baseHash := rec.Hash
		if rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
	case syncer.DecisionApplyRemote:
		if err := a.st.SyncUpsertAsset(rec.EntityID, remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModAssets, EntityType: "asset", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: a.remoteAssetFieldHLCs(rec, remote), Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.mergeAsset(rec, remote, local, localRaw, base, dec, label)
	}
	return syncer.ApplyResult{}, nil
}

func (a *AssetsAdapter) mergeAsset(rec syncer.ChangeRecord, remote, local store.AssetItemSync, localRaw json.RawMessage, base *store.SyncState, dec syncer.Decision, label string) (syncer.ApplyResult, error) {
	remHashes := assetFieldHashes(remote)
	locHashes := assetFieldHashes(local)
	newFields := a.remoteAssetFieldHLCs(rec, remote)
	merged := remote
	keptLocal, collided := false, false
	for _, f := range assetItemFields {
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
		copyAssetField(&merged, local, f)
		newFields["h:"+f] = locHashes[f]
		if syncer.CompareHLC(locFHLC, newFields[f]) > 0 {
			newFields[f] = locFHLC
		}
	}
	baseTags, haveTags := "", false
	if base != nil {
		baseTags, haveTags = base.FieldHLCs["set:tags"]
	}
	merged.TagIDs = mergeSet(splitSet(baseTags), haveTags, local.TagIDs, remote.TagIDs)
	normalizeAssetItemPayload(&merged)
	newFields["set:tags"] = joinSet(merged.TagIDs)

	if err := a.st.SyncUpsertAsset(rec.EntityID, merged); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *store.SyncConflict
	if collided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: store.SyncModAssets, EntityType: "asset", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: label,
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
		Applied: true, NeedsPush: needsPush, NewHash: newHash, NewHLC: dec.BestHLC,
		NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true,
	}, nil
}

func (a *AssetsAdapter) applyCollection(rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var remote store.AssetCollectionSync
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		normalizeAssetCollectionPayload(&remote)
	}
	local, exists, err := a.st.GetAssetCollectionForSync(rec.EntityID)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	var localRaw json.RawMessage
	var localHash string
	if exists {
		normalizeAssetCollectionPayload(&local)
		localRaw, localHash = marshalAndHash(local)
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: exists, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	label := "素材集 " + rec.EntityID
	if exists && local.Name != "" {
		label = "素材集「" + local.Name + "」"
	} else if !rec.Deleted && remote.Name != "" {
		label = "素材集「" + remote.Name + "」"
	}
	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		h := rec.Hash
		if rec.Deleted {
			h = "deleted"
		}
		res := syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}
		if !rec.Deleted {
			res.NewFieldHLCs = map[string]string{"set:items": joinSet(collectionAssetIDs(remote.Items))}
		}
		return res, nil
	case syncer.DecisionDeleteLocal:
		if err := a.st.SyncDeleteAssetCollection(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		baseHash := rec.Hash
		if rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC}, nil
	case syncer.DecisionApplyRemote:
		if err := a.st.SyncUpsertAssetCollection(rec.EntityID, remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{
			Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC,
			NewFieldHLCs: map[string]string{"set:items": joinSet(collectionAssetIDs(remote.Items))},
			NotifyChange: true,
		}, nil
	case syncer.DecisionMerge:
		// Merge membership set against base; take newer HLC for scalar collection properties.
		merged := remote
		if syncer.CompareHLC(dec.LocalHLC, rec.HLC) > 0 {
			merged = local
		}
		baseItems, haveBase := "", false
		if base != nil {
			baseItems, haveBase = base.FieldHLCs["set:items"]
		}
		wantIDs := mergeSet(splitSet(baseItems), haveBase, collectionAssetIDs(local.Items), collectionAssetIDs(remote.Items))
		byID := map[string]store.AssetCollectionItemSync{}
		for _, it := range local.Items {
			byID[it.AssetID] = it
		}
		for _, it := range remote.Items {
			if _, ok := byID[it.AssetID]; !ok || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0 {
				byID[it.AssetID] = it
			}
		}
		merged.Items = make([]store.AssetCollectionItemSync, 0, len(wantIDs))
		for _, aid := range wantIDs {
			if it, ok := byID[aid]; ok {
				merged.Items = append(merged.Items, it)
			}
		}
		normalizeAssetCollectionPayload(&merged)
		if err := a.st.SyncUpsertAssetCollection(rec.EntityID, merged); err != nil {
			return syncer.ApplyResult{}, err
		}
		mergedHash, _ := syncer.CanonicalHash(merged)
		needsPush := mergedHash != rec.Hash
		newHash := mergedHash
		if needsPush {
			newHash = rec.Hash
		}
		return syncer.ApplyResult{
			Applied: true, NeedsPush: needsPush, NewHash: newHash, NewHLC: dec.BestHLC,
			NewFieldHLCs: map[string]string{"set:items": joinSet(collectionAssetIDs(merged.Items))},
			NotifyChange: true,
		}, nil
	}
	_ = label
	_ = localRaw
	return syncer.ApplyResult{}, nil
}

func (a *AssetsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "source":
		if deleted {
			_ = a.st.SyncDeleteAssetSource(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "source", entityID, true)
			return nil
		}
		var p store.AssetSourceSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetSource(entityID, p, opts.IncludeCredentials); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "source", entityID, false)
	case "tag_group":
		if deleted {
			_ = a.st.SyncDeleteAssetTagGroup(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "tag_group", entityID, true)
			return nil
		}
		var p store.AssetTagGroupSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetTagGroup(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "tag_group", entityID, false)
	case "tag":
		if deleted {
			_ = a.st.SyncDeleteAssetTag(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "tag", entityID, true)
			return nil
		}
		var p store.AssetTagSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetTag(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "tag", entityID, false)
	case "asset":
		if deleted {
			_ = a.st.SyncDeleteAsset(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "asset", entityID, true)
			return nil
		}
		var p store.AssetItemSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAsset(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "asset", entityID, false)
	case "collection":
		if deleted {
			_ = a.st.SyncDeleteAssetCollection(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "collection", entityID, true)
			return nil
		}
		var p store.AssetCollectionSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetCollection(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "collection", entityID, false)
	case "marker":
		if deleted {
			_ = a.st.SyncDeleteAssetMarker(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "marker", entityID, true)
			return nil
		}
		var p store.AssetMarkerSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetMarker(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "marker", entityID, false)
	case "saved_filter":
		if deleted {
			_ = a.st.SyncDeleteAssetSavedFilter(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "saved_filter", entityID, true)
			return nil
		}
		var p store.AssetSavedFilterSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetSavedFilter(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "saved_filter", entityID, false)
	case "ignored_key":
		if deleted {
			_ = a.st.SyncDeleteAssetIgnoredKey(entityID)
			a.st.RecordSyncChange(store.SyncModAssets, "ignored_key", entityID, true)
			return nil
		}
		var p store.AssetIgnoredKeySync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertAssetIgnoredKey(entityID, p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModAssets, "ignored_key", entityID, false)
	}
	return nil
}

func (a *AssetsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	savedSecrets, err := a.st.SyncClearAssetsForRestore()
	if err != nil {
		return res, err
	}
	passes := []string{"source", "tag_group", "tag", "asset", "collection", "marker", "saved_filter", "ignored_key"}
	for _, pass := range passes {
		for _, rec := range records {
			if rec.Deleted || rec.EntityType != pass {
				continue
			}
			var rErr error
			switch pass {
			case "source":
				var p store.AssetSourceSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetSource(rec.EntityID, p, opts.IncludeCredentials)
					if rErr == nil && !opts.IncludeCredentials {
						_ = a.st.SyncRestoreAssetSourceSecret(rec.EntityID, savedSecrets[rec.EntityID])
					}
				}
			case "tag_group":
				var p store.AssetTagGroupSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetTagGroup(rec.EntityID, p)
				}
			case "tag":
				var p store.AssetTagSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetTag(rec.EntityID, p)
				}
			case "asset":
				var p store.AssetItemSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAsset(rec.EntityID, p)
				}
			case "collection":
				var p store.AssetCollectionSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetCollection(rec.EntityID, p)
				}
			case "marker":
				var p store.AssetMarkerSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetMarker(rec.EntityID, p)
				}
			case "saved_filter":
				var p store.AssetSavedFilterSync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetSavedFilter(rec.EntityID, p)
				}
			case "ignored_key":
				var p store.AssetIgnoredKeySync
				if rErr = json.Unmarshal(rec.Payload, &p); rErr == nil {
					rErr = a.st.SyncUpsertAssetIgnoredKey(rec.EntityID, p)
				}
			}
			if rErr != nil {
				res.Skipped++
				res.Warnings = append(res.Warnings, rec.EntityType+"/"+rec.EntityID+": "+rErr.Error())
				continue
			}
			res.Restored++
		}
	}
	_ = a.st.RebuildAssetsFTS()
	return res, nil
}
