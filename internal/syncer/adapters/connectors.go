package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

/*
 * ConnectorsAdapter syncs the registration catalog of dynamic external connectors
 * (docs/plans/external-connector-ui.md §7): "which external tools I use and how to reach them".
 *
 *   entity "connector" (ID = UUIDv5("connector", id)) — one dynamic_connectors row, merged per
 *     field group:
 *       base    — name, scope, expected manifest id, base URL, manifest path, auth type and plain
 *                 auth settings, install hints snapshot;
 *       secrets — token / password / header value, only with sync_credentials on (otherwise a
 *                 redacted marker that never clears the receiver's sealed values);
 *       grants  — approved permissions and host permissions (sorted).
 *
 * Excluded (bound to this machine): the whole dynamic_connector_local table — enabled flag, trust
 * confirmation, local address override, runtime mode and service binding, generated service spec,
 * cached manifest, UI nonce, pending permissions, dev mode — plus health state, the tool's own
 * data and any generated service unit. A synced registration therefore never probes, loads code,
 * installs or starts anything on the receiver: it shows up as "pending local enablement".
 */
type ConnectorsAdapter struct {
	st *store.Store
}

func NewConnectorsAdapter(st *store.Store) *ConnectorsAdapter { return &ConnectorsAdapter{st: st} }

func (a *ConnectorsAdapter) Module() string { return store.SyncModConnectors }

type connBase struct {
	Name               string            `json:"name"`
	Scope              string            `json:"scope"`
	ExpectedManifestID string            `json:"expected_manifest_id"`
	BaseURL            string            `json:"base_url"`
	ManifestPath       string            `json:"manifest_path"`
	AuthType           string            `json:"auth_type"`
	AuthSettings       map[string]string `json:"auth_settings"`
	InstallHints       json.RawMessage   `json:"install_hints"`
}

type connSecrets struct {
	Values   map[string]string `json:"values,omitempty"`
	Redacted bool              `json:"redacted,omitempty"`
}

type connGrants struct {
	Perms []string `json:"perms"`
	Hosts []string `json:"hosts"`
}

type connPayload struct {
	ID      string      `json:"id"`
	Base    connBase    `json:"base"`
	Secrets connSecrets `json:"secrets"`
	Grants  connGrants  `json:"grants"`
}

var connGroups = []string{"base", "secrets", "grants"}

var connIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

func connPayloadOf(c store.DynamicConnector, includeCredentials bool) connPayload {
	auth := map[string]string{}
	for k, v := range c.AuthSettings {
		if v != "" {
			auth[k] = v
		}
	}
	p := connPayload{
		ID: c.ID,
		Base: connBase{
			Name: c.Name, Scope: c.Scope, ExpectedManifestID: c.ExpectedManifestID, BaseURL: c.BaseURL,
			ManifestPath: c.ManifestPath, AuthType: c.AuthType, AuthSettings: auth, InstallHints: compactJSON(c.InstallHints),
		},
		Grants: connGrants{Perms: sortedCopy(c.GrantedPerms), Hosts: sortedCopy(c.GrantedHosts)},
	}
	if includeCredentials {
		if len(c.Secrets) > 0 {
			p.Secrets.Values = map[string]string{}
			for k, v := range c.Secrets {
				if v != "" {
					p.Secrets.Values[k] = v
				}
			}
		}
	} else {
		p.Secrets.Redacted = true
	}
	return p
}

func connGroupHashes(p connPayload) map[string]string {
	h1, _ := syncer.CanonicalHash(p.Base)
	h2, _ := syncer.CanonicalHash(p.Secrets)
	h3, _ := syncer.CanonicalHash(p.Grants)
	return map[string]string{"base": h1, "secrets": h2, "grants": h3}
}

