package adapters

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"
)

// TailscaleAdapter syncs ONLY portable Tailscale/Headscale control server profiles keyed by
// normalized server_url (deterministic UUIDv5). Multiple devices can independently add their own
// control servers without overwriting each other's active local selection.
//
// Strictly excluded (machine-local):
// - connector enabled / binary / privilege / target
// - headscale_host="local" local override
// - active daemon login state, node private keys, exit node, advertised routes, hostname
type TailscaleAdapter struct {
	st *store.Store
}

func NewTailscaleAdapter(st *store.Store) *TailscaleAdapter {
	return &TailscaleAdapter{st: st}
}

func (a *TailscaleAdapter) Module() string { return store.SyncModTailscale }

type tailscaleProfilePayload struct {
	Name            string `json:"name,omitempty"`
	ServerURL       string `json:"server_url"`
	HeadscaleHostID string `json:"headscale_host_id,omitempty"`
	DefaultUser     string `json:"default_user,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
}

// legacyTailscalePayload supports importing v1 single-record config/tailscale sync records.
type legacyTailscalePayload struct {
	LoginServers  []string `json:"login_servers"`
	HeadscaleUser string   `json:"headscale_user"`
	HeadscaleHost string   `json:"headscale_host"`
}

func profileToPayload(p store.TailscaleControlProfile, opts syncer.ExportOpts) tailscaleProfilePayload {
	pl := tailscaleProfilePayload{
		Name:            strings.TrimSpace(p.Name),
		ServerURL:       store.NormalizeTailscaleControlURL(p.ServerURL),
		HeadscaleHostID: store.SanitizeSyncHeadscaleHost(p.HeadscaleHostID),
		DefaultUser:     strings.TrimSpace(p.DefaultUser),
	}
	if opts.IncludeCredentials {
		pl.APIKey = strings.TrimSpace(p.APIKey)
	}
	return pl
}

func (a *TailscaleAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	profiles, err := a.st.ListTailscaleControlProfiles()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(profiles))
	for _, p := range profiles {
		pl := profileToPayload(p, opts)
		if pl.ServerURL == "" {
			continue
		}
		raw, hash := syncer.MarshalAndHash(pl)
		out = append(out, syncer.ChangeRecord{
			EntityType: "control_profile",
			EntityID:   p.ID,
			Hash:       hash,
			Payload:    raw,
		})
	}
	return out, nil
}

func (a *TailscaleAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType != "control_profile" {
		return nil, nil
	}
	profiles, err := a.st.ListTailscaleControlProfiles()
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		if p.ID == entityID {
			pl := profileToPayload(p, opts)
			raw, hash := syncer.MarshalAndHash(pl)
			return &syncer.ChangeRecord{
				EntityType: "control_profile",
				EntityID:   p.ID,
				Hash:       hash,
				Payload:    raw,
			}, nil
		}
	}
	return nil, nil
}

func (a *TailscaleAdapter) findProfile(id string) (*store.TailscaleControlProfile, error) {
	profiles, err := a.st.ListTailscaleControlProfiles()
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].ID == id {
			p := profiles[i]
			return &p, nil
		}
	}
	return nil, nil
}

func (a *TailscaleAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	// Backward compatibility: import legacy v1 config/tailscale record as URL-keyed profiles.
	if rec.EntityType == "config" {
		return a.applyLegacyConfig(rec)
	}
	if rec.EntityType != "control_profile" {
		return syncer.ApplyResult{Applied: false}, nil
	}

	loc, err := a.findProfile(rec.EntityID)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	localExists := loc != nil
	var localRaw json.RawMessage
	var localHash string
	if localExists {
		localRaw, localHash = syncer.MarshalAndHash(profileToPayload(*loc, syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials}))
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
			removed, err := a.st.SyncDeleteTailscaleControlProfile(rec.EntityID)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "", NewHLC: rec.HLC, NotifyChange: removed}, nil
		case syncer.DecisionKeepLocal:
			return syncer.ApplyResult{Applied: true, NeedsPush: true, NewHash: "", NewHLC: dec.BestHLC}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil
	}

	var rem tailscaleProfilePayload
	if err := json.Unmarshal(rec.Payload, &rem); err != nil {
		return syncer.ApplyResult{}, err
	}
	rem.ServerURL = store.NormalizeTailscaleControlURL(rem.ServerURL)
	if rem.ServerURL == "" {
		return syncer.ApplyResult{Applied: false}, nil
	}
	rem.Name = strings.TrimSpace(rem.Name)
	rem.HeadscaleHostID = store.SanitizeSyncHeadscaleHost(rem.HeadscaleHostID)
	rem.DefaultUser = strings.TrimSpace(rem.DefaultUser)
	rem.APIKey = strings.TrimSpace(rem.APIKey)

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
		p := store.TailscaleControlProfile{
			ID:              store.TailscaleControlProfileID(rem.ServerURL),
			Name:            rem.Name,
			ServerURL:       rem.ServerURL,
			HeadscaleHostID: rem.HeadscaleHostID,
			DefaultUser:     rem.DefaultUser,
		}
		preserveKey := !opts.IncludeCredentials || rem.APIKey == ""
		if opts.IncludeCredentials && rem.APIKey != "" {
			p.APIKey = rem.APIKey
		}
		if err := a.st.SyncUpsertTailscaleControlProfile(p, preserveKey); err != nil {
			return syncer.ApplyResult{}, err
		}
		newHash := rec.Hash
		if !opts.IncludeCredentials && rem.APIKey != "" {
			if saved, err := a.findProfile(p.ID); err == nil && saved != nil {
				_, newHash = syncer.MarshalAndHash(profileToPayload(*saved, syncer.ExportOpts{IncludeCredentials: false}))
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
		merged := rem
		if !remoteWins && loc != nil {
			if loc.Name != "" {
				merged.Name = loc.Name
			}
			if loc.HeadscaleHostID != "" {
				merged.HeadscaleHostID = loc.HeadscaleHostID
			}
			if loc.DefaultUser != "" {
				merged.DefaultUser = loc.DefaultUser
			}
			if opts.IncludeCredentials && loc.APIKey != "" {
				merged.APIKey = loc.APIKey
			}
		} else if loc != nil {
			// Fill empty remote fields from local so non-overlapping edits combine cleanly.
			if merged.Name == "" {
				merged.Name = loc.Name
			}
			if merged.HeadscaleHostID == "" {
				merged.HeadscaleHostID = loc.HeadscaleHostID
			}
			if merged.DefaultUser == "" {
				merged.DefaultUser = loc.DefaultUser
			}
		}

		var conf *store.SyncConflict
		if loc != nil && ((loc.Name != rem.Name && loc.Name != "" && rem.Name != "") ||
			(loc.HeadscaleHostID != rem.HeadscaleHostID && loc.HeadscaleHostID != "" && rem.HeadscaleHostID != "") ||
			(loc.DefaultUser != rem.DefaultUser && loc.DefaultUser != "" && rem.DefaultUser != "")) {
			winner := "local"
			if remoteWins {
				winner = "remote"
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: store.SyncModTailscale, EntityType: "control_profile", EntityID: rec.EntityID,
				Kind: "field_conflict", Winner: winner, Label: "控制服务器 " + rem.ServerURL,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}

		p := store.TailscaleControlProfile{
			ID:              store.TailscaleControlProfileID(merged.ServerURL),
			Name:            merged.Name,
			ServerURL:       merged.ServerURL,
			HeadscaleHostID: store.SanitizeSyncHeadscaleHost(merged.HeadscaleHostID),
			DefaultUser:     merged.DefaultUser,
		}
		preserveKey := !opts.IncludeCredentials || merged.APIKey == ""
		if opts.IncludeCredentials && merged.APIKey != "" {
			p.APIKey = merged.APIKey
		}
		if err := a.st.SyncUpsertTailscaleControlProfile(p, preserveKey); err != nil {
			return syncer.ApplyResult{}, err
		}
		// Compute hash consistent with export (without credentials when IncludeCredentials is false).
		mergedExport := profileToPayload(p, syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials})
		if preserveKey && opts.IncludeCredentials && loc != nil && p.APIKey == "" {
			mergedExport.APIKey = loc.APIKey
		}
		_, mergedHash := syncer.MarshalAndHash(mergedExport)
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

func (a *TailscaleAdapter) applyLegacyConfig(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	if rec.Deleted {
		return syncer.ApplyResult{Applied: false}, nil
	}
	var rem legacyTailscalePayload
	if err := json.Unmarshal(rec.Payload, &rem); err != nil {
		return syncer.ApplyResult{}, err
	}
	servers := store.ParseTailscaleLoginServers(strings.Join(rem.LoginServers, ","))
	hostID := store.SanitizeSyncHeadscaleHost(rem.HeadscaleHost)
	user := strings.TrimSpace(rem.HeadscaleUser)
	changed := false
	for i, srv := range servers {
		p := store.TailscaleControlProfile{
			ServerURL: srv,
		}
		if i == 0 {
			p.HeadscaleHostID = hostID
			p.DefaultUser = user
		}
		if err := a.st.SyncUpsertTailscaleControlProfile(p, true); err == nil {
			changed = true
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: changed}, nil
}

func (a *TailscaleAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if entityType != "control_profile" {
		return nil
	}
	if deleted {
		return a.st.DeleteTailscaleControlProfile(entityID)
	}
	var p tailscaleProfilePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	prof := store.TailscaleControlProfile{
		Name:            p.Name,
		ServerURL:       p.ServerURL,
		HeadscaleHostID: store.SanitizeSyncHeadscaleHost(p.HeadscaleHostID),
		DefaultUser:     p.DefaultUser,
	}
	preserveKey := !opts.IncludeCredentials || strings.TrimSpace(p.APIKey) == ""
	if opts.IncludeCredentials && strings.TrimSpace(p.APIKey) != "" {
		prof.APIKey = strings.TrimSpace(p.APIKey)
	}
	_, err := a.st.UpsertTailscaleControlProfile(prof, preserveKey)
	return err
}

func (a *TailscaleAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		if rec.EntityType == "config" {
			if _, err := a.applyLegacyConfig(rec); err == nil {
				res.Restored++
			} else {
				res.Skipped++
			}
			continue
		}
		if rec.EntityType != "control_profile" {
			continue
		}
		var pl tailscaleProfilePayload
		if json.Unmarshal(rec.Payload, &pl) != nil || strings.TrimSpace(pl.ServerURL) == "" {
			res.Skipped++
			continue
		}
		prof := store.TailscaleControlProfile{
			Name:            pl.Name,
			ServerURL:       pl.ServerURL,
			HeadscaleHostID: store.SanitizeSyncHeadscaleHost(pl.HeadscaleHostID),
			DefaultUser:     pl.DefaultUser,
		}
		preserveKey := !opts.IncludeCredentials || strings.TrimSpace(pl.APIKey) == ""
		if opts.IncludeCredentials && strings.TrimSpace(pl.APIKey) != "" {
			prof.APIKey = strings.TrimSpace(pl.APIKey)
		}
		if err := a.st.SyncUpsertTailscaleControlProfile(prof, preserveKey); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	return res, nil
}
