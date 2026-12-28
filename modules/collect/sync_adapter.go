package collect

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// CollectAdapter syncs the 收藏 module:
//   - item: collect_items row + tag ID set + web snapshot (gzip) + derived note links + file metadata
//   - recycle bin state (deleted_at; purging sends the tombstone)
//   - tag:  collect_tags row (ID = UUIDv5(normalized name), so offline same-name tags converge)
//
// Excluded: file content (optional blob channel, internal/modules/collect), collect_blobs.local/remote,
// collect_fts and embed links (regenerable), machine-local preferences and the RSS migration marker.
//
// Items merge per field: every scalar field carries its own HLC ("h:<field>" content hash + "<field>"
// HLC in FieldHLCs, the same scheme as the hot adapter), and the tag / derived-note sets merge as
// sets against the base set stored under "set:tags" / "set:derived".
type CollectAdapter struct {
	st *Store
}

func NewCollectAdapter(st *Store) *CollectAdapter { return &CollectAdapter{st: st} }

func (a *CollectAdapter) Module() string { return SyncModCollect }

var collectItemFields = []string{"kind", "title", "url", "content", "note", "source", "source_label", "meta", "file", "pinned", "archived", "snapshot", "created_at", "deleted_at"}

func collectFieldHashes(p CollectItemSync) map[string]string {
	h := func(v any) string { s, _ := syncer.CanonicalHash(v); return s }
	return map[string]string{
		"kind": h(p.Kind), "title": h(p.Title), "url": h(p.URL), "content": h(p.Content), "note": h(p.Note),
		"source": h(p.Source), "source_label": h(p.SourceLabel), "meta": h(p.Meta), "file": h(p.File),
		"pinned": h(p.Pinned), "archived": h(p.Archived), "snapshot": h([]any{p.SnapshotGz, p.SnapshotLen}),
		"created_at": h(p.CreatedAt), "deleted_at": h(p.DeletedAt),
	}
}

func copyCollectField(dst *CollectItemSync, src CollectItemSync, f string) {
	switch f {
	case "kind":
		dst.Kind = src.Kind
	case "title":
		dst.Title = src.Title
	case "url":
		dst.URL = src.URL
	case "content":
		dst.Content = src.Content
	case "note":
		dst.Note = src.Note
	case "source":
		dst.Source = src.Source
	case "source_label":
		dst.SourceLabel = src.SourceLabel
	case "meta":
		dst.Meta = src.Meta
	case "file":
		dst.File = src.File
	case "pinned":
		dst.Pinned = src.Pinned
	case "archived":
		dst.Archived = src.Archived
	case "snapshot":
		dst.SnapshotGz, dst.SnapshotLen = src.SnapshotGz, src.SnapshotLen
	case "created_at":
		dst.CreatedAt = src.CreatedAt
	case "deleted_at":
		dst.DeletedAt = src.DeletedAt
	}
}

