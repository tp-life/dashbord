package adapters

import (
	"context"
	"encoding/json"
	"errors"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// GitHubAdapter syncs the GitHub module: watch settings (LWW) and the user's star metadata.
// Star metadata merges per field (see CollectAdapter for the FieldHLCs scheme); tags merge as a set.
//
// Excluded: the star list, inbox and API caches in cache.db (fetched again from GitHub) and the
// GitHub credentials (part of preferences).
type GitHubAdapter struct {
	st *store.Store
}

func NewGitHubAdapter(st *store.Store) *GitHubAdapter { return &GitHubAdapter{st: st} }

func (a *GitHubAdapter) Module() string { return store.SyncModGitHub }

var ghStarFields = []string{"full_name", "note", "watch"}

func ghStarHashes(p store.GitHubStarMeta) map[string]string {
	h := func(v any) string { s, _ := syncer.CanonicalHash(v); return s }
	return map[string]string{"full_name": h(p.FullName), "note": h(p.Note), "watch": h(p.Watch)}
}

func copyGHStarField(dst *store.GitHubStarMeta, src store.GitHubStarMeta, f string) {
	switch f {
	case "full_name":
		dst.FullName = src.FullName
	case "note":
		dst.Note = src.Note
	case "watch":
		dst.Watch = src.Watch
	}
}

func (a *GitHubAdapter) starRecord(p store.GitHubStarMeta) syncer.ChangeRecord {
	id := store.GitHubStarSyncID(p.RepoID)
	p.Tags = store.NormalizeGitHubTags(p.Tags)
	raw, hash := marshalAndHash(p)
	prev, _ := a.st.GetSyncState(store.SyncModGitHub, "star", id)
	fields := map[string]string{"set:tags": joinSet(p.Tags)}
	for f, h := range ghStarHashes(p) {
		fields["h:"+f] = h
		switch {
		case prev == nil || prev.FieldHLCs["h:"+f] != h:
			fields[f] = "" // changed: takes the record's HLC
		case prev.FieldHLCs[f] != "":
			fields[f] = prev.FieldHLCs[f]
		default:
			fields[f] = prev.BaseHLC
		}
	}
	return syncer.ChangeRecord{EntityType: "star", EntityID: id, Hash: hash, Payload: raw, FieldHLCs: fields}
}

func remoteGHStarFields(rec syncer.ChangeRecord, p store.GitHubStarMeta) map[string]string {
	out := map[string]string{"set:tags": joinSet(p.Tags)}
	for f, h := range ghStarHashes(p) {
		out["h:"+f] = h
		if out[f] = rec.FieldHLCs[f]; out[f] == "" {
			out[f] = rec.HLC
		}
	}
	return out
}

func (a *GitHubAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	cfg, err := a.st.GetGitHubWatchSettings()
	if err != nil {
		return nil, err
	}
	metas, err := a.st.ListGitHubStarMeta()
	if err != nil {
		return nil, err
	}
	out := []syncer.ChangeRecord{makeRec("settings", store.GitHubSettingsEntityID, cfg)}
	for _, p := range metas {
		out = append(out, a.starRecord(p))
	}
	return out, nil
}

func (a *GitHubAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "settings":
		cfg, err := a.st.GetGitHubWatchSettings()
		if err != nil {
			return nil, err
		}
		r := makeRec("settings", store.GitHubSettingsEntityID, cfg)
		return &r, nil
	case "star":
		p, err := a.st.GetGitHubStarMeta(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := a.starRecord(*p)
		return &r, nil
	}
	return nil, nil
}

// parseGHStar decodes a payload and checks that it belongs to the entity it claims to be.
func parseGHStar(id string, payload json.RawMessage) (store.GitHubStarMeta, error) {
	var p store.GitHubStarMeta
	if err := json.Unmarshal(payload, &p); err != nil {
		return p, err
	}
	if p.RepoID <= 0 || store.GitHubStarSyncID(p.RepoID) != id {
		return p, errors.New("Star 记录与仓库 ID 不符")
	}
	p.Tags = store.NormalizeGitHubTags(p.Tags)
	return p, nil
}

func (a *GitHubAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "settings":
		return a.applySettings(rec, base, opts)
	case "star":
		return a.applyStar(rec, base, opts)
	}
	return syncer.ApplyResult{}, nil
}

func (a *GitHubAdapter) applySettings(rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var cfg store.GitHubWatchSettings
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	return applyStandardLWW(lwwEntitySpec{
		Module: store.SyncModGitHub, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			cur, err := a.st.GetGitHubWatchSettings()
			if err != nil {
				return false, "", nil, "", err
			}
			raw, h := marshalAndHash(cur)
			return true, h, raw, "GitHub 关注设置", nil
		},
		RemoteLabel: func() string { return "GitHub 关注设置" },
		ApplyRemote: func() (bool, error) {
			err := a.st.SyncSaveGitHubWatchSettings(cfg)
			return err == nil, err
		},
	})
}

