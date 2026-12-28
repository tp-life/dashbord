package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	wbstore "github.com/tp-life/workbench/store"
	"strings"

	"github.com/tp-life/workbench/syncer"
)

// FrpAdapter syncs ONLY the shared frps server directory (frp_servers).
//
// Strictly excluded (AGENTS.md §1.1-3):
//   - frp_clients and frp_proxies are NEVER synced because sharing client tunnel rows across devices
//     causes remote port, subdomain, and frpc user-prefix collisions on shared frps servers.
//   - Server credentials (Token, DashboardPass) are gated by opts.IncludeCredentials.
type FrpAdapter struct {
	st *Store
}

func NewFrpAdapter(st *Store) *FrpAdapter {
	return &FrpAdapter{st: st}
}

func (a *FrpAdapter) Module() string { return SyncModFrp }

type frpServerPayload struct {
	External      bool   `json:"external"`
	HostID        string `json:"host_id,omitempty"` // managed/adopted host weak ref; empty for external
	Addr          string `json:"addr"`
	BindPort      int    `json:"bind_port"`
	SubdomainHost string `json:"subdomain_host,omitempty"`
	VhostHTTPPort int    `json:"vhost_http_port,omitempty"`
	AllowPorts    string `json:"allow_ports,omitempty"`
	DashboardPort int    `json:"dashboard_port,omitempty"`
	DashboardAddr string `json:"dashboard_addr,omitempty"`
	DashboardUser string `json:"dashboard_user,omitempty"`
	Version       string `json:"version,omitempty"`
	Managed       bool   `json:"managed"`
	ConfigPath    string `json:"config_path,omitempty"`
	Service       string `json:"service,omitempty"`
	Options       string `json:"options_json,omitempty"`
	// Credentials gated by IncludeCredentials.
	Token         string `json:"token,omitempty"`
	DashboardPass string `json:"dashboard_pass,omitempty"`
}

func frpServerToPayload(srv *FrpServer, opts syncer.ExportOpts) frpServerPayload {
	pl := frpServerPayload{
		External:      srv.External || strings.HasPrefix(srv.HostID, FrpExternalPrefix),
		Addr:          strings.TrimSpace(srv.Addr),
		BindPort:      srv.BindPort,
		SubdomainHost: strings.TrimSpace(srv.SubdomainHost),
		VhostHTTPPort: srv.VhostHTTPPort,
		AllowPorts:    strings.TrimSpace(srv.AllowPorts),
		DashboardPort: srv.DashboardPort,
		DashboardAddr: strings.TrimSpace(srv.DashboardAddr),
		DashboardUser: strings.TrimSpace(srv.DashboardUser),
		Version:       strings.TrimSpace(srv.Version),
		Managed:       srv.Managed,
		ConfigPath:    strings.TrimSpace(srv.ConfigPath),
		Service:       strings.TrimSpace(srv.Service),
		Options:       sanitizeFrpServerOptions(srv.Options, opts.IncludeCredentials),
	}
	if !pl.External {
		pl.HostID = strings.TrimSpace(srv.HostID)
	}
	if pl.DashboardAddr == "" {
		pl.DashboardAddr = "127.0.0.1"
	}
	if opts.IncludeCredentials {
		pl.Token = srv.Token
		pl.DashboardPass = srv.DashboardPass
	}
	return pl
}

