package devtools

import (
	"context"
	"encoding/json"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// DevtoolsAdapter syncs HTTP collections, folders, requests (with field-group merge),
// environments and variables.
//
// Sensitive secrets (auth tokens/passwords and secret variables) are strictly gated by
// opts.IncludeCredentials: when OFF, exports redact secret values with has_secret=true and
// ApplyRemote preserves existing local secret values.
// Request history (devtools_http_history) is strictly excluded.
type DevtoolsAdapter struct {
	st *Store
	// LegacyGitHubRestore, when wired by a host distribution, restores legacy `github_settings`
	// records present in snapshots created before GitHub became its own sync module.
	LegacyGitHubRestore func(payload json.RawMessage) error
}

func NewDevtoolsAdapter(st *Store) *DevtoolsAdapter {
	return &DevtoolsAdapter{st: st}
}

func (a *DevtoolsAdapter) Module() string { return SyncModDevtools }

type dtCollectionPayload struct {
	Name           string       `json:"name"`
	DefaultHeaders []DevtoolsKV `json:"default_headers"`
	Auth           DevtoolsAuth `json:"auth"`
	Sort           int          `json:"sort"`
	CreatedAt      int64        `json:"created_at"`
}

type dtFolderPayload struct {
	CollectionID string `json:"collection_id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Sort         int    `json:"sort"`
}

type dtRequestPayload struct {
	CollectionID string                 `json:"collection_id"`
	FolderID     string                 `json:"folder_id"`
	Name         string                 `json:"name"`
	Method       string                 `json:"method"`
	URL          string                 `json:"url"`
	Params       []DevtoolsKV           `json:"params"`
	Headers      []DevtoolsKV           `json:"headers"`
	Body         DevtoolsRequestBody    `json:"body"`
	Auth         DevtoolsAuth           `json:"auth"`
	Options      DevtoolsRequestOptions `json:"options"`
	WS           *DevtoolsWS            `json:"ws,omitempty"`
	Sort         int                    `json:"sort"`
	FieldTS      map[string]int64       `json:"field_ts,omitempty"`
	CreatedAt    int64                  `json:"created_at"`
}

type dtEnvPayload struct {
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	CreatedAt int64  `json:"created_at"`
}

type dtVarPayload struct {
	Scope     string `json:"scope"`
	ScopeID   string `json:"scope_id"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	Secret    bool   `json:"secret"`
	HasSecret bool   `json:"has_secret,omitempty"`
	Enabled   bool   `json:"enabled"`
}

func makeSyncRec(entityType, entityID string, payload any) syncer.ChangeRecord {
	raw, hash := syncer.MarshalAndHash(payload)
	return syncer.ChangeRecord{
		EntityType: entityType,
		EntityID:   entityID,
		Payload:    raw,
		Hash:       hash,
	}
}

func dtRequestKind(entityType string) string {
	if entityType == "ws_request" {
		return DevtoolsKindWS
	}
	return ""
}

func redactAuth(a DevtoolsAuth, includeCreds bool) DevtoolsAuth {
	out := a
	if !includeCreds {
		if out.Secret != "" {
			out.HasSecret = true
		}
		out.Secret = ""
	}
	return out
}

func toDTCollectionPayload(c DevtoolsCollection, includeCreds bool) dtCollectionPayload {
	hdrs := c.DefaultHeaders
	if hdrs == nil {
		hdrs = []DevtoolsKV{}
	}
	return dtCollectionPayload{
		Name: c.Name, DefaultHeaders: hdrs, Auth: redactAuth(c.Auth, includeCreds),
		Sort: c.Sort, CreatedAt: c.CreatedAt,
	}
}

func toDTRequestPayload(r DevtoolsRequest, includeCreds bool) dtRequestPayload {
	p := r.Params
	if p == nil {
		p = []DevtoolsKV{}
	}
	h := r.Headers
	if h == nil {
		h = []DevtoolsKV{}
	}
	return dtRequestPayload{
		CollectionID: r.CollectionID, FolderID: r.FolderID, Name: r.Name, Method: r.Method, URL: r.URL,
		Params: p, Headers: h, Body: r.Body, Auth: redactAuth(r.Auth, includeCreds),
		Options: r.Options, WS: r.WS, Sort: r.Sort, FieldTS: r.FieldTS, CreatedAt: r.CreatedAt,
	}
}

func toDTVarPayload(v DevtoolsVar, includeCreds bool) dtVarPayload {
	val := v.Value
	hasSec := v.HasSecret
	if v.Secret && !includeCreds {
		if val != "" {
			hasSec = true
		}
		val = ""
	}
	return dtVarPayload{
		Scope: v.Scope, ScopeID: v.ScopeID, Key: v.Key, Value: val,
		Secret: v.Secret, HasSecret: hasSec, Enabled: v.Enabled,
	}
}

func (a *DevtoolsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	if cols, err := a.st.ListDevtoolsCollections(opts.IncludeCredentials); err == nil {
		for _, c := range cols {
			out = append(out, makeSyncRec("collection", c.ID, toDTCollectionPayload(c, opts.IncludeCredentials)))
		}
	}
	if folders, err := a.st.ListDevtoolsFolders(""); err == nil {
		for _, f := range folders {
			out = append(out, makeSyncRec("folder", f.ID, dtFolderPayload{
				CollectionID: f.CollectionID, ParentID: f.ParentID, Name: f.Name, Sort: f.Sort,
			}))
		}
	}
	if reqs, err := a.st.ListDevtoolsRequests(""); err == nil {
		for _, r := range reqs {
			if opts.IncludeCredentials {
				if full, err := a.st.GetDevtoolsRequest(r.ID, true); err == nil {
					r = *full
				}
			}
			out = append(out, makeSyncRec(r.SyncEntity(), r.ID, toDTRequestPayload(r, opts.IncludeCredentials)))
		}
	}
	if envs, err := a.st.ListDevtoolsEnvs(); err == nil {
		for _, e := range envs {
			out = append(out, makeSyncRec("env", e.ID, dtEnvPayload{Name: e.Name, Sort: e.Sort, CreatedAt: e.CreatedAt}))
		}
	}
	if vars, err := a.st.ListDevtoolsVars("", "", opts.IncludeCredentials); err == nil {
		for _, v := range vars {
			out = append(out, makeSyncRec("var", v.ID, toDTVarPayload(v, opts.IncludeCredentials)))
		}
	}
	return out, nil
}

func (a *DevtoolsAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "collection":
		c, err := a.st.GetDevtoolsCollection(entityID, opts.IncludeCredentials)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeSyncRec("collection", c.ID, toDTCollectionPayload(*c, opts.IncludeCredentials))
		return &r, nil
	case "folder":
		f, err := a.st.GetDevtoolsFolder(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeSyncRec("folder", f.ID, dtFolderPayload{CollectionID: f.CollectionID, ParentID: f.ParentID, Name: f.Name, Sort: f.Sort})
		return &r, nil
	case "request", "ws_request":
		req, err := a.st.GetDevtoolsRequest(entityID, opts.IncludeCredentials)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeSyncRec(req.SyncEntity(), req.ID, toDTRequestPayload(*req, opts.IncludeCredentials))
		return &r, nil
	case "env":
		e, err := a.st.GetDevtoolsEnv(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeSyncRec("env", e.ID, dtEnvPayload{Name: e.Name, Sort: e.Sort, CreatedAt: e.CreatedAt})
		return &r, nil
	case "var":
		v, err := a.st.GetDevtoolsVar(entityID, opts.IncludeCredentials)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeSyncRec("var", v.ID, toDTVarPayload(*v, opts.IncludeCredentials))
		return &r, nil
	}
	return nil, nil
}

func (a *DevtoolsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "collection":
		var p dtCollectionPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModDevtools, EntityType: "collection", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsCollection(rec.EntityID, opts.IncludeCredentials)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toDTCollectionPayload(*cur, opts.IncludeCredentials)
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				updateSecret := opts.IncludeCredentials && p.Auth.Secret != ""
				err := a.st.SyncUpsertDevtoolsCollection(DevtoolsCollection{
					ID: rec.EntityID, Name: p.Name, DefaultHeaders: p.DefaultHeaders, Auth: p.Auth, Sort: p.Sort, CreatedAt: p.CreatedAt,
				}, updateSecret)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsCollection(rec.EntityID) },
		})

	case "folder":
		var p dtFolderPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModDevtools, EntityType: "folder", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsFolder(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := dtFolderPayload{CollectionID: cur.CollectionID, ParentID: cur.ParentID, Name: cur.Name, Sort: cur.Sort}
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertDevtoolsFolder(DevtoolsFolder{
					ID: rec.EntityID, CollectionID: p.CollectionID, ParentID: p.ParentID, Name: p.Name, Sort: p.Sort,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsFolder(rec.EntityID) },
		})

	case "request", "ws_request":
		var remote dtRequestPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &remote); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		local, err := a.st.GetDevtoolsRequest(rec.EntityID, opts.IncludeCredentials)
		if errors.Is(err, ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localRaw json.RawMessage
		var localHash, localLabel string
		if local != nil {
			lp := toDTRequestPayload(*local, opts.IncludeCredentials)
			localRaw, localHash = syncer.MarshalAndHash(lp)
			localLabel = local.Name
			if localLabel == "" {
				localLabel = local.Method + " " + local.URL
			}
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   local != nil,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: true,
		})
		label := localLabel
		if label == "" {
			label = remote.Name
			if label == "" {
				label = remote.Method + " " + remote.URL
			}
		}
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
			_ = a.st.SyncDeleteDevtoolsRequest(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModDevtools, EntityType: rec.EntityType, EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "local", Label: label,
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
			updateSecret := opts.IncludeCredentials && remote.Auth.Secret != ""
			err = a.st.SyncUpsertDevtoolsRequest(DevtoolsRequest{
				ID: rec.EntityID, Kind: dtRequestKind(rec.EntityType), WS: remote.WS, CollectionID: remote.CollectionID, FolderID: remote.FolderID,
				Name: remote.Name, Method: remote.Method, URL: remote.URL,
				Params: remote.Params, Headers: remote.Headers, Body: remote.Body,
				Auth: remote.Auth, Options: remote.Options, Sort: remote.Sort,
				FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
			}, updateSecret)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModDevtools, EntityType: rec.EntityType, EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "remote", Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			remoteHLCNewer := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
			merged, updateSec, collided := mergeDevtoolsRequest(*local, remote, opts.IncludeCredentials, remoteHLCNewer)
			if err := a.st.SyncUpsertDevtoolsRequest(merged, updateSec); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if collided {
				winner := "local"
				if remoteHLCNewer {
					winner = "remote"
				}
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModDevtools, EntityType: rec.EntityType, EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			mergedHash, _ := syncer.CanonicalHash(toDTRequestPayload(merged, opts.IncludeCredentials))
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
				Conflict:     conf,
				NotifyChange: true,
			}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil

	case "env":
		var p dtEnvPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModDevtools, EntityType: "env", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsEnv(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := dtEnvPayload{Name: cur.Name, Sort: cur.Sort, CreatedAt: cur.CreatedAt}
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertDevtoolsEnv(DevtoolsEnv{ID: rec.EntityID, Name: p.Name, Sort: p.Sort, CreatedAt: p.CreatedAt})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsEnv(rec.EntityID) },
		})

	case "var":
		var p dtVarPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModDevtools, EntityType: "var", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsVar(rec.EntityID, opts.IncludeCredentials)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toDTVarPayload(*cur, opts.IncludeCredentials)
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Key, nil
			},
			RemoteLabel: func() string { return p.Key },
			ApplyRemote: func() (bool, error) {
				updateSecret := !p.Secret || (opts.IncludeCredentials && p.Value != "")
				err := a.st.SyncUpsertDevtoolsVar(DevtoolsVar{
					ID: rec.EntityID, Scope: p.Scope, ScopeID: p.ScopeID, Key: p.Key,
					Value: p.Value, Secret: p.Secret, HasSecret: p.HasSecret, Enabled: p.Enabled,
				}, updateSecret)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsVar(rec.EntityID) },
		})

	case "github_settings":
		// Moved to the github module. Records of devices that still run an older version are ignored
		// (not applied, no sync_state row), so they neither overwrite settings nor become tombstones.
		return syncer.ApplyResult{}, nil
	}
	return syncer.ApplyResult{}, nil
}