func (a *GitHubAdapter) applyStar(rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var remote store.GitHubStarMeta
	if !rec.Deleted {
		var err error
		if remote, err = parseGHStar(rec.EntityID, rec.Payload); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	local, err := a.st.GetGitHubStarMeta(rec.EntityID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return syncer.ApplyResult{}, err
	}
	var localRaw json.RawMessage
	var localHash string
	label := remote.FullName
	if local != nil {
		localRaw, localHash = marshalAndHash(*local)
		label = local.FullName
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: local != nil, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	conflict := func(kind, winner string) *store.SyncConflict {
		var remRaw json.RawMessage
		if !rec.Deleted {
			remRaw = rec.Payload
		}
		return syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: store.SyncModGitHub, EntityType: "star", EntityID: rec.EntityID, Kind: kind, Winner: winner, Label: label,
			LocalPayload: localRaw, RemotePayload: remRaw, LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
	}
	recHash := rec.Hash
	if rec.Deleted {
		recHash = "deleted"
	}
	switch dec.Kind {
	case syncer.DecisionConverge:
		res := syncer.ApplyResult{Applied: true, NewHash: recHash, NewHLC: dec.BestHLC}
		if !rec.Deleted {
			res.NewFieldHLCs = remoteGHStarFields(rec, remote)
		}
		return res, nil
	case syncer.DecisionDeleteLocal:
		if err := a.st.SyncDeleteGitHubStarMeta(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: recHash, NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		res := syncer.ApplyResult{NeedsPush: true, NewHash: recHash, NewHLC: rec.HLC}
		if dec.Conflict {
			res.Conflict = conflict(dec.ConflictKind, "local")
		}
		return res, nil
	case syncer.DecisionApplyRemote:
		if err := a.st.SyncUpsertGitHubStarMeta(remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		res := syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: remoteGHStarFields(rec, remote), NotifyChange: true}
		if dec.Conflict {
			res.Conflict = conflict(dec.ConflictKind, "remote")
		}
		return res, nil
	case syncer.DecisionMerge:
		merged, fields, collided, winner := mergeGHStar(rec, remote, *local, base, dec.LocalHLC)
		if err := a.st.SyncUpsertGitHubStarMeta(merged); err != nil {
			return syncer.ApplyResult{}, err
		}
		hash, _ := syncer.CanonicalHash(merged)
		res := syncer.ApplyResult{Applied: true, NeedsPush: hash != rec.Hash, NewHash: rec.Hash, NewHLC: dec.BestHLC, NewFieldHLCs: fields, NotifyChange: true}
		if collided {
			res.Conflict = conflict("field_conflict", winner)
		}
		return res, nil
	}
	return syncer.ApplyResult{}, nil
}

func mergeGHStar(rec syncer.ChangeRecord, remote, local store.GitHubStarMeta, base *store.SyncState, localHLC string) (merged store.GitHubStarMeta, fields map[string]string, collided bool, winner string) {
	merged, winner = remote, "remote"
	fields = remoteGHStarFields(rec, remote)
	var baseFields map[string]string
	if base != nil {
		baseFields = base.FieldHLCs
	}
	locH, remH := ghStarHashes(local), ghStarHashes(remote)
	for _, f := range ghStarFields {
		if locH[f] == remH[f] {
			continue
		}
		bh := baseFields["h:"+f]
		if bh != "" && locH[f] == bh {
			continue // only the remote side changed it
		}
		fhlc := localHLC
		if base != nil && !base.LocalDirty && baseFields[f] != "" {
			fhlc = baseFields[f]
		}
		if bh == "" || remH[f] != bh { // both sides changed it
			collided = collided || f != "full_name" // a rename is not an edit conflict
			if syncer.CompareHLC(fields[f], fhlc) >= 0 {
				continue
			}
			winner = "local"
		}
		copyGHStarField(&merged, local, f)
		fields["h:"+f] = locH[f]
		if syncer.CompareHLC(fhlc, fields[f]) > 0 {
			fields[f] = fhlc
		}
	}
	baseTags, have := baseFields["set:tags"]
	merged.Tags = store.NormalizeGitHubTags(mergeSet(splitSet(baseTags), have, local.Tags, remote.Tags))
	fields["set:tags"] = joinSet(merged.Tags)
	return merged, fields, collided, winner
}

func (a *GitHubAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "settings":
		var cfg store.GitHubWatchSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		return a.st.SaveGitHubWatchSettings(cfg)
	case "star":
		if deleted {
			if err := a.st.SyncDeleteGitHubStarMeta(entityID); err != nil {
				return err
			}
		} else {
			p, err := parseGHStar(entityID, payload)
			if err != nil {
				return err
			}
			if err := a.st.SyncUpsertGitHubStarMeta(p); err != nil {
				return err
			}
		}
		a.st.RecordSyncChange(store.SyncModGitHub, "star", entityID, deleted)
	}
	return nil
}

// RestoreSnapshot replaces the module's data with the snapshot.
func (a *GitHubAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	metas, err := a.st.ListGitHubStarMeta()
	if err != nil {
		return res, err
	}
	for _, p := range metas {
		if err := a.st.SyncDeleteGitHubStarMeta(store.GitHubStarSyncID(p.RepoID)); err != nil {
			return res, err
		}
	}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		var err error
		switch rec.EntityType {
		case "settings":
			var cfg store.GitHubWatchSettings
			if err = json.Unmarshal(rec.Payload, &cfg); err == nil {
				err = a.st.SyncSaveGitHubWatchSettings(cfg)
			}
		case "star":
			var p store.GitHubStarMeta
			if p, err = parseGHStar(rec.EntityID, rec.Payload); err == nil {
				err = a.st.SyncUpsertGitHubStarMeta(p)
			}
		default:
			continue
		}
		if err != nil {
			res.Skipped++
		} else {
			res.Restored++
		}
	}
	return res, nil
}
