package adapters

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// TailscaleAdapter syncs ONLY portable Tailscale connector settings:
// - login_servers (set-merged, sorted, deduplicated)
// - headscale_user (HLC LWW)
// - headscale_host (HLC LWW)
// Machine-local fields (binary, privilege, target, enabled, daemon login state/keys) are strictly excluded.
type TailscaleAdapter struct {
	st *store.Store
}

func NewTailscaleAdapter(st *store.Store) *TailscaleAdapter {
	return &TailscaleAdapter{st: st}
}

func (a *TailscaleAdapter) Module() string { return store.SyncModTailscale }

type tailscalePayload struct {
	LoginServers  []string `json:"login_servers"`
	HeadscaleUser string   `json:"headscale_user"`
	HeadscaleHost string   `json:"headscale_host"`
}

func parseLoginServers(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimRight(strings.TrimSpace(p), "/")
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (a *TailscaleAdapter) currentPayload() (tailscalePayload, error) {
	c, err := a.st.GetConnector("tailscale")
	if err != nil {
		return tailscalePayload{}, err
	}
	return tailscalePayload{
		LoginServers:  parseLoginServers(c.Settings["login_servers"]),
		HeadscaleUser: strings.TrimSpace(c.Settings["headscale_user"]),
		HeadscaleHost: strings.TrimSpace(c.Settings["headscale_host"]),
	}, nil
}

func (a *TailscaleAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	p, err := a.currentPayload()
	if err != nil {
		return nil, err
	}
	if len(p.LoginServers) == 0 && p.HeadscaleUser == "" && p.HeadscaleHost == "" {
		return nil, nil
	}
	raw, _ := json.Marshal(p)
	h, _ := syncer.CanonicalHash(p)
	return []syncer.ChangeRecord{{
		EntityType: "config",
		EntityID:   "tailscale",
		Hash:       h,
		Payload:    raw,
	}}, nil
}

func (a *TailscaleAdapter) ExportEntity(ctx context.Context, _, _ string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	all, err := a.ExportAll(ctx, opts)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return &all[0], nil
}

func (a *TailscaleAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.Deleted {
		return syncer.ApplyResult{Applied: false}, nil
	}
	var rem tailscalePayload
	if err := json.Unmarshal(rec.Payload, &rem); err != nil {
		return syncer.ApplyResult{}, err
	}
	rem.LoginServers = parseLoginServers(strings.Join(rem.LoginServers, ","))

	loc, err := a.currentPayload()
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	localExists := len(loc.LoginServers) > 0 || loc.HeadscaleUser != "" || loc.HeadscaleHost != ""
	localRaw, localHash := marshalAndHash(loc)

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
		if err := a.st.SyncSaveTailscalePortableSettings(
			strings.Join(rem.LoginServers, ", "),
			rem.HeadscaleUser,
			rem.HeadscaleHost,
		); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		// Concurrent edit (local offline or both-pushed): set-union login_servers, true-HLC LWW for user/host!
		merged := rem
		set := map[string]bool{}
		for _, s := range loc.LoginServers {
			set[s] = true
		}
		for _, s := range rem.LoginServers {
			set[s] = true
		}
		servers := make([]string, 0, len(set))
		for s := range set {
			servers = append(servers, s)
		}
		sort.Strings(servers)
		merged.LoginServers = servers

		remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
		if !remoteWins {
			if loc.HeadscaleUser != "" {
				merged.HeadscaleUser = loc.HeadscaleUser
			}
			if loc.HeadscaleHost != "" {
				merged.HeadscaleHost = loc.HeadscaleHost
			}
		}

		var conf *store.SyncConflict
		if (loc.HeadscaleUser != rem.HeadscaleUser && loc.HeadscaleUser != "" && rem.HeadscaleUser != "") ||
			(loc.HeadscaleHost != rem.HeadscaleHost && loc.HeadscaleHost != "" && rem.HeadscaleHost != "") {
			winner := "local"
			if remoteWins {
				winner = "remote"
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModTailscale, EntityType: "config", EntityID: "tailscale",
				Kind: "field_conflict", Winner: winner, Label: "Tailscale 控制服务器配置",
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}

		if err := a.st.SyncSaveTailscalePortableSettings(
			strings.Join(merged.LoginServers, ", "),
			merged.HeadscaleUser,
			merged.HeadscaleHost,
		); err != nil {
			return syncer.ApplyResult{}, err
		}
		mergedHash, _ := syncer.CanonicalHash(merged)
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
}

func (a *TailscaleAdapter) ApplyConflictPayload(_ context.Context, _, _ string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if deleted {
		return nil
	}
	var p tailscalePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if err := a.st.SyncSaveTailscalePortableSettings(
		strings.Join(parseLoginServers(strings.Join(p.LoginServers, ",")), ", "),
		p.HeadscaleUser,
		p.HeadscaleHost,
	); err != nil {
		return err
	}
	a.st.RecordSyncChange(store.SyncModTailscale, "config", "tailscale", false)
	return nil
}

func (a *TailscaleAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "config" {
			continue
		}
		var p tailscalePayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncSaveTailscalePortableSettings(
			strings.Join(p.LoginServers, ", "),
			p.HeadscaleUser,
			p.HeadscaleHost,
		); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	return res, nil
}