func mergeDevtoolsRequest(local DevtoolsRequest, remote dtRequestPayload, includeCreds, remoteHLCNewer bool) (DevtoolsRequest, bool, bool) {
	out := local
	mergedTS := map[string]int64{}
	for k, v := range local.FieldTS {
		mergedTS[k] = v
	}
	collided := false
	pick := func(group string, differs bool) bool {
		rt := remote.FieldTS[group]
		lt := local.FieldTS[group]
		if differs && rt > 0 && lt > 0 {
			collided = true
		}
		if rt > lt || (rt == lt && differs && remoteHLCNewer) {
			if rt > mergedTS[group] {
				mergedTS[group] = rt
			}
			return true
		}
		return false
	}
	metaDiff := local.Name != remote.Name || local.Method != remote.Method || local.URL != remote.URL || local.FolderID != remote.FolderID || local.CollectionID != remote.CollectionID
	if pick("meta", metaDiff) {
		out.Name, out.Method, out.URL, out.FolderID, out.CollectionID = remote.Name, remote.Method, remote.URL, remote.FolderID, remote.CollectionID
	}
	lpH, _ := syncer.CanonicalHash(local.Params)
	rpH, _ := syncer.CanonicalHash(remote.Params)
	if pick("params", lpH != rpH) {
		out.Params = remote.Params
	}
	lhH, _ := syncer.CanonicalHash(local.Headers)
	rhH, _ := syncer.CanonicalHash(remote.Headers)
	if pick("headers", lhH != rhH) {
		out.Headers = remote.Headers
	}
	lbH, _ := syncer.CanonicalHash(local.Body)
	rbH, _ := syncer.CanonicalHash(remote.Body)
	if pick("body", lbH != rbH) {
		out.Body = remote.Body
	}
	updateSec := false
	laH, _ := syncer.CanonicalHash(redactAuth(local.Auth, includeCreds))
	raH, _ := syncer.CanonicalHash(redactAuth(remote.Auth, includeCreds))
	if pick("auth", laH != raH) {
		out.Auth = remote.Auth
		updateSec = includeCreds && remote.Auth.Secret != ""
	}
	loH, _ := syncer.CanonicalHash(local.Options)
	roH, _ := syncer.CanonicalHash(remote.Options)
	if pick("options", loH != roH) {
		out.Options = remote.Options
	}
	if local.Kind == DevtoolsKindWS {
		lwH, _ := syncer.CanonicalHash(local.WS)
		rwH, _ := syncer.CanonicalHash(remote.WS)
		if pick("ws", lwH != rwH) {
			out.WS = remote.WS
		}
	}
	out.FieldTS = mergedTS
	return out, updateSec, collided
}