func (a *ConnectorsAdapter) fieldHLCs(id string, p connPayload) map[string]string {
	cur := connGroupHashes(p)
	out := map[string]string{}
	prev, _ := a.st.GetSyncState(store.SyncModConnectors, "connector", id)
	for _, g := range connGroups {
		out["h:"+g] = cur[g]
		if prev == nil || prev.FieldHLCs["h:"+g] != cur[g] {
			out[g] = ""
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

func (a *ConnectorsAdapter) export(c store.DynamicConnector, includeCredentials bool) syncer.ChangeRecord {
	pl := connPayloadOf(c, includeCredentials)
	raw, h := marshalAndHash(pl)
	id := store.DynamicConnectorSyncID(c.ID)
	return syncer.ChangeRecord{EntityType: "connector", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.fieldHLCs(id, pl)}
}

func (a *ConnectorsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	list, err := a.st.ListDynamicConnectors()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(list))
	for _, c := range list {
		out = append(out, a.export(c, opts.IncludeCredentials))
	}
	return out, nil
}

func (a *ConnectorsAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType != "connector" {
		return nil, nil
	}
	c := a.connectorFor(entityID)
	if c == nil {
		return nil, nil
	}
	rec := a.export(*c, opts.IncludeCredentials)
	return &rec, nil
}

func (a *ConnectorsAdapter) connectorFor(entityID string) *store.DynamicConnector {
	list, _ := a.st.ListDynamicConnectors()
	for _, c := range list {
		if store.DynamicConnectorSyncID(c.ID) == entityID {
			c := c
			return &c
		}
	}
	return nil
}

func validConnPayload(p connPayload, entityID string) bool {
	return connIDRe.MatchString(p.ID) && store.DynamicConnectorSyncID(p.ID) == entityID && p.Base.BaseURL != ""
}

func toDynamicConnector(p connPayload) store.DynamicConnector {
	c := store.DynamicConnector{
		ID: p.ID, Name: p.Base.Name, Scope: p.Base.Scope, ExpectedManifestID: p.Base.ExpectedManifestID,
		BaseURL: p.Base.BaseURL, ManifestPath: p.Base.ManifestPath, AuthType: p.Base.AuthType,
		AuthSettings: map[string]string{}, Secrets: map[string]string{},
		GrantedPerms: p.Grants.Perms, GrantedHosts: p.Grants.Hosts, InstallHints: p.Base.InstallHints,
	}
	for k, v := range p.Base.AuthSettings {
		c.AuthSettings[k] = v
	}
	for k, v := range p.Secrets.Values {
		c.Secrets[k] = v
	}
	return c
}

func (a *ConnectorsAdapter) upsert(p connPayload) error {
	return a.st.SyncUpsertDynamicConnector(toDynamicConnector(p), p.Secrets.Redacted)
}

func remoteFieldHLCs(rec syncer.ChangeRecord, hashes map[string]string) map[string]string {
	out := map[string]string{}
	for _, g := range connGroups {
		v := rec.FieldHLCs[g]
		if v == "" {
			v = rec.HLC
		}
		out[g] = v
		out["h:"+g] = hashes[g]
	}
	return out
}

func (a *ConnectorsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType != "connector" {
		return syncer.ApplyResult{Applied: false}, nil
	}
	var rem connPayload
	var local *store.DynamicConnector
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		if !validConnPayload(rem, rec.EntityID) {
			return syncer.ApplyResult{Applied: false}, nil
		}
		c, err := a.st.GetDynamicConnector(rem.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		local = c
	} else {
		local = a.connectorFor(rec.EntityID)
	}

	var localRaw json.RawMessage
	var localHash, label string
	if local != nil {
		localRaw, localHash = marshalAndHash(connPayloadOf(*local, opts.IncludeCredentials))
		label = local.Name
	}
	if label == "" {
		label = rem.Base.Name
	}
	if label == "" {
		label = rem.ID
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: local != nil, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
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
			// Detach only: never stops the tool or removes a generated service unit (plan §7.2).
			if err := a.st.SyncDeleteDynamicConnector(local.ID); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModConnectors, EntityType: "connector", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "local", Label: label,
				LocalPayload: localRaw, LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		h := rec.Hash
		if rec.Deleted {
			h = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: h, NewHLC: rec.HLC, Conflict: conf}, nil
	case syncer.DecisionApplyRemote:
		newFields := remoteFieldHLCs(rec, connGroupHashes(rem))
		if err := a.upsert(rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModConnectors, EntityType: "connector", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.merge(rec, rem, local, localRaw, base, dec, opts)
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// merge folds a remote registration into the local one group by group (base / secrets / grants):
// a group changed on one side only keeps that side; a group changed on both sides takes the newer
// group HLC and records a field conflict. Two devices that registered the same ID offline land
// here too and converge without a duplicate (plan §7.3 item 5).
func (a *ConnectorsAdapter) merge(rec syncer.ChangeRecord, rem connPayload, local *store.DynamicConnector, localRaw json.RawMessage, base *store.SyncState, dec syncer.Decision, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	remHashes := connGroupHashes(rem)
	newFields := remoteFieldHLCs(rec, remHashes)
	merged := rem
	keptLocal, collided := false, false
	if local != nil {
		lp := connPayloadOf(*local, opts.IncludeCredentials)
		lh := connGroupHashes(lp)
		for _, g := range connGroups {
			if lh[g] == remHashes[g] {
				continue
			}
			locGroupHLC := dec.LocalHLC
			if base != nil && !base.LocalDirty {
				if v := base.FieldHLCs[g]; v != "" {
					locGroupHLC = v
				}
			}
			localChanged := base == nil || base.FieldHLCs["h:"+g] == "" || lh[g] != base.FieldHLCs["h:"+g]
			remoteChanged := base == nil || base.FieldHLCs["h:"+g] == "" || remHashes[g] != base.FieldHLCs["h:"+g]
			if !localChanged && remoteChanged {
				continue
			}
			if localChanged && !remoteChanged {
				keptLocal = true
			} else {
				collided = true
				if syncer.CompareHLC(newFields[g], locGroupHLC) >= 0 {
					continue
				}
				keptLocal = true
			}
			switch g {
			case "base":
				merged.Base = lp.Base
			case "secrets":
				merged.Secrets = lp.Secrets
			case "grants":
				merged.Grants = lp.Grants
			}
			if syncer.CompareHLC(locGroupHLC, newFields[g]) > 0 {
				newFields[g] = locGroupHLC
			}
		}
	}
	if err := a.upsert(merged); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *store.SyncConflict
	if collided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		lbl := rem.Base.Name
		if lbl == "" {
			lbl = rem.ID
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: store.SyncModConnectors, EntityType: "connector", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: lbl,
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
	return syncer.ApplyResult{Applied: true, NeedsPush: needsPush, NewHash: hash, NewHLC: dec.BestHLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
}

func (a *ConnectorsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if entityType != "connector" {
		return nil
	}
	if deleted {
		if c := a.connectorFor(entityID); c != nil {
			_ = a.st.SyncDeleteDynamicConnector(c.ID)
		}
		a.st.RecordSyncChange(store.SyncModConnectors, "connector", entityID, true)
		return nil
	}
	var p connPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if !validConnPayload(p, entityID) {
		return errors.New("连接器冲突数据不完整")
	}
	if err := a.upsert(p); err != nil {
		return err
	}
	a.st.RecordSyncChange(store.SyncModConnectors, "connector", entityID, false)
	return nil
}

func (a *ConnectorsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "connector" {
			continue
		}
		var p connPayload
		if json.Unmarshal(rec.Payload, &p) != nil || !validConnPayload(p, rec.EntityID) {
			res.Skipped++
			continue
		}
		// Local state (enabled, trust, address override …) is left untouched.
		if err := a.upsert(p); err != nil {
			res.Warnings = append(res.Warnings, "恢复外部连接器 "+p.ID+" 失败："+err.Error())
			continue
		}
		res.Restored++
	}
	return res, nil
}