// sanitizeFrpServerOptions strips raw custom/inherited TOML blocks when IncludeCredentials is false
// because those user-supplied snippets may contain OIDC or plugin secrets.
func sanitizeFrpServerOptions(raw string, includeCreds bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || includeCreds {
		return raw
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	delete(m, "token")
	delete(m, "dashboard_pass")
	delete(m, "custom")
	delete(m, "inherited")
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

func (a *FrpAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	servers, err := a.st.ListFrpServers()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(servers))
	for _, srv := range servers {
		syncID := FrpServerSyncEntityID(srv)
		if syncID == "" {
			continue
		}
		pl := frpServerToPayload(srv, opts)
		raw, hash := syncer.MarshalAndHash(pl)
		out = append(out, syncer.ChangeRecord{
			EntityType: "frp_server",
			EntityID:   syncID,
			Hash:       hash,
			Payload:    raw,
		})
	}
	return out, nil
}

func (a *FrpAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType != "frp_server" {
		return nil, nil
	}
	srv, err := a.st.FindFrpServerBySyncID(entityID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pl := frpServerToPayload(srv, opts)
	raw, hash := syncer.MarshalAndHash(pl)
	return &syncer.ChangeRecord{
		EntityType: "frp_server",
		EntityID:   entityID,
		Hash:       hash,
		Payload:    raw,
	}, nil
}

func (a *FrpAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType != "frp_server" {
		return syncer.ApplyResult{Applied: false}, nil
	}

	loc, err := a.st.FindFrpServerBySyncID(rec.EntityID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return syncer.ApplyResult{}, err
	}
	localExists := loc != nil
	var localRaw json.RawMessage
	var localHash string
	if localExists {
		localRaw, localHash = syncer.MarshalAndHash(frpServerToPayload(loc, syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials}))
	}

	if rec.Deleted {
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   localExists,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: false,
		})
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			return syncer.ApplyResult{Applied: true, NewHash: "", NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal, syncer.DecisionApplyRemote:
			deleted, err := a.st.SyncDeleteFrpServerBySyncID(rec.EntityID)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			if !deleted && localExists {
				// Server is still referenced by local frp_clients on this machine: keep it locally
				// without marking sync_state Deleted=true so Step 2 won't resurrect it onto peers.
				return syncer.ApplyResult{Applied: true, NewHash: localHash, NewHLC: rec.HLC, NotifyChange: false}, nil
			}
			return syncer.ApplyResult{Applied: true, NewHash: "", NewHLC: rec.HLC, NotifyChange: deleted}, nil
		case syncer.DecisionKeepLocal:
			return syncer.ApplyResult{Applied: true, NeedsPush: true, NewHash: "", NewHLC: dec.BestHLC}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil
	}

	var rem frpServerPayload
	if err := json.Unmarshal(rec.Payload, &rem); err != nil {
		return syncer.ApplyResult{}, err
	}

	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec:           rec,
		Base:          base,
		LocalExists:   localExists,
		LocalHash:     localHash,
		LocalDeviceID: opts.LocalDeviceID,
		SupportsMerge: true,
	})

	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: dec.BestHLC}, nil
	case syncer.DecisionApplyRemote:
		srv := buildFrpServerFromPayload(rem, loc, opts.IncludeCredentials)
		if err := a.st.SyncUpsertFrpServer(srv); err != nil {
			return syncer.ApplyResult{}, err
		}
		newHash := rec.Hash
		if !opts.IncludeCredentials {
			if saved, err := a.st.FindFrpServerBySyncID(rec.EntityID); err == nil && saved != nil {
				_, newHash = syncer.MarshalAndHash(frpServerToPayload(saved, syncer.ExportOpts{IncludeCredentials: false}))
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
		var conf *wbstore.SyncConflict
		winner := "local"
		if remoteWins {
			winner = "remote"
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModFrp, EntityType: "frp_server", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: "FRP 服务端 " + rem.Addr,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
		if remoteWins {
			srv := buildFrpServerFromPayload(rem, loc, opts.IncludeCredentials)
			if err := a.st.SyncUpsertFrpServer(srv); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{
				Applied:      true,
				NewHash:      rec.Hash,
				NewHLC:       dec.BestHLC,
				Conflict:     conf,
				NotifyChange: true,
			}, nil
		}
		// Local wins: keep local state and push back on next cycle.
		return syncer.ApplyResult{
			Applied:   true,
			NeedsPush: true,
			NewHash:   rec.Hash,
			NewHLC:    dec.BestHLC,
			Conflict:  conf,
		}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func buildFrpServerFromPayload(rem frpServerPayload, loc *FrpServer, includeCreds bool) *FrpServer {
	srv := &FrpServer{
		Addr:          strings.TrimSpace(rem.Addr),
		BindPort:      rem.BindPort,
		SubdomainHost: strings.TrimSpace(rem.SubdomainHost),
		VhostHTTPPort: rem.VhostHTTPPort,
		AllowPorts:    strings.TrimSpace(rem.AllowPorts),
		DashboardPort: rem.DashboardPort,
		DashboardAddr: strings.TrimSpace(rem.DashboardAddr),
		DashboardUser: strings.TrimSpace(rem.DashboardUser),
		Version:       strings.TrimSpace(rem.Version),
		Managed:       rem.Managed,
		ConfigPath:    strings.TrimSpace(rem.ConfigPath),
		Service:       strings.TrimSpace(rem.Service),
		Options:       rem.Options,
		External:      rem.External,
	}
	if srv.DashboardAddr == "" {
		srv.DashboardAddr = "127.0.0.1"
	}
	if rem.External {
		if loc != nil && strings.HasPrefix(loc.HostID, FrpExternalPrefix) {
			srv.HostID = loc.HostID
		} else {
			srv.HostID = NewExternalFrpHostID()
		}
	} else {
		srv.HostID = strings.TrimSpace(rem.HostID)
	}
	// Preserve existing local credentials when IncludeCredentials is off or remote payload omitted them.
	if includeCreds && rem.Token != "" {
		srv.Token = rem.Token
	} else if loc != nil {
		srv.Token = loc.Token
	}
	if includeCreds && rem.DashboardPass != "" {
		srv.DashboardPass = rem.DashboardPass
	} else if loc != nil {
		srv.DashboardPass = loc.DashboardPass
	}
	if !includeCreds && loc != nil && loc.Options != "" {
		srv.Options = loc.Options
	}
	return srv
}

func (a *FrpAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if entityType != "frp_server" {
		return nil
	}
	if deleted {
		srv, err := a.st.FindFrpServerBySyncID(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return a.st.DeleteFrpServer(srv.ID)
	}
	var rem frpServerPayload
	if err := json.Unmarshal(payload, &rem); err != nil {
		return err
	}
	loc, _ := a.st.FindFrpServerBySyncID(entityID)
	srv := buildFrpServerFromPayload(rem, loc, opts.IncludeCredentials)
	return a.st.UpsertFrpServer(srv)
}

func (a *FrpAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "frp_server" {
			continue
		}
		var rem frpServerPayload
		if json.Unmarshal(rec.Payload, &rem) != nil || strings.TrimSpace(rem.Addr) == "" || rem.BindPort <= 0 {
			res.Skipped++
			continue
		}
		loc, _ := a.st.FindFrpServerBySyncID(rec.EntityID)
		srv := buildFrpServerFromPayload(rem, loc, opts.IncludeCredentials)
		if err := a.st.SyncUpsertFrpServer(srv); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	return res, nil
}