func (a *DevtoolsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "collection":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsCollection(entityID)
			a.st.RecordSyncChange(SyncModDevtools, "collection", entityID, true)
			return nil
		}
		var p dtCollectionPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsCollection(DevtoolsCollection{
			ID: entityID, Name: p.Name, DefaultHeaders: p.DefaultHeaders, Auth: p.Auth, Sort: p.Sort, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.Auth.Secret != ""); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModDevtools, "collection", entityID, false)
		return nil
	case "folder":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsFolder(entityID)
			a.st.RecordSyncChange(SyncModDevtools, "folder", entityID, true)
			return nil
		}
		var p dtFolderPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsFolder(DevtoolsFolder{
			ID: entityID, CollectionID: p.CollectionID, ParentID: p.ParentID, Name: p.Name, Sort: p.Sort,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModDevtools, "folder", entityID, false)
		return nil
	case "request", "ws_request":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsRequest(entityID)
			a.st.RecordSyncChange(SyncModDevtools, entityType, entityID, true)
			return nil
		}
		var p dtRequestPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsRequest(DevtoolsRequest{
			ID: entityID, Kind: dtRequestKind(entityType), WS: p.WS, CollectionID: p.CollectionID, FolderID: p.FolderID,
			Name: p.Name, Method: p.Method, URL: p.URL,
			Params: p.Params, Headers: p.Headers, Body: p.Body,
			Auth: p.Auth, Options: p.Options, Sort: p.Sort,
			FieldTS: p.FieldTS, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.Auth.Secret != ""); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModDevtools, entityType, entityID, false)
		return nil
	case "env":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsEnv(entityID)
			a.st.RecordSyncChange(SyncModDevtools, "env", entityID, true)
			return nil
		}
		var p dtEnvPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsEnv(DevtoolsEnv{ID: entityID, Name: p.Name, Sort: p.Sort, CreatedAt: p.CreatedAt}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModDevtools, "env", entityID, false)
		return nil
	case "var":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsVar(entityID)
			a.st.RecordSyncChange(SyncModDevtools, "var", entityID, true)
			return nil
		}
		var p dtVarPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		updateSecret := !p.Secret || (opts.IncludeCredentials && p.Value != "")
		if err := a.st.SyncUpsertDevtoolsVar(DevtoolsVar{
			ID: entityID, Scope: p.Scope, ScopeID: p.ScopeID, Key: p.Key,
			Value: p.Value, Secret: p.Secret, HasSecret: p.HasSecret, Enabled: p.Enabled,
		}, updateSecret); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModDevtools, "var", entityID, false)
		return nil
	}
	return nil
}

