package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

/*
 * PluginsAdapter syncs frontend plugins (docs/plans/Dashbord 插件系统架构设计方案.md §7):
 *
 *   entity "plugin" (ID = UUIDv5("plugin-meta", id)) — github/local plugin rows: package metadata,
 *     manifest, enabled flag and grants. Merged per field group (pkg / state / grants) so enabling a
 *     plugin on one device and upgrading it on another both survive.
 *   entity "kv" (ID = UUIDv5("plugin-kv", id, key)) — plugin_kv rows with local_only = 0, one
 *     entity per key (LWW per key). secret = 1 values travel only with sync_credentials on;
 *     otherwise a redacted marker is exported and never clears the receiver's sealed value.
 *
 * Excluded: dev plugins and dev_path, allow_local_network, installed_at, local_only KV,
 * plugin_schedule_items and the package files themselves (the receiver derives pending_download).
 */
type PluginsAdapter struct {
	st *store.Store
}

func NewPluginsAdapter(st *store.Store) *PluginsAdapter { return &PluginsAdapter{st: st} }

func (a *PluginsAdapter) Module() string { return store.SyncModPlugins }

type pluginPkg struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Author      string          `json:"author"`
	Source      string          `json:"source"`
	Repo        string          `json:"repo"`
	Ref         string          `json:"ref"`
	ReleaseTag  string          `json:"release_tag"`
	Manifest    json.RawMessage `json:"manifest"`
}

type pluginState struct {
	Enabled bool `json:"enabled"`
}

type pluginGrants struct {
	Perms []string `json:"perms"`
	Hosts []string `json:"hosts"`
}

type pluginPayload struct {
	ID     string       `json:"id"`
	Pkg    pluginPkg    `json:"pkg"`
	State  pluginState  `json:"state"`
	Grants pluginGrants `json:"grants"`
}

type pluginKVPayload struct {
	PluginID string          `json:"plugin_id"`
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value,omitempty"`
	Secret   bool            `json:"secret,omitempty"`
	Redacted bool            `json:"redacted,omitempty"`
}

var pluginGroups = []string{"pkg", "state", "grants"}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func compactJSON(raw json.RawMessage) json.RawMessage {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(v)
	return b
}

func payloadOf(p store.Plugin) pluginPayload {
	return pluginPayload{
		ID: p.ID,
		Pkg: pluginPkg{
			Name: p.Name, Version: p.Version, Description: p.Description, Author: p.Author, Source: p.Source,
			Repo: p.Repo, Ref: p.Ref, ReleaseTag: p.ReleaseTag, Manifest: compactJSON(p.Manifest),
		},
		State:  pluginState{Enabled: p.Enabled},
		Grants: pluginGrants{Perms: sortedCopy(p.GrantedPerms), Hosts: sortedCopy(p.GrantedHosts)},
	}
}

func groupHashes(p pluginPayload) map[string]string {
	h1, _ := syncer.CanonicalHash(p.Pkg)
	h2, _ := syncer.CanonicalHash(p.State)
	h3, _ := syncer.CanonicalHash(p.Grants)
	return map[string]string{"pkg": h1, "state": h2, "grants": h3}
}

// pluginFieldHLCs carries, per group, the HLC of its last change ("" = changed in this push, i.e.
// the record HLC) and "h:<group>" = the group hash at that baseline (to detect local edits).
func (a *PluginsAdapter) pluginFieldHLCs(id string, p pluginPayload) map[string]string {
	cur := groupHashes(p)
	out := map[string]string{}
	prev, _ := a.st.GetSyncState(store.SyncModPlugins, "plugin", id)
	for _, g := range pluginGroups {
		out["h:"+g] = cur[g]
		if prev == nil || prev.FieldHLCs["h:"+g] != cur[g] {
			out[g] = "" // changed since the baseline: stamped with the push HLC
			continue
		}
		if v := prev.FieldHLCs[g]; v != "" {
			out[g] = v
		} else {
			out[g] = prev.BaseHLC
		}
	}
	return out
}

func (a *PluginsAdapter) exportPlugin(p store.Plugin) syncer.ChangeRecord {
	pl := payloadOf(p)
	raw, _ := json.Marshal(pl)
	h, _ := syncer.CanonicalHash(pl)
	id := store.PluginMetaSyncID(p.ID)
	return syncer.ChangeRecord{EntityType: "plugin", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.pluginFieldHLCs(id, pl)}
}

func exportKV(kv store.PluginKV, includeCredentials bool) syncer.ChangeRecord {
	p := pluginKVPayload{PluginID: kv.PluginID, Key: kv.Key, Secret: kv.Secret}
	if kv.Secret && !includeCredentials {
		p.Redacted = true
	} else {
		p.Value = compactJSON(kv.Value)
		if string(kv.Value) == "null" {
			p.Value = json.RawMessage(`null`)
		}
	}
	raw, _ := json.Marshal(p)
	h, _ := syncer.CanonicalHash(p)
	return syncer.ChangeRecord{EntityType: "kv", EntityID: store.PluginKVSyncID(kv.PluginID, kv.Key), Hash: h, Payload: raw}
}

func (a *PluginsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	plugins, err := a.st.ListPlugins()
	if err != nil {
		return nil, err
	}
	for _, p := range plugins {
		if p.Synced() {
			out = append(out, a.exportPlugin(p))
		}
	}
	kvs, err := a.st.ListSyncedPluginKV()
	if err != nil {
		return nil, err
	}
	for _, kv := range kvs {
		out = append(out, exportKV(kv, opts.IncludeCredentials))
	}
	return out, nil
}

