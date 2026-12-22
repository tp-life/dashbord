package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"
)

/*
 * ModuleDataAdapter syncs Tier 2 structured collections (`module_records`, sync module "module_data"):
 *
 *   - EntityType: "record"
 *   - EntityID:   store.ModuleRecordSyncID(moduleID, collection, id) (deterministic UUIDv5, AGENTS.md #1)
 *   - Merge:      Top-level JSON field-level HLC merge! Concurrent offline edits to disjoint top-level
 *                 keys (e.g. Device A updates "progress" while Device B updates "notes") merge
 *                 losslessly without conflict copies. Same-key collisions resolve deterministically
 *                 via CompareHLC and log a `field_conflict` entry in the Conflict Center.
 *   - Secrets:    `sealed_secret` travels only when `opts.IncludeCredentials` (`sync_credentials`) is true;
 *                 when false, `redacted_secrets: true` is exported and never overwrites local secrets.
 *   - Anti-loop:  Uses `SyncUpsertModuleRecord` / `SyncDeleteModuleRecord` so replay never re-triggers
 *                 `RecordSyncChange` (0-byte second sync, AGENTS.md #2).
 */

type ModuleDataAdapter struct {
	st *store.Store
}

func NewModuleDataAdapter(st *store.Store) *ModuleDataAdapter {
	_ = st.EnsureModuleRecordsSchema()
	return &ModuleDataAdapter{st: st}
}

func (a *ModuleDataAdapter) Module() string { return store.SyncModModuleData }