func joinSet(ids []string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func splitSet(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

// normalizeCollectPayload makes a payload byte-identical to what ExportAll would produce for it.
func normalizeCollectPayload(p *CollectItemSync) {
	if p.Meta == nil {
		p.Meta = map[string]any{}
	}
	p.TagIDs = uniqSorted(p.TagIDs)
	if d := uniqSorted(p.DerivedNotes); len(d) > 0 {
		p.DerivedNotes = d
	} else {
		p.DerivedNotes = nil
	}
	if len(p.SnapshotGz) == 0 {
		p.SnapshotGz, p.SnapshotLen = nil, 0
	}
	p.CreatedAt = p.CreatedAt.UTC().Truncate(1e9)
}

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func (a *CollectAdapter) itemFieldHLCs(id string, p CollectItemSync) map[string]string {
	cur := collectFieldHashes(p)
	out := map[string]string{}
	prev, _ := a.st.wb.GetSyncState(SyncModCollect, "item", id)
	for _, f := range collectItemFields {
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
	out["set:derived"] = joinSet(p.DerivedNotes)
	return out
}

func (a *CollectAdapter) itemRecord(id string, p CollectItemSync) syncer.ChangeRecord {
	normalizeCollectPayload(&p)
	raw, h := marshalAndHash(p)
	return syncer.ChangeRecord{EntityType: "item", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.itemFieldHLCs(id, p)}
}

func tagRecord(id string, t CollectTagSync) syncer.ChangeRecord {
	raw, h := marshalAndHash(t)
	return syncer.ChangeRecord{EntityType: "tag", EntityID: id, Hash: h, Payload: raw}
}

func (a *CollectAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	tags, torder, err := a.st.ListCollectTagsForSync()
	if err != nil {
		return nil, err
	}
	items, iorder, err := a.st.ListCollectItemsForSync()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(tags)+len(items))
	for _, id := range torder {
		out = append(out, tagRecord(id, tags[id]))
	}
	for _, id := range iorder {
		out = append(out, a.itemRecord(id, items[id]))
	}
	return out, nil
}

func (a *CollectAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "tag":
		t, err := a.st.GetCollectTagForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := tagRecord(entityID, *t)
		return &rec, nil
	case "item":
		p, err := a.st.GetCollectItemForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := a.itemRecord(entityID, *p)
		return &rec, nil
	}
	return nil, nil
}

func (a *CollectAdapter) loadLocalItem(id string) (*CollectItemSync, json.RawMessage, string, error) {
	p, err := a.st.GetCollectItemForSync(id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	normalizeCollectPayload(p)
	raw, h := marshalAndHash(*p)
	return p, raw, h, nil
}

func itemLabel(p *CollectItemSync, id string) string {
	if p != nil {
		if p.Title != "" {
			return "收藏「" + p.Title + "」"
		}
		if p.URL != "" {
			return "收藏 " + p.URL
		}
	}
	return "收藏 " + id
}

func (a *CollectAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "tag":
		var t CollectTagSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &t); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCollect, EntityType: "tag", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCollectTagForSync(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(*cur)
				return true, h, raw, "收藏标签「" + cur.Name + "」", nil
			},
			RemoteLabel: func() string { return "收藏标签「" + t.Name + "」" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCollectTag(rec.EntityID, t)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCollectTag(rec.EntityID) },
		})
	case "item":
		return a.applyItem(rec, base, opts)
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *CollectAdapter) remoteFieldHLCs(rec syncer.ChangeRecord, p CollectItemSync) map[string]string {
	hashes := collectFieldHashes(p)
	out := map[string]string{}
	for _, f := range collectItemFields {
		v := rec.FieldHLCs[f]
		if v == "" {
			v = rec.HLC
		}
		out[f] = v
		out["h:"+f] = hashes[f]
	}
	out["set:tags"] = joinSet(p.TagIDs)
	out["set:derived"] = joinSet(p.DerivedNotes)
	return out
}