func (a *DevtoolsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepCols := map[string]bool{}
	keepEnvs := map[string]bool{}
	keepVars := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "collection":
			keepCols[rec.EntityID] = true
		case "env":
			keepEnvs[rec.EntityID] = true
		case "var":
			keepVars[rec.EntityID] = true
		}
	}
	// Only remove rows absent from the snapshot so existing rows keep local secrets when IncludeCredentials is false.
	if cols, err := a.st.ListDevtoolsCollections(false); err == nil {
		for _, c := range cols {
			if !keepCols[c.ID] {
				_ = a.st.SyncDeleteDevtoolsCollection(c.ID)
			}
		}
	}
	if envs, err := a.st.ListDevtoolsEnvs(); err == nil {
		for _, e := range envs {
			if !keepEnvs[e.ID] {
				_ = a.st.SyncDeleteDevtoolsEnv(e.ID)
			}
		}
	}
	if vars, err := a.st.ListDevtoolsVars("", "", false); err == nil {
		for _, v := range vars {
			if !keepVars[v.ID] {
				_ = a.st.SyncDeleteDevtoolsVar(v.ID)
			}
		}
	}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		if rec.EntityType == "github_settings" {
			// Backup made before GitHub became its own module: delegate if host wired a bridge.
			if a.LegacyGitHubRestore != nil {
				if a.LegacyGitHubRestore(rec.Payload) != nil {
					res.Skipped++
				} else {
					res.Restored++
				}
			} else {
				res.Skipped++
			}
			continue
		}
		if _, err := a.ApplyRemote(ctx, rec, nil, opts); err != nil {
			res.Skipped++
		} else {
			res.Restored++
		}
	}
	return res, nil
}