type moduleRecordPayload struct {
	ModuleID        string            `json:"module_id"`
	Collection      string            `json:"collection"`
	ID              string            `json:"id"`
	Data            json.RawMessage   `json:"data"`
	Secrets         map[string]string `json:"secrets,omitempty"`
	RedactedSecrets bool              `json:"redacted_secrets,omitempty"`
	IdxStr1         string            `json:"idx_str_1,omitempty"`
	IdxStr2         string            `json:"idx_str_2,omitempty"`
	IdxNum1         float64           `json:"idx_num_1,omitempty"`
	SearchText      string            `json:"search_text,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
}

const (
	metaGroupKey    = "__meta"
	secretsGroupKey = "__secrets"
)

func topFieldHashes(pl moduleRecordPayload) (map[string]string, map[string]json.RawMessage) {
	hashes := map[string]string{}
	_, fields, err := store.NormalizeJSONDocument(pl.Data)
	if err != nil {
		fields = map[string]json.RawMessage{}
	}
	for k, rawVal := range fields {
		h, _ := syncer.CanonicalHash(rawVal)
		hashes[k] = h
	}
	metaObj := map[string]any{
		"s1": pl.IdxStr1,
		"s2": pl.IdxStr2,
		"n1": pl.IdxNum1,
		"st": pl.SearchText,
	}
	mh, _ := syncer.CanonicalHash(metaObj)
	hashes[metaGroupKey] = mh
	if !pl.RedactedSecrets {
		secMap := pl.Secrets
		if secMap == nil {
			secMap = map[string]string{}
		}
		sh, _ := syncer.CanonicalHash(secMap)
		hashes[secretsGroupKey] = sh
	}
	return hashes, fields
}

func (a *ModuleDataAdapter) buildFieldHLCs(entityID string, rec store.ModuleRecord, pl moduleRecordPayload) map[string]string {
	curHashes, _ := topFieldHashes(pl)
	out := map[string]string{}
	prev, _ := a.st.GetSyncState(store.SyncModModuleData, "record", entityID)

	keys := make([]string, 0, len(curHashes))
	for k := range curHashes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		out["h:"+k] = curHashes[k]
		if prev != nil && prev.FieldHLCs["h:"+k] == curHashes[k] {
			if v := prev.FieldHLCs[k]; v != "" {
				out[k] = v
			} else {
				out[k] = prev.BaseHLC
			}
			continue
		}
		if k != metaGroupKey {
			if v := rec.FieldHLCs[k]; v != "" {
				out[k] = v
				continue
			}
		}
		out[k] = "" // stamped with push record HLC
	}
	return out
}

func (a *ModuleDataAdapter) exportOne(r store.ModuleRecord, includeCreds bool) syncer.ChangeRecord {
	normData, _, err := store.NormalizeJSONDocument(r.Data)
	if err != nil {
		normData = json.RawMessage(`{}`)
	}
	pl := moduleRecordPayload{
		ModuleID:   r.ModuleID,
		Collection: r.Collection,
		ID:         r.ID,
		Data:       normData,
		IdxStr1:    r.IdxStr1,
		IdxStr2:    r.IdxStr2,
		IdxNum1:    r.IdxNum1,
		SearchText: r.SearchText,
		CreatedAt:  r.CreatedAt.UTC().Truncate(time.Millisecond),
	}
	if len(r.Secrets) > 0 {
		if includeCreds {
			pl.Secrets = r.Secrets
		} else {
			pl.RedactedSecrets = true
		}
	}
	raw, _ := json.Marshal(pl)
	h, _ := syncer.CanonicalHash(pl)
	entityID := store.ModuleRecordSyncID(r.ModuleID, r.Collection, r.ID)
	return syncer.ChangeRecord{
		EntityType: "record",
		EntityID:   entityID,
		Hash:       h,
		Payload:    raw,
		FieldHLCs:  a.buildFieldHLCs(entityID, r, pl),
	}
}

func (a *ModuleDataAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	list, err := a.st.ListSyncedModuleRecords()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(list))
	for _, r := range list {
		out = append(out, a.exportOne(r, opts.IncludeCredentials))
	}
	return out, nil
}

func (a *ModuleDataAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType != "record" {
		return nil, nil
	}
	rec, err := a.st.FindModuleRecordBySyncID(entityID, true)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cr := a.exportOne(*rec, opts.IncludeCredentials)
	return &cr, nil
}

func validRecordPayload(p moduleRecordPayload, entityID string) bool {
	return p.ModuleID != "" && p.Collection != "" && p.ID != "" &&
		store.ModuleRecordSyncID(p.ModuleID, p.Collection, p.ID) == entityID
}

func toStoreRecord(p moduleRecordPayload, fieldHLCs map[string]string, updatedAt time.Time) store.ModuleRecord {
	cleanHLCs := map[string]string{}
	for k, v := range fieldHLCs {
		if len(k) > 2 && k[:2] == "h:" {
			continue
		}
		if k != metaGroupKey && v != "" {
			cleanHLCs[k] = v
		}
	}
	return store.ModuleRecord{
		ModuleID:   p.ModuleID,
		Collection: p.Collection,
		ID:         p.ID,
		Data:       p.Data,
		Secrets:    p.Secrets,
		IdxStr1:    p.IdxStr1,
		IdxStr2:    p.IdxStr2,
		IdxNum1:    p.IdxNum1,
		SearchText: p.SearchText,
		LocalOnly:  false,
		FieldHLCs:  cleanHLCs,
		CreatedAt:  p.CreatedAt,
		UpdatedAt:  updatedAt,
	}
}

func stampRemoteFieldHLCs(rem moduleRecordPayload, rec syncer.ChangeRecord) map[string]string {
	remHashes, _ := topFieldHashes(rem)
	out := map[string]string{}
	for k, h := range remHashes {
		v := rec.FieldHLCs[k]
		if v == "" {
			v = rec.HLC
		}
		out[k] = v
		out["h:"+k] = h
	}
	return out
}

func (a *ModuleDataAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType != "record" {
		return syncer.ApplyResult{Applied: false}, nil
	}

	var rem moduleRecordPayload
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		if !validRecordPayload(rem, rec.EntityID) {
			return syncer.ApplyResult{Applied: false}, nil
		}
	}

	var local *store.ModuleRecord
	if !rec.Deleted {
		r, err := a.st.GetModuleRecord(rem.ModuleID, rem.Collection, rem.ID, true)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		local = r
	} else {
		r, err := a.st.FindModuleRecordBySyncID(rec.EntityID, true)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		local = r
	}

	// Never clobber a machine-local collection entry.
	if local != nil && local.LocalOnly {
		return syncer.ApplyResult{Applied: false}, nil
	}

	var localRaw json.RawMessage
	var localHash, label string
	if local != nil {
		exp := a.exportOne(*local, opts.IncludeCredentials && !rem.RedactedSecrets)
		localRaw = exp.Payload
		localHash = exp.Hash
		label = local.ModuleID + "/" + local.Collection + "/" + local.ID
	} else if !rec.Deleted {
		label = rem.ModuleID + "/" + rem.Collection + "/" + rem.ID
	} else {
		label = "record/" + rec.EntityID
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
		if local != nil {
			if err := a.st.SyncDeleteModuleRecord(local.ModuleID, local.Collection, local.ID); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil

	case syncer.DecisionKeepLocal:
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModModuleData, EntityType: "record", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "local", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		baseHash := rec.Hash
		if rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil

	case syncer.DecisionApplyRemote:
		newFields := stampRemoteFieldHLCs(rem, rec)
		incCreds := opts.IncludeCredentials && !rem.RedactedSecrets
		if err := a.st.SyncUpsertModuleRecord(toStoreRecord(rem, newFields, syncer.RecordTime(rec)), incCreds); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModModuleData, EntityType: "record", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NewFieldHLCs: newFields,
			Conflict:     conf,
			NotifyChange: true,
		}, nil

	case syncer.DecisionMerge:
		return a.mergeRecord(rec, rem, local, localRaw, label, base, dec, opts)
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// mergeRecord performs top-level JSON field-level three-way HLC merge between `local` and `rem`.
func (a *ModuleDataAdapter) mergeRecord(
	rec syncer.ChangeRecord,
	rem moduleRecordPayload,
	local *store.ModuleRecord,
	localRaw json.RawMessage,
	label string,
	base *store.SyncState,
	dec syncer.Decision,
	opts syncer.ApplyOpts,
) (syncer.ApplyResult, error) {
	if local == nil {
		newFields := stampRemoteFieldHLCs(rem, rec)
		incCreds := opts.IncludeCredentials && !rem.RedactedSecrets
		if err := a.st.SyncUpsertModuleRecord(toStoreRecord(rem, newFields, syncer.RecordTime(rec)), incCreds); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, NotifyChange: true}, nil
	}

	remHashes, remFields := topFieldHashes(rem)
	locExp := a.exportOne(*local, opts.IncludeCredentials && !rem.RedactedSecrets)
	var locPl moduleRecordPayload
	_ = json.Unmarshal(locExp.Payload, &locPl)
	locHashes, locFields := topFieldHashes(locPl)

	allKeysMap := map[string]bool{}
	for k := range remFields {
		allKeysMap[k] = true
	}
	for k := range locFields {
		allKeysMap[k] = true
	}
	allKeys := make([]string, 0, len(allKeysMap))
	for k := range allKeysMap {
		allKeys = append(allKeys, k)
	}
	sort.Strings(allKeys)

	mergedMap := map[string]any{}
	newFields := map[string]string{}
	keptLocal := false
	sameFieldCollided := false

	resolveLocalFieldHLC := func(k string) string {
		if v := local.FieldHLCs[k]; v != "" {
			return v
		}
		if base != nil && !base.LocalDirty {
			if v := base.FieldHLCs[k]; v != "" {
				return v
			}
		}
		return dec.LocalHLC
	}

	for _, k := range allKeys {
		lh, lExists := locHashes[k]
		rh, rExists := remHashes[k]
		baseFieldHash := ""
		if base != nil {
			baseFieldHash = base.FieldHLCs["h:"+k]
		}

		remHLC := rec.FieldHLCs[k]
		if remHLC == "" {
			remHLC = rec.HLC
		}
		locHLC := resolveLocalFieldHLC(k)

		if lExists && rExists && lh == rh {
			var val any
			_ = json.Unmarshal(remFields[k], &val)
			mergedMap[k] = val
			best := remHLC
			if syncer.CompareHLC(locHLC, remHLC) > 0 {
				best = locHLC
			}
			newFields[k] = best
			newFields["h:"+k] = rh
			continue
		}

		localChanged := base == nil || lh != baseFieldHash
		remoteChanged := base == nil || rh != baseFieldHash

		takeLocal := false
		switch {
		case localChanged && !remoteChanged:
			takeLocal = true
			keptLocal = true
		case !localChanged && remoteChanged:
			takeLocal = false
		default:
			// Both devices modified (or added/removed) the exact same top-level field concurrently.
			sameFieldCollided = true
			if syncer.CompareHLC(locHLC, remHLC) > 0 {
				takeLocal = true
				keptLocal = true
			}
		}

		if takeLocal {
			if lExists {
				var val any
				_ = json.Unmarshal(locFields[k], &val)
				mergedMap[k] = val
				newFields[k] = locHLC
				newFields["h:"+k] = lh
			}
		} else {
			if rExists {
				var val any
				_ = json.Unmarshal(remFields[k], &val)
				mergedMap[k] = val
				newFields[k] = remHLC
				newFields["h:"+k] = rh
			}
		}
	}

	// Merge index metadata group (`__meta`).
	merged := rem
	if locHashes[metaGroupKey] != remHashes[metaGroupKey] {
		baseMeta := ""
		if base != nil {
			baseMeta = base.FieldHLCs["h:"+metaGroupKey]
		}
		locMetaChanged := base == nil || locHashes[metaGroupKey] != baseMeta
		remMetaChanged := base == nil || remHashes[metaGroupKey] != baseMeta
		remMetaHLC := rec.FieldHLCs[metaGroupKey]
		if remMetaHLC == "" {
			remMetaHLC = rec.HLC
		}
		if (locMetaChanged && !remMetaChanged) || (locMetaChanged && remMetaChanged && syncer.CompareHLC(dec.LocalHLC, remMetaHLC) > 0) {
			merged.IdxStr1 = locPl.IdxStr1
			merged.IdxStr2 = locPl.IdxStr2
			merged.IdxNum1 = locPl.IdxNum1
			merged.SearchText = locPl.SearchText
			keptLocal = true
		}
	}

	// Merge sealed secrets group (`__secrets`) when credentials sync is enabled and remote is unredacted.
	incCreds := opts.IncludeCredentials && !rem.RedactedSecrets
	if incCreds && locHashes[secretsGroupKey] != remHashes[secretsGroupKey] {
		baseSec := ""
		if base != nil {
			baseSec = base.FieldHLCs["h:"+secretsGroupKey]
		}
		locSecChanged := base == nil || baseSec == "" || locHashes[secretsGroupKey] != baseSec
		remSecChanged := base == nil || baseSec == "" || remHashes[secretsGroupKey] != baseSec
		remSecHLC := rec.FieldHLCs[secretsGroupKey]
		if remSecHLC == "" {
			remSecHLC = rec.HLC
		}
		locSecHLC := resolveLocalFieldHLC(secretsGroupKey)
		if (locSecChanged && !remSecChanged) || (locSecChanged && remSecChanged && syncer.CompareHLC(locSecHLC, remSecHLC) > 0) {
			merged.Secrets = locPl.Secrets
			newFields[secretsGroupKey] = locSecHLC
			keptLocal = true
		} else {
			newFields[secretsGroupKey] = remSecHLC
		}
	}

	mergedData, err := json.Marshal(mergedMap)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	normMerged, _, err := store.NormalizeJSONDocument(mergedData)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	merged.Data = normMerged
	if local.CreatedAt.Before(merged.CreatedAt) && !local.CreatedAt.IsZero() {
		merged.CreatedAt = local.CreatedAt.UTC().Truncate(time.Millisecond)
	}

	mergedHashes, _ := topFieldHashes(merged)
	newFields["h:"+metaGroupKey] = mergedHashes[metaGroupKey]
	if newFields[metaGroupKey] == "" {
		newFields[metaGroupKey] = dec.BestHLC
	}
	if sh, ok := mergedHashes[secretsGroupKey]; ok {
		newFields["h:"+secretsGroupKey] = sh
		if newFields[secretsGroupKey] == "" {
			newFields[secretsGroupKey] = dec.BestHLC
		}
	}

	if err := a.st.SyncUpsertModuleRecord(toStoreRecord(merged, newFields, time.Now().UTC()), incCreds); err != nil {
		return syncer.ApplyResult{}, err
	}

	var conf *store.SyncConflict
	if sameFieldCollided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: store.SyncModModuleData, EntityType: "record", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: label,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
	}

	mergedHash, _ := syncer.CanonicalHash(merged)
	needsPush := mergedHash != rec.Hash
	hash := mergedHash
	if needsPush {
		hash = rec.Hash
	}
	return syncer.ApplyResult{
		Applied:      true,
		NeedsPush:    needsPush,
		NewHash:      hash,
		NewHLC:       dec.BestHLC,
		NewFieldHLCs: newFields,
		Conflict:     conf,
		NotifyChange: true,
	}, nil
}

func (a *ModuleDataAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if entityType != "record" {
		return nil
	}
	if deleted {
		if cur, err := a.st.FindModuleRecordBySyncID(entityID, false); err == nil && cur != nil {
			_ = a.st.SyncDeleteModuleRecord(cur.ModuleID, cur.Collection, cur.ID)
		}
		a.st.RecordSyncChange(store.SyncModModuleData, "record", entityID, true)
		return nil
	}
	var p moduleRecordPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if err := a.st.SyncUpsertModuleRecord(toStoreRecord(p, nil, time.Now().UTC()), opts.IncludeCredentials && !p.RedactedSecrets); err != nil {
		return err
	}
	a.st.RecordSyncChange(store.SyncModModuleData, "record", store.ModuleRecordSyncID(p.ModuleID, p.Collection, p.ID), false)
	return nil
}

func (a *ModuleDataAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepSyncIDs := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "record" {
			continue
		}
		var p moduleRecordPayload
		if json.Unmarshal(rec.Payload, &p) != nil || !validRecordPayload(p, rec.EntityID) {
			res.Skipped++
			continue
		}
		incCreds := opts.IncludeCredentials && !p.RedactedSecrets
		if err := a.st.SyncUpsertModuleRecord(toStoreRecord(p, rec.FieldHLCs, syncer.RecordTime(rec)), incCreds); err != nil {
			res.Warnings = append(res.Warnings, "恢复结构化记录 "+p.ModuleID+"/"+p.Collection+"/"+p.ID+" 失败："+err.Error())
			continue
		}
		keepSyncIDs[rec.EntityID] = true
		res.Restored++
	}
	// Prune synced (non-local_only) records created after the snapshot so rollback restores exact state.
	if existing, err := a.st.ListSyncedModuleRecords(); err == nil {
		for _, r := range existing {
			sid := store.ModuleRecordSyncID(r.ModuleID, r.Collection, r.ID)
			if !keepSyncIDs[sid] {
				_ = a.st.SyncDeleteModuleRecord(r.ModuleID, r.Collection, r.ID)
			}
		}
	}
	return res, nil
}