func (a *CollectAdapter) applyItem(rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var remote CollectItemSync
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		normalizeCollectPayload(&remote)
	}
	local, localRaw, localHash, err := a.loadLocalItem(rec.EntityID)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: local != nil, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	label := itemLabel(local, rec.EntityID)
	if local == nil && !rec.Deleted {
		label = itemLabel(&remote, rec.EntityID)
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
			res.NewFieldHLCs = a.remoteFieldHLCs(rec, remote)
		}
		return res, nil
	case syncer.DecisionDeleteLocal:
		if err := a.st.SyncDeleteCollectItem(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !rec.Deleted {
				remRaw = rec.Payload
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModCollect, EntityType: "item", EntityID: rec.EntityID,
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
		if err := a.st.SyncUpsertCollectItem(rec.EntityID, remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModCollect, EntityType: "item", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: a.remoteFieldHLCs(rec, remote), Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.mergeItem(rec, remote, *local, localRaw, base, dec, label)
	}
	return syncer.ApplyResult{}, nil
}

// mergeSet merges two concurrent versions of a set against their common base:
// result = base + added(local) + added(remote) − removed(local) − removed(remote).
// Without a known base (first sync of an item created on both sides) the sets are united.
func mergeSet(baseSet []string, haveBase bool, local, remote []string) []string {
	if !haveBase {
		return uniqSorted(append(append([]string{}, local...), remote...))
	}
	inBase := map[string]bool{}
	for _, v := range baseSet {
		inBase[v] = true
	}
	inLocal, inRemote := map[string]bool{}, map[string]bool{}
	for _, v := range local {
		inLocal[v] = true
	}
	for _, v := range remote {
		inRemote[v] = true
	}
	var out []string
	for v := range inBase {
		if inLocal[v] && inRemote[v] {
			out = append(out, v)
		}
	}
	for v := range inLocal {
		if !inBase[v] {
			out = append(out, v)
		}
	}
	for v := range inRemote {
		if !inBase[v] {
			out = append(out, v)
		}
	}
	return uniqSorted(out)
}

func (a *CollectAdapter) mergeItem(rec syncer.ChangeRecord, remote, local CollectItemSync, localRaw json.RawMessage, base *wbstore.SyncState, dec syncer.Decision, label string) (syncer.ApplyResult, error) {
	remHashes := collectFieldHashes(remote)
	locHashes := collectFieldHashes(local)
	newFields := a.remoteFieldHLCs(rec, remote)
	merged := remote
	keptLocal, collided := false, false
	for _, f := range collectItemFields {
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
		copyCollectField(&merged, local, f)
		newFields["h:"+f] = locHashes[f]
		if syncer.CompareHLC(locFHLC, newFields[f]) > 0 {
			newFields[f] = locFHLC
		}
	}
	baseTags, haveTags := "", false
	baseDerived, haveDerived := "", false
	if base != nil {
		baseTags, haveTags = base.FieldHLCs["set:tags"]
		baseDerived, haveDerived = base.FieldHLCs["set:derived"]
	}
	merged.TagIDs = mergeSet(splitSet(baseTags), haveTags, local.TagIDs, remote.TagIDs)
	merged.DerivedNotes = mergeSet(splitSet(baseDerived), haveDerived, local.DerivedNotes, remote.DerivedNotes)
	normalizeCollectPayload(&merged)
	newFields["set:tags"] = joinSet(merged.TagIDs)
	newFields["set:derived"] = joinSet(merged.DerivedNotes)

	if err := a.st.SyncUpsertCollectItem(rec.EntityID, merged); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *wbstore.SyncConflict
	if collided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModCollect, EntityType: "item", EntityID: rec.EntityID,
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

func (a *CollectAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "tag":
		if deleted {
			_ = a.st.SyncDeleteCollectTag(entityID)
			a.st.recordSyncChange("tag", entityID, true)
			return nil
		}
		var t CollectTagSync
		if err := json.Unmarshal(payload, &t); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCollectTag(entityID, t); err != nil {
			return err
		}
		a.st.recordSyncChange("tag", entityID, false)
	case "item":
		if deleted {
			_ = a.st.SyncDeleteCollectItem(entityID)
			a.st.recordSyncChange("item", entityID, true)
			return nil
		}
		var p CollectItemSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCollectItem(entityID, p); err != nil {
			return err
		}
		a.st.recordSyncChange("item", entityID, false)
	}
	return nil
}

func (a *CollectAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepTags := map[string]bool{}
	keepItems := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "tag":
			keepTags[rec.EntityID] = true
		case "item":
			keepItems[rec.EntityID] = true
		}
	}
	if _, ids, err := a.st.ListCollectItemsForSync(); err == nil {
		for _, id := range ids {
			if !keepItems[id] {
				_ = a.st.SyncDeleteCollectItem(id)
			}
		}
	}
	if _, ids, err := a.st.ListCollectTagsForSync(); err == nil {
		for _, id := range ids {
			if !keepTags[id] {
				_ = a.st.SyncDeleteCollectTag(id)
			}
		}
	}
	// Tags first so restored items find their tag rows.
	for _, pass := range []string{"tag", "item"} {
		for _, rec := range records {
			if rec.Deleted || rec.EntityType != pass {
				continue
			}
			var err error
			switch pass {
			case "tag":
				var t CollectTagSync
				if err = json.Unmarshal(rec.Payload, &t); err == nil {
					err = a.st.SyncUpsertCollectTag(rec.EntityID, t)
				}
			case "item":
				var p CollectItemSync
				if err = json.Unmarshal(rec.Payload, &p); err == nil {
					err = a.st.SyncUpsertCollectItem(rec.EntityID, p)
				}
			}
			if err != nil {
				res.Skipped++
				res.Warnings = append(res.Warnings, rec.EntityType+"/"+rec.EntityID+": "+err.Error())
				continue
			}
			res.Restored++
		}
	}
	a.st.RebuildCollectIndexes()
	return res, nil
}

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}
