package adapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dashbord/internal/store"

	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/workbench/syncer"
)

// HostsAdapter syncs static hosts configuration, init_scripts (custom scripts & pinned quick-command metadata),
// and host_actions_prefs.
//   - Managed ssh_keys live in PreferencesAdapter (cross-module credential vault); any legacy ssh_key records
//     in remote logs/snapshots from older versions are silently ignored.
//   - Runtime probe fields (status, cpu, mem, disk, uptime, last_checked_at, installed_tools, components, etc.) are strictly excluded.
//   - key_file paths are normalized to ~/ relative to the user's home directory; disk private keys are NEVER read or uploaded.
//   - Machine-local key_file overrides (host_local_overrides) are NEVER synced.
//   - Sensitive credentials (password, key_content, sudo_password) are ONLY included when sync_credentials is enabled.
type HostsAdapter struct {
	st *store.Store
}

func NewHostsAdapter(st *store.Store) *HostsAdapter {
	return &HostsAdapter{st: st}
}

func (a *HostsAdapter) Module() string { return store.SyncModHosts }

type hostPayload struct {
	Name              string    `json:"name"`
	GroupName         string    `json:"group_name"`
	Host              string    `json:"host"`
	Port              int       `json:"port"`
	Username          string    `json:"username"`
	AuthType          string    `json:"auth_type"`
	KeyPath           string    `json:"key_path"`
	SSHKeyID          string    `json:"ssh_key_id"`
	UseSSHPassForSudo bool      `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string    `json:"jump_host_id"`
	ViaProxy          bool      `json:"via_proxy"`
	HostKeyFP         string    `json:"host_key_fp"`
	Password          string    `json:"password,omitempty"`
	KeyContent        string    `json:"key_content,omitempty"`
	SudoPassword      string    `json:"sudo_password,omitempty"`
	HasSecrets        bool      `json:"has_secrets,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// initScriptPayload omits created_at/updated_at so identically seeded builtin scripts across devices
// always produce the same canonical hash (zero ping-pong).
type initScriptPayload struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	Category         string `json:"category"`
	Script           string `json:"script"`
	Platforms        string `json:"platforms"`
	PinnedToHostMenu bool   `json:"pinned_to_host_menu"`
	ExecMode         string `json:"exec_mode"`
	SortOrder        int    `json:"sort_order"`
}

// normalizeKeyPath replaces the current user's home directory prefix with "~/".
// Never reads or touches disk files.
func normalizeKeyPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanHome := filepath.Clean(home)
	cleanP := filepath.Clean(p)
	if cleanP == cleanHome {
		return "~"
	}
	if strings.HasPrefix(cleanP, cleanHome+string(filepath.Separator)) {
		rel := strings.TrimPrefix(cleanP, cleanHome+string(filepath.Separator))
		return "~/" + filepath.ToSlash(rel)
	}
	return p
}

