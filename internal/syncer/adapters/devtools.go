package adapters

import (
	"context"
	"encoding/json"
	"errors"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// DevtoolsAdapter syncs HTTP collections, folders, requests (with field-group merge),
// environments, variables, and GitHub inbox watch settings.
//
// Sensitive secrets (auth tokens/passwords and secret variables) are strictly gated by
// opts.IncludeCredentials: when OFF, exports redact secret values with has_secret=true and
// ApplyRemote preserves existing local secret values.
// Request history (devtools_http_history) and GitHub cache (cache.db) are strictly excluded.
type DevtoolsAdapter struct {
	st *store.Store
}

func NewDevtoolsAdapter(st *store.Store) *DevtoolsAdapter {
	return &DevtoolsAdapter{st: st}
}

func (a *DevtoolsAdapter) Module() string { return store.SyncModDevtools }

type dtCollectionPayload struct {
	Name           string             `json:"name"`
	DefaultHeaders []store.DevtoolsKV `json:"default_headers"`
	Auth           store.DevtoolsAuth `json:"auth"`
	Sort           int                `json:"sort"`
	CreatedAt      int64              `json:"created_at"`
}

type dtFolderPayload struct {
	CollectionID string `json:"collection_id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Sort         int    `json:"sort"`
}

type dtRequestPayload struct {
	CollectionID string                       `json:"collection_id"`
	FolderID     string                       `json:"folder_id"`
	Name         string                       `json:"name"`
	Method       string                       `json:"method"`
	URL          string                       `json:"url"`
	Params       []store.DevtoolsKV           `json:"params"`
	Headers      []store.DevtoolsKV           `json:"headers"`
	Body         store.DevtoolsRequestBody    `json:"body"`
	Auth         store.DevtoolsAuth           `json:"auth"`
	Options      store.DevtoolsRequestOptions `json:"options"`
	Sort         int                          `json:"sort"`
	FieldTS      map[string]int64             `json:"field_ts,omitempty"`
	CreatedAt    int64                        `json:"created_at"`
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

func redactAuth(a store.DevtoolsAuth, includeCreds bool) store.DevtoolsAuth {
	out := a
	if !includeCreds {
		if out.Secret != "" {
			out.HasSecret = true
		}
		out.Secret = ""
	}
	return out
}

func toDTCollectionPayload(c store.DevtoolsCollection, includeCreds bool) dtCollectionPayload {
	hdrs := c.DefaultHeaders
	if hdrs == nil {
		hdrs = []store.DevtoolsKV{}
	}
	return dtCollectionPayload{
		Name: c.Name, DefaultHeaders: hdrs, Auth: redactAuth(c.Auth, includeCreds),
		Sort: c.Sort, CreatedAt: c.CreatedAt,
	}
}

func toDTRequestPayload(r store.DevtoolsRequest, includeCreds bool) dtRequestPayload {
	p := r.Params
	if p == nil {
		p = []store.DevtoolsKV{}
	}
	h := r.Headers
	if h == nil {
		h = []store.DevtoolsKV{}
	}
	return dtRequestPayload{
		CollectionID: r.CollectionID, FolderID: r.FolderID, Name: r.Name, Method: r.Method, URL: r.URL,
		Params: p, Headers: h, Body: r.Body, Auth: redactAuth(r.Auth, includeCreds),
		Options: r.Options, Sort: r.Sort, FieldTS: r.FieldTS, CreatedAt: r.CreatedAt,
	}
}

func toDTVarPayload(v store.DevtoolsVar, includeCreds bool) dtVarPayload {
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
			out = append(out, makeRec("collection", c.ID, toDTCollectionPayload(c, opts.IncludeCredentials)))
		}
	}
	if folders, err := a.st.ListDevtoolsFolders(""); err == nil {
		for _, f := range folders {
			out = append(out, makeRec("folder", f.ID, dtFolderPayload{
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
			out = append(out, makeRec("request", r.ID, toDTRequestPayload(r, opts.IncludeCredentials)))
		}
	}
	if envs, err := a.st.ListDevtoolsEnvs(); err == nil {
		for _, e := range envs {
			out = append(out, makeRec("env", e.ID, dtEnvPayload{Name: e.Name, Sort: e.Sort, CreatedAt: e.CreatedAt}))
		}
	}
	if vars, err := a.st.ListDevtoolsVars("", "", opts.IncludeCredentials); err == nil {
		for _, v := range vars {
			out = append(out, makeRec("var", v.ID, toDTVarPayload(v, opts.IncludeCredentials)))
		}
	}
	if gh, err := a.st.GetDevtoolsGitHubSettings(); err == nil {
		out = append(out, makeRec("github_settings", "devtools_github", gh))
	}
	return out, nil
}

func (a *DevtoolsAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "collection":
		c, err := a.st.GetDevtoolsCollection(entityID, opts.IncludeCredentials)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("collection", c.ID, toDTCollectionPayload(*c, opts.IncludeCredentials))
		return &r, nil
	case "folder":
		f, err := a.st.GetDevtoolsFolder(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("folder", f.ID, dtFolderPayload{CollectionID: f.CollectionID, ParentID: f.ParentID, Name: f.Name, Sort: f.Sort})
		return &r, nil
	case "request":
		req, err := a.st.GetDevtoolsRequest(entityID, opts.IncludeCredentials)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("request", req.ID, toDTRequestPayload(*req, opts.IncludeCredentials))
		return &r, nil
	case "env":
		e, err := a.st.GetDevtoolsEnv(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("env", e.ID, dtEnvPayload{Name: e.Name, Sort: e.Sort, CreatedAt: e.CreatedAt})
		return &r, nil
	case "var":
		v, err := a.st.GetDevtoolsVar(entityID, opts.IncludeCredentials)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("var", v.ID, toDTVarPayload(*v, opts.IncludeCredentials))
		return &r, nil
	case "github_settings":
		gh, err := a.st.GetDevtoolsGitHubSettings()
		if err != nil {
			return nil, err
		}
		r := makeRec("github_settings", "devtools_github", gh)
		return &r, nil
	}
	return nil, nil
}

func (a *DevtoolsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "collection":
		var p dtCollectionPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModDevtools, EntityType: "collection", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsCollection(rec.EntityID, opts.IncludeCredentials)
				if errors.Is(err, store.ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toDTCollectionPayload(*cur, opts.IncludeCredentials)
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				updateSecret := opts.IncludeCredentials && p.Auth.Secret != ""
				err := a.st.SyncUpsertDevtoolsCollection(store.DevtoolsCollection{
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModDevtools, EntityType: "folder", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsFolder(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := dtFolderPayload{CollectionID: cur.CollectionID, ParentID: cur.ParentID, Name: cur.Name, Sort: cur.Sort}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertDevtoolsFolder(store.DevtoolsFolder{
					ID: rec.EntityID, CollectionID: p.CollectionID, ParentID: p.ParentID, Name: p.Name, Sort: p.Sort,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsFolder(rec.EntityID) },
		})

	case "request":
		var remote dtRequestPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &remote); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		local, err := a.st.GetDevtoolsRequest(rec.EntityID, opts.IncludeCredentials)
		if errors.Is(err, store.ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localRaw json.RawMessage
		var localHash, localLabel string
		if local != nil {
			lp := toDTRequestPayload(*local, opts.IncludeCredentials)
			localRaw, localHash = marshalAndHash(lp)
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
			var conf *store.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: store.SyncModDevtools, EntityType: "request", EntityID: rec.EntityID,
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
			err = a.st.SyncUpsertDevtoolsRequest(store.DevtoolsRequest{
				ID: rec.EntityID, CollectionID: remote.CollectionID, FolderID: remote.FolderID,
				Name: remote.Name, Method: remote.Method, URL: remote.URL,
				Params: remote.Params, Headers: remote.Headers, Body: remote.Body,
				Auth: remote.Auth, Options: remote.Options, Sort: remote.Sort,
				FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
			}, updateSecret)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *store.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: store.SyncModDevtools, EntityType: "request", EntityID: rec.EntityID,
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
			var conf *store.SyncConflict
			if collided {
				winner := "local"
				if remoteHLCNewer {
					winner = "remote"
				}
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: store.SyncModDevtools, EntityType: "request", EntityID: rec.EntityID,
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModDevtools, EntityType: "env", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsEnv(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := dtEnvPayload{Name: cur.Name, Sort: cur.Sort, CreatedAt: cur.CreatedAt}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertDevtoolsEnv(store.DevtoolsEnv{ID: rec.EntityID, Name: p.Name, Sort: p.Sort, CreatedAt: p.CreatedAt})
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModDevtools, EntityType: "var", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsVar(rec.EntityID, opts.IncludeCredentials)
				if errors.Is(err, store.ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toDTVarPayload(*cur, opts.IncludeCredentials)
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Key, nil
			},
			RemoteLabel: func() string { return p.Key },
			ApplyRemote: func() (bool, error) {
				updateSecret := !p.Secret || (opts.IncludeCredentials && p.Value != "")
				err := a.st.SyncUpsertDevtoolsVar(store.DevtoolsVar{
					ID: rec.EntityID, Scope: p.Scope, ScopeID: p.ScopeID, Key: p.Key,
					Value: p.Value, Secret: p.Secret, HasSecret: p.HasSecret, Enabled: p.Enabled,
				}, updateSecret)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteDevtoolsVar(rec.EntityID) },
		})

	case "github_settings":
		var cfg store.DevtoolsGitHubSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModDevtools, EntityType: "github_settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetDevtoolsGitHubSettings()
				if err != nil {
					return false, "", nil, "GitHub 关注设置", nil
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "GitHub 关注设置", nil
			},
			RemoteLabel: func() string { return "GitHub 关注设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveDevtoolsGitHubSettings(cfg)
				return err == nil, err
			},
		})
	}
	return syncer.ApplyResult{}, nil
}

func mergeDevtoolsRequest(local store.DevtoolsRequest, remote dtRequestPayload, includeCreds, remoteHLCNewer bool) (store.DevtoolsRequest, bool, bool) {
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
	metaDiff := local.Name != remote.Name || local.Method != remote.Method || local.URL != remote.URL || local.FolderID != remote.FolderID
	if pick("meta", metaDiff) {
		out.Name, out.Method, out.URL, out.FolderID = remote.Name, remote.Method, remote.URL, remote.FolderID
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
	out.FieldTS = mergedTS
	return out, updateSec, collided
}

func (a *DevtoolsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "collection":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsCollection(entityID)
			a.st.RecordSyncChange(store.SyncModDevtools, "collection", entityID, true)
			return nil
		}
		var p dtCollectionPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsCollection(store.DevtoolsCollection{
			ID: entityID, Name: p.Name, DefaultHeaders: p.DefaultHeaders, Auth: p.Auth, Sort: p.Sort, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.Auth.Secret != ""); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "collection", entityID, false)
		return nil
	case "folder":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsFolder(entityID)
			a.st.RecordSyncChange(store.SyncModDevtools, "folder", entityID, true)
			return nil
		}
		var p dtFolderPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsFolder(store.DevtoolsFolder{
			ID: entityID, CollectionID: p.CollectionID, ParentID: p.ParentID, Name: p.Name, Sort: p.Sort,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "folder", entityID, false)
		return nil
	case "request":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsRequest(entityID)
			a.st.RecordSyncChange(store.SyncModDevtools, "request", entityID, true)
			return nil
		}
		var p dtRequestPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsRequest(store.DevtoolsRequest{
			ID: entityID, CollectionID: p.CollectionID, FolderID: p.FolderID,
			Name: p.Name, Method: p.Method, URL: p.URL,
			Params: p.Params, Headers: p.Headers, Body: p.Body,
			Auth: p.Auth, Options: p.Options, Sort: p.Sort,
			FieldTS: p.FieldTS, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.Auth.Secret != ""); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "request", entityID, false)
		return nil
	case "env":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsEnv(entityID)
			a.st.RecordSyncChange(store.SyncModDevtools, "env", entityID, true)
			return nil
		}
		var p dtEnvPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDevtoolsEnv(store.DevtoolsEnv{ID: entityID, Name: p.Name, Sort: p.Sort, CreatedAt: p.CreatedAt}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "env", entityID, false)
		return nil
	case "var":
		if deleted {
			_ = a.st.SyncDeleteDevtoolsVar(entityID)
			a.st.RecordSyncChange(store.SyncModDevtools, "var", entityID, true)
			return nil
		}
		var p dtVarPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		updateSecret := !p.Secret || (opts.IncludeCredentials && p.Value != "")
		if err := a.st.SyncUpsertDevtoolsVar(store.DevtoolsVar{
			ID: entityID, Scope: p.Scope, ScopeID: p.ScopeID, Key: p.Key,
			Value: p.Value, Secret: p.Secret, HasSecret: p.HasSecret, Enabled: p.Enabled,
		}, updateSecret); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "var", entityID, false)
		return nil
	case "github_settings":
		var cfg store.DevtoolsGitHubSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveDevtoolsGitHubSettings(cfg); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModDevtools, "github_settings", "devtools_github", false)
		return nil
	}
	return nil
}

func (a *DevtoolsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	if cols, err := a.st.ListDevtoolsCollections(false); err == nil {
		for _, c := range cols {
			_ = a.st.SyncDeleteDevtoolsCollection(c.ID)
		}
	}
	if envs, err := a.st.ListDevtoolsEnvs(); err == nil {
		for _, e := range envs {
			_ = a.st.SyncDeleteDevtoolsEnv(e.ID)
		}
	}
	if vars, err := a.st.ListDevtoolsVars("", "", false); err == nil {
		for _, v := range vars {
			_ = a.st.SyncDeleteDevtoolsVar(v.ID)
		}
	}
	for _, rec := range records {
		if rec.Deleted {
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