func (a *PluginsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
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

// pluginIDFor maps a plugin entity ID back to the local plugin ID (tombstones carry no payload).
func (a *PluginsAdapter) pluginIDFor(entityID string) string {
	list, _ := a.st.ListPlugins()
	for _, p := range list {
		if store.PluginMetaSyncID(p.ID) == entityID {
			return p.ID
		}
	}
	return ""
}

func (a *PluginsAdapter) kvKeyFor(entityID string) (string, string, bool) {
	keys, _ := a.st.ListAllPluginKVKeys()
	for _, k := range keys {
		if store.PluginKVSyncID(k[0], k[1]) == entityID {
			return k[0], k[1], true
		}
	}
	return "", "", false
}

func toPlugin(p pluginPayload) store.Plugin {
	return store.Plugin{
		ID: p.ID, Name: p.Pkg.Name, Version: p.Pkg.Version, Description: p.Pkg.Description, Author: p.Pkg.Author,
		Source: p.Pkg.Source, Repo: p.Pkg.Repo, Ref: p.Pkg.Ref, ReleaseTag: p.Pkg.ReleaseTag, Manifest: p.Pkg.Manifest,
		Enabled: p.State.Enabled, GrantedPerms: p.Grants.Perms, GrantedHosts: p.Grants.Hosts,
	}
}

func validPluginPayload(p pluginPayload, entityID string) bool {
	return p.ID != "" && store.PluginMetaSyncID(p.ID) == entityID && p.Pkg.Source != store.PluginSourceDev &&
		p.Pkg.Name != "" && p.Pkg.Version != "" && !strings.ContainsAny(p.ID, "/\\.")
}

func (a *PluginsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
	switch rec.EntityType {
	case "plugin":
		if rec.Deleted {
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if id := a.pluginIDFor(rec.EntityID); id != "" {
				if err := a.st.SyncDeletePlugin(id); err != nil {
					return syncer.ApplyResult{}, err
				}
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var rem pluginPayload
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		if !validPluginPayload(rem, rec.EntityID) {
			return syncer.ApplyResult{Applied: false}, nil
		}
		return a.mergePlugin(rec, rem, base, localHLC)

	case "kv":
		if rec.Deleted {
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if pid, key, ok := a.kvKeyFor(rec.EntityID); ok {
				if err := a.st.SyncDeletePluginKV(pid, key); err != nil {
					return syncer.ApplyResult{}, err
				}
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p pluginKVPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if p.PluginID == "" || store.PluginKVSyncID(p.PluginID, p.Key) != rec.EntityID {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if p.Redacted {
			// Credentials were withheld by the sender: keep whatever sealed value we have.
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
		if err := a.st.SyncUpsertPluginKV(store.PluginKV{PluginID: p.PluginID, Key: p.Key, Value: p.Value, Secret: p.Secret}, opts.IncludeCredentials); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// mergePlugin merges a remote plugin row group by group: a group the local side did not change
// since the shared baseline takes the remote value; a locally edited group keeps the newer side.
func (a *PluginsAdapter) mergePlugin(rec syncer.ChangeRecord, rem pluginPayload, base *store.SyncState, localHLC string) (syncer.ApplyResult, error) {
	remHashes := groupHashes(rem)
	newFields := map[string]string{}
	for _, g := range pluginGroups {
		v := rec.FieldHLCs[g]
		if v == "" {
			v = rec.HLC
		}
		newFields[g] = v
		newFields["h:"+g] = remHashes[g]
	}
	merged := rem
	local, err := a.st.GetPlugin(rem.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return syncer.ApplyResult{}, err
	}
	if local != nil && local.Source == store.PluginSourceDev {
		// A dev link on this machine owns the ID; the remote row is recorded but not applied.
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields}, nil
	}
	keptLocal := false
	if local != nil && base != nil && base.LocalDirty {
		lp := payloadOf(*local)
		lh := groupHashes(lp)
		for _, g := range pluginGroups {
			if lh[g] == base.FieldHLCs["h:"+g] || lh[g] == remHashes[g] {
				continue // unchanged locally (or already equal): remote value stands
			}
			if syncer.CompareHLC(newFields[g], localHLC) >= 0 {
				continue // remote edit of this group is newer
			}
			keptLocal = true
			switch g {
			case "pkg":
				merged.Pkg = lp.Pkg
			case "state":
				merged.State = lp.State
			case "grants":
				merged.Grants = lp.Grants
			}
		}
	}
	if err := a.st.SyncUpsertPlugin(toPlugin(merged)); err != nil {
		return syncer.ApplyResult{}, err
	}
	hash := rec.Hash
	if !keptLocal {
		hash, _ = syncer.CanonicalHash(merged)
	}
	// When local groups were kept, base_hash = remote hash makes the push step propagate the
	// combined row; the kept groups' "h:" baselines stay at the remote value so they read as edits.
	return syncer.ApplyResult{Applied: true, NewHash: hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, NotifyChange: true}, nil
}

func (a *PluginsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "plugin":
			var p pluginPayload
			if json.Unmarshal(rec.Payload, &p) != nil || !validPluginPayload(p, rec.EntityID) {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertPlugin(toPlugin(p)); err != nil {
				res.Warnings = append(res.Warnings, "恢复插件 "+p.ID+" 失败："+err.Error())
				continue
			}
			res.Restored++
		case "kv":
			var p pluginKVPayload
			if json.Unmarshal(rec.Payload, &p) != nil || p.PluginID == "" {
				res.Skipped++
				continue
			}
			if p.Redacted {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertPluginKV(store.PluginKV{PluginID: p.PluginID, Key: p.Key, Value: p.Value, Secret: p.Secret}, opts.IncludeCredentials); err != nil {
				res.Warnings = append(res.Warnings, "恢复插件数据 "+p.PluginID+"/"+p.Key+" 失败："+err.Error())
				continue
			}
			res.Restored++
		}
	}
	return res, nil
}
