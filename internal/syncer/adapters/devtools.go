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
		if rec.Deleted {
			_ = a.st.SyncDeleteDevtoolsCollection(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p dtCollectionPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetDevtoolsCollection(rec.EntityID, opts.IncludeCredentials); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(toDTCollectionPayload(*cur, opts.IncludeCredentials)); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		updateSecret := opts.IncludeCredentials && p.Auth.Secret != ""
		if err := a.st.SyncUpsertDevtoolsCollection(store.DevtoolsCollection{
			ID: rec.EntityID, Name: p.Name, DefaultHeaders: p.DefaultHeaders, Auth: p.Auth, Sort: p.Sort, CreatedAt: p.CreatedAt,
		}, updateSecret); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "folder":
		if rec.Deleted {
			_ = a.st.SyncDeleteDevtoolsFolder(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p dtFolderPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetDevtoolsFolder(rec.EntityID); err == nil && cur != nil {
			curP := dtFolderPayload{CollectionID: cur.CollectionID, ParentID: cur.ParentID, Name: cur.Name, Sort: cur.Sort}
			if h, _ := syncer.CanonicalHash(curP); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertDevtoolsFolder(store.DevtoolsFolder{
			ID: rec.EntityID, CollectionID: p.CollectionID, ParentID: p.ParentID, Name: p.Name, Sort: p.Sort,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "request":
		if rec.Deleted {
			_ = a.st.SyncDeleteDevtoolsRequest(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var remote dtRequestPayload
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		local, err := a.st.GetDevtoolsRequest(rec.EntityID, opts.IncludeCredentials)
		if errors.Is(err, store.ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		if local == nil {
			updateSecret := opts.IncludeCredentials && remote.Auth.Secret != ""
			err := a.st.SyncUpsertDevtoolsRequest(store.DevtoolsRequest{
				ID: rec.EntityID, CollectionID: remote.CollectionID, FolderID: remote.FolderID,
				Name: remote.Name, Method: remote.Method, URL: remote.URL,
				Params: remote.Params, Headers: remote.Headers, Body: remote.Body,
				Auth: remote.Auth, Options: remote.Options, Sort: remote.Sort,
				FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
			}, updateSecret)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if h, _ := syncer.CanonicalHash(toDTRequestPayload(*local, opts.IncludeCredentials)); h == rec.Hash {
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
		if base != nil && base.LocalDirty {
			merged, updateSec := mergeDevtoolsRequest(*local, remote, opts.IncludeCredentials)
			if err := a.st.SyncUpsertDevtoolsRequest(merged, updateSec); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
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
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "env":
		if rec.Deleted {
			_ = a.st.SyncDeleteDevtoolsEnv(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p dtEnvPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetDevtoolsEnv(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(dtEnvPayload{Name: cur.Name, Sort: cur.Sort, CreatedAt: cur.CreatedAt}); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertDevtoolsEnv(store.DevtoolsEnv{ID: rec.EntityID, Name: p.Name, Sort: p.Sort, CreatedAt: p.CreatedAt}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "var":
		if rec.Deleted {
			_ = a.st.SyncDeleteDevtoolsVar(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p dtVarPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetDevtoolsVar(rec.EntityID, opts.IncludeCredentials); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(toDTVarPayload(*cur, opts.IncludeCredentials)); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		// When credentials sync is OFF and variable is secret, DO NOT overwrite existing local secret!
		updateSecret := !p.Secret || (opts.IncludeCredentials && p.Value != "")
		if err := a.st.SyncUpsertDevtoolsVar(store.DevtoolsVar{
			ID: rec.EntityID, Scope: p.Scope, ScopeID: p.ScopeID, Key: p.Key,
			Value: p.Value, Secret: p.Secret, HasSecret: p.HasSecret, Enabled: p.Enabled,
		}, updateSecret); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "github_settings":
		if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var cfg store.DevtoolsGitHubSettings
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetDevtoolsGitHubSettings(); err == nil {
			if h, _ := syncer.CanonicalHash(cur); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncSaveDevtoolsGitHubSettings(cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{}, nil
}

func mergeDevtoolsRequest(local store.DevtoolsRequest, remote dtRequestPayload, includeCreds bool) (store.DevtoolsRequest, bool) {
	out := local
	mergedTS := map[string]int64{}
	for k, v := range local.FieldTS {
		mergedTS[k] = v
	}
	pick := func(group string) bool {
		rt := remote.FieldTS[group]
		lt := local.FieldTS[group]
		if rt > lt {
			mergedTS[group] = rt
			return true
		}
		return false
	}
	if pick("meta") {
		out.Name, out.Method, out.URL, out.FolderID = remote.Name, remote.Method, remote.URL, remote.FolderID
	}
	if pick("params") {
		out.Params = remote.Params
	}
	if pick("headers") {
		out.Headers = remote.Headers
	}
	if pick("body") {
		out.Body = remote.Body
	}
	updateSec := false
	if pick("auth") {
		out.Auth = remote.Auth
		updateSec = includeCreds && remote.Auth.Secret != ""
	}
	if pick("options") {
		out.Options = remote.Options
	}
	out.FieldTS = mergedTS
	return out, updateSec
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