func (a *HostsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	// 1. Hosts sorted topologically (bastions before hosts using them).
	hosts, err := a.st.DeployStore().ListHosts()
	if err != nil {
		return nil, err
	}
	ordered := topoSortHosts(hosts)
	for _, hst := range ordered {
		p := hostPayload{
			Name:              hst.Name,
			GroupName:         hst.GroupName,
			Host:              hst.Host,
			Port:              hst.Port,
			Username:          hst.Username,
			AuthType:          hst.AuthType,
			KeyPath:           normalizeKeyPath(hst.KeyPath),
			SSHKeyID:          hst.SSHKeyID,
			UseSSHPassForSudo: hst.UseSSHPassForSudo,
			JumpHostID:        hst.JumpHostID,
			ViaProxy:          hst.ViaProxy,
			HostKeyFP:         hst.HostKeyFP,
			CreatedAt:         hst.CreatedAt.UTC().Truncate(time.Second),
		}
		if opts.IncludeCredentials {
			p.Password = hst.Password
			// For managed_key hosts, key material lives in ssh_keys (not duplicated into hosts.key_content).
			if hst.AuthType == "key_content" {
				p.KeyContent = hst.KeyContent
			}
			p.SudoPassword = hst.SudoPassword
			p.HasSecrets = true
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "host",
			EntityID:   hst.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 3. Init scripts & host quick commands (custom scripts + builtin pin/exec_mode/sort_order).
	scripts, err := a.st.DeployStore().ListInitScripts()
	if err != nil {
		return nil, err
	}
	for _, sc := range scripts {
		p := initScriptPayload{
			Name:             sc.Name,
			Description:      sc.Description,
			Category:         sc.Category,
			Script:           sc.Script,
			Platforms:        store.NormalizePlatforms(sc.Platforms),
			PinnedToHostMenu: sc.PinnedToHostMenu,
			ExecMode:         sc.ExecMode,
			SortOrder:        sc.SortOrder,
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "init_script",
			EntityID:   sc.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 4. Host quick-action preferences (extension visibility/order & pinned built-in items).
	if prefs, err := a.st.GetHostActionsPrefs(); err == nil {
		norm := store.NormalizeHostActionsPrefs(prefs)
		raw, _ := json.Marshal(norm)
		h, _ := syncer.CanonicalHash(norm)
		out = append(out, syncer.ChangeRecord{
			EntityType: "host_actions_prefs",
			EntityID:   "default",
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func topoSortHosts(hosts []hostmodel.Host) []hostmodel.Host {
	byID := map[string]hostmodel.Host{}
	for _, h := range hosts {
		byID[h.ID] = h
	}
	visited := map[string]bool{}
	out := make([]hostmodel.Host, 0, len(hosts))
	var visit func(id string)
	visit = func(id string) {
		if visited[id] {
			return
		}
		h, ok := byID[id]
		if !ok {
			return
		}
		visited[id] = true
		if h.JumpHostID != "" && !visited[h.JumpHostID] {
			visit(h.JumpHostID)
		}
		out = append(out, h)
	}
	for _, h := range hosts {
		visit(h.ID)
	}
	return out
}

func (a *HostsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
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

func (a *HostsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "host":
		var p hostPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModHosts, EntityType: "host", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				hosts, err := a.st.DeployStore().ListHosts()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, hst := range hosts {
					if hst.ID == rec.EntityID {
						lp := hostPayload{
							Name: hst.Name, GroupName: hst.GroupName, Host: hst.Host, Port: hst.Port,
							Username: hst.Username, AuthType: hst.AuthType, KeyPath: normalizeKeyPath(hst.KeyPath),
							SSHKeyID: hst.SSHKeyID, UseSSHPassForSudo: hst.UseSSHPassForSudo,
							JumpHostID: hst.JumpHostID, ViaProxy: hst.ViaProxy, HostKeyFP: hst.HostKeyFP,
							CreatedAt: hst.CreatedAt.UTC().Truncate(time.Second),
						}
						if opts.IncludeCredentials {
							lp.Password = hst.Password
							if hst.AuthType == "key_content" {
								lp.KeyContent = hst.KeyContent
							}
							lp.SudoPassword = hst.SudoPassword
							lp.HasSecrets = true
						}
						raw, h := syncer.MarshalAndHash(lp)
						lbl := hst.Name
						if lbl == "" {
							lbl = hst.Host
						}
						return true, h, raw, lbl, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string {
				if p.Name != "" {
					return p.Name
				}
				return p.Host
			},
			ApplyRemote: func() (bool, error) {
				includeSecrets := opts.IncludeCredentials && p.HasSecrets
				err := a.st.DeployStore().SyncUpsertHost(deploystore.HostSyncRow{
					ID: rec.EntityID, Name: p.Name, GroupName: p.GroupName, Host: p.Host, Port: p.Port,
					Username: p.Username, AuthType: p.AuthType, KeyPath: p.KeyPath, SSHKeyID: p.SSHKeyID,
					UseSSHPassForSudo: p.UseSSHPassForSudo, JumpHostID: p.JumpHostID, ViaProxy: p.ViaProxy,
					HostKeyFP: p.HostKeyFP, Password: p.Password, KeyContent: p.KeyContent, SudoPassword: p.SudoPassword,
					CreatedAt: p.CreatedAt,
				}, includeSecrets)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.DeployStore().SyncDeleteHost(rec.EntityID) },
		})

	case "init_script":
		var p initScriptPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModHosts, EntityType: "init_script", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				scripts, err := a.st.DeployStore().ListInitScripts()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, sc := range scripts {
					if sc.ID == rec.EntityID {
						lp := initScriptPayload{
							Name: sc.Name, Description: sc.Description, Category: sc.Category, Script: sc.Script,
							Platforms: store.NormalizePlatforms(sc.Platforms), PinnedToHostMenu: sc.PinnedToHostMenu,
							ExecMode: sc.ExecMode, SortOrder: sc.SortOrder,
						}
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, sc.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.DeployStore().SyncUpsertInitScript(hostmodel.InitScript{
					ID: rec.EntityID, Name: p.Name, Description: p.Description, Category: p.Category,
					Script: p.Script, Platforms: p.Platforms, PinnedToHostMenu: p.PinnedToHostMenu,
					ExecMode: p.ExecMode, SortOrder: p.SortOrder,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.DeployStore().SyncDeleteInitScript(rec.EntityID) },
		})

	case "host_actions_prefs":
		if rec.Deleted {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p store.HostActionsPrefs
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModHosts, EntityType: "host_actions_prefs", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				prefs, err := a.st.GetHostActionsPrefs()
				if err != nil {
					return false, "", nil, "机器快捷操作偏好", nil
				}
				norm := store.NormalizeHostActionsPrefs(prefs)
				raw, h := syncer.MarshalAndHash(norm)
				return true, h, raw, "机器快捷操作偏好", nil
			},
			RemoteLabel: func() string { return "机器快捷操作偏好" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveHostActionsPrefs(p)
				return err == nil, err
			},
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *HostsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "host":
		if deleted {
			_ = a.st.DeployStore().SyncDeleteHost(entityID)
			a.st.RecordSyncChange(store.SyncModHosts, "host", entityID, true)
			return nil
		}
		var p hostPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.DeployStore().SyncUpsertHost(deploystore.HostSyncRow{
			ID: entityID, Name: p.Name, GroupName: p.GroupName, Host: p.Host, Port: p.Port,
			Username: p.Username, AuthType: p.AuthType, KeyPath: p.KeyPath, SSHKeyID: p.SSHKeyID,
			UseSSHPassForSudo: p.UseSSHPassForSudo, JumpHostID: p.JumpHostID, ViaProxy: p.ViaProxy,
			HostKeyFP: p.HostKeyFP, Password: p.Password, KeyContent: p.KeyContent, SudoPassword: p.SudoPassword,
			CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModHosts, "host", entityID, false)
		return nil
	case "init_script":
		if deleted {
			_ = a.st.DeployStore().SyncDeleteInitScript(entityID)
			a.st.RecordSyncChange(store.SyncModHosts, "init_script", entityID, true)
			return nil
		}
		var p initScriptPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.DeployStore().SyncUpsertInitScript(hostmodel.InitScript{
			ID: entityID, Name: p.Name, Description: p.Description, Category: p.Category,
			Script: p.Script, Platforms: p.Platforms, PinnedToHostMenu: p.PinnedToHostMenu,
			ExecMode: p.ExecMode, SortOrder: p.SortOrder,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModHosts, "init_script", entityID, false)
		return nil
	case "host_actions_prefs":
		var p store.HostActionsPrefs
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncSaveHostActionsPrefs(p); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModHosts, "host_actions_prefs", "default", false)
		return nil
	}
	return nil
}

func (a *HostsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	// Pass 1: hosts (legacy ssh_key records from older snapshots are silently ignored)
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "host" {
			continue
		}
		var p hostPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		err := a.st.DeployStore().SyncUpsertHost(deploystore.HostSyncRow{
			ID: rec.EntityID, Name: p.Name, GroupName: p.GroupName, Host: p.Host, Port: p.Port,
			Username: p.Username, AuthType: p.AuthType, KeyPath: p.KeyPath, SSHKeyID: p.SSHKeyID,
			UseSSHPassForSudo: p.UseSSHPassForSudo, JumpHostID: p.JumpHostID, ViaProxy: p.ViaProxy,
			HostKeyFP: p.HostKeyFP, Password: p.Password, KeyContent: p.KeyContent, SudoPassword: p.SudoPassword,
			CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets)
		if err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	// Pass 3: init_scripts & host_actions_prefs
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "init_script":
			var p initScriptPayload
			if json.Unmarshal(rec.Payload, &p) != nil {
				res.Skipped++
				continue
			}
			if err := a.st.DeployStore().SyncUpsertInitScript(hostmodel.InitScript{
				ID: rec.EntityID, Name: p.Name, Description: p.Description, Category: p.Category,
				Script: p.Script, Platforms: p.Platforms, PinnedToHostMenu: p.PinnedToHostMenu,
				ExecMode: p.ExecMode, SortOrder: p.SortOrder,
			}); err == nil {
				res.Restored++
			} else {
				res.Skipped++
			}
		case "host_actions_prefs":
			var p store.HostActionsPrefs
			if json.Unmarshal(rec.Payload, &p) != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncSaveHostActionsPrefs(p); err == nil {
				res.Restored++
			} else {
				res.Skipped++
			}
		}
	}
	return res, nil
}
