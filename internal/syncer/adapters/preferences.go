package adapters

import (
	"encoding/json"
	"time"

	workbench "github.com/tp-life/workbench"
	wbai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	hostmodel "dashbord/modules/hostkit/model"
)

// NewPreferencesAdapter returns the kernel preferences adapter (github.com/tp-life/workbench/syncer)
// with the flagship host's items plus moduleSpecs, the items modules contribute (App.PrefSpecs:
// notes_image_store from notes; schedule_settings, planner_settings, ai_user_profile from
// schedule). The host's items are global portable preferences, cross-module credentials and
// third-party integration settings:
// - ssh_key (managed SSH private keys; private_key/passphrase guarded by sync_credentials)
// - git_account (remote Git hosting accounts; token guarded by sync_credentials)
// - cloudflare (DefaultZoneID/Name/Proxied; APIToken guarded by sync_credentials)
// - ai (Provider/BaseURL/Model/Effort/ViaProxy; APIKey guarded by sync_credentials)
// - github (PreferToken; Token guarded by sync_credentials)
// - workbench_layout (home widget order, visibility, spans, sidebar placement)
// - sidebar_order (left rail module order & overflow hidden set)
// - weekly_review (auto-gen toggle, schedule time, included modules, parent note ID; excludes weekly_review_local)
//
// Spec Order (host and module items interleaved) reproduces the record order of the former
// hand-written adapter (ssh_key → git_account → prefs), so payload bytes and CanonicalHash values
// are unchanged. Machine-local settings (panel
// password/session secret, local sudo password, sync config/device_id, and per-device feature
// module switches in features_local) are strictly excluded.
func NewPreferencesAdapter(st *store.Store, moduleSpecs ...syncer.PrefEntitySpec) *syncer.PreferencesAdapter {
	a := syncer.NewPreferencesAdapter(st.RecordSyncChange, PreferenceSpecs(st)...)
	a.Register(moduleSpecs...)
	return a
}

// Preference spec orders (lower first; referenced entities first). Modules' items take the gaps:
// notes.PrefOrderImageStore (60), schedule.PrefOrderScheduleSettings / PlannerSettings /
// AIUserProfile (100 / 110 / 120).
const (
	prefOrderSSHKey     = 10
	prefOrderGitAccount = 20
	prefOrderCloudflare = 30
	prefOrderAI         = workbench.PrefOrderAI // 40
	prefOrderGitHub     = 50
	prefOrderLayout     = workbench.PrefOrderLayout // 70
	prefOrderSidebar    = 80
	prefOrderWeekly     = 90
	prefOrderMCP        = 95
	prefOrderBriefing   = 96
	prefOrderVoice      = 97
)

func sshKeyToPayload(k store.SSHKey, includeCreds bool) sshKeyPayload {
	p := sshKeyPayload{Name: k.Name, Fingerprint: k.Fingerprint, CreatedAt: k.CreatedAt.UTC().Truncate(time.Second)}
	if includeCreds {
		p.PrivateKey, p.Passphrase, p.HasSecrets = k.PrivateKey, k.Passphrase, true
	}
	return p
}

func payloadName(raw json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &p)
	return p.Name
}

// singleton builds a "pref" spec that exports only once the app_settings row exists.
func singleton(st *store.Store, id, label, settingKey string, order int, export func(opts syncer.ExportOpts) (any, error), apply func(raw json.RawMessage, opts syncer.ApplyOpts) error) syncer.PrefEntitySpec {
	return syncer.PrefEntitySpec{
		ID: id, Label: label, Order: order,
		Export: func(opts syncer.ExportOpts) (any, bool, error) {
			if !st.HasAppSetting(settingKey) {
				return nil, false, nil
			}
			p, err := export(opts)
			if err != nil || p == nil {
				return nil, false, err
			}
			return p, true, nil
		},
		Apply: func(raw json.RawMessage, opts syncer.ApplyOpts) (bool, error) {
			err := apply(raw, opts)
			return err == nil, err
		},
	}
}

func unmarshalInto[T any](raw json.RawMessage, v *T) error { return json.Unmarshal(raw, v) }

// PreferenceSpecs are the flagship host's own preference items.
func PreferenceSpecs(st *store.Store) []syncer.PrefEntitySpec {
	return []syncer.PrefEntitySpec{
		{
			EntityType: "ssh_key", Order: prefOrderSSHKey, RemoteLabel: payloadName,
			List: func(opts syncer.ExportOpts) ([]syncer.PrefEntity, error) {
				keys, err := st.ListSSHKeys()
				if err != nil {
					return nil, err
				}
				out := make([]syncer.PrefEntity, 0, len(keys))
				for _, k := range keys {
					out = append(out, syncer.PrefEntity{ID: k.ID, Label: k.Name, Payload: sshKeyToPayload(k, opts.IncludeCredentials)})
				}
				return out, nil
			},
			Upsert: func(id string, raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p sshKeyPayload
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				k := store.SSHKey{ID: id, Name: p.Name, Fingerprint: p.Fingerprint, CreatedAt: p.CreatedAt}
				if opts.IncludeCredentials && p.HasSecrets {
					k.PrivateKey, k.Passphrase = p.PrivateKey, p.Passphrase
				}
				return st.SyncUpsertSSHKey(k)
			},
			Delete: st.SyncDeleteSSHKey,
		},
		{
			EntityType: "git_account", Order: prefOrderGitAccount, RemoteLabel: payloadName,
			List: func(opts syncer.ExportOpts) ([]syncer.PrefEntity, error) {
				accs, err := st.ListGitAccounts()
				if err != nil {
					return nil, err
				}
				out := make([]syncer.PrefEntity, 0, len(accs))
				for _, acc := range accs {
					p := toGitAccountPayload(acc, opts.IncludeCredentials)
					out = append(out, syncer.PrefEntity{ID: acc.ID, Label: p.Name, Payload: p})
				}
				return out, nil
			},
			Upsert: func(id string, raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p gitAccountPayload
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				return st.SyncUpsertGitAccount(store.GitAccount{
					ID: id, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
					Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
					SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
				}, opts.IncludeCredentials && p.HasSecrets)
			},
			Delete: st.SyncDeleteGitAccount,
		},
		singleton(st, "cloudflare", "Cloudflare DNS 配置", "cloudflare", prefOrderCloudflare,
			func(opts syncer.ExportOpts) (any, error) {
				cf, err := st.GetCloudflareConfig()
				if err != nil || cf == nil {
					return nil, err
				}
				p := cloudflarePrefPayload{DefaultZoneID: cf.DefaultZoneID, DefaultZoneName: cf.DefaultZoneName, DefaultProxied: cf.DefaultProxied}
				if opts.IncludeCredentials {
					p.APIToken = cf.APIToken
					p.HasSecrets = true
				}
				return p, nil
			},
			func(raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p cloudflarePrefPayload
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.SyncSaveCloudflareConfig(hostmodel.CloudflareConfig{
					APIToken: p.APIToken, DefaultZoneID: p.DefaultZoneID, DefaultZoneName: p.DefaultZoneName, DefaultProxied: p.DefaultProxied,
				}, opts.IncludeCredentials && p.HasSecrets)
			}),
		workbench.AIPrefSpec(prefOrderAI, func() bool { return st.HasAppSetting("ai") }, st.GetAISettings,
			func(in wbai.Settings, includeSecrets bool) error { return st.SyncSaveAISettings(in, includeSecrets) }),
		singleton(st, "github", "GitHub 访问配置", "github", prefOrderGitHub,
			func(opts syncer.ExportOpts) (any, error) {
				gh, err := st.GetGitHubSettings()
				if err != nil {
					return nil, err
				}
				p := githubPrefPayload{PreferToken: gh.PreferToken}
				if opts.IncludeCredentials {
					p.Token = gh.Token
					p.HasSecrets = true
				}
				return p, nil
			},
			func(raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p githubPrefPayload
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.SyncSaveGitHubSettings(store.GitHubSettings{Token: p.Token, PreferToken: p.PreferToken}, opts.IncludeCredentials && p.HasSecrets)
			}),
		syncer.LayoutPrefSpec("workbench_layout", "首页工作台布局", prefOrderLayout,
			func() bool { return st.HasAppSetting("workbench_layout") }, st.GetWorkbenchLayout, st.SyncSaveWorkbenchLayout),
		syncer.LayoutPrefSpec("sidebar_order", "侧栏固定与排序", prefOrderSidebar,
			func() bool { return st.HasAppSetting("sidebar_order") }, st.GetSidebarOrder, st.SyncSaveSidebarOrder),
		singleton(st, "weekly_review", "每周回顾设置", "weekly_review", prefOrderWeekly,
			func(syncer.ExportOpts) (any, error) {
				wr, err := st.GetWeeklyReviewSettings()
				if err != nil {
					return nil, err
				}
				return wr, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var wr store.WeeklyReviewSettings
				if err := unmarshalInto(raw, &wr); err != nil {
					return err
				}
				return st.SyncSaveWeeklyReviewSettings(wr)
			}),
		singleton(st, "mcp_prefs", "MCP 模块暴露偏好", "mcp_prefs", prefOrderMCP,
			func(syncer.ExportOpts) (any, error) {
				p, err := st.GetMCPPrefs()
				if err != nil {
					return nil, err
				}
				return p, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var p store.MCPPrefs
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.SyncSaveMCPPrefs(p)
			}),
		singleton(st, "briefing_prefs", "晨间简报内容与音色偏好", "briefing_prefs", prefOrderBriefing,
			func(syncer.ExportOpts) (any, error) {
				p, err := st.GetBriefingPrefs()
				if err != nil {
					return nil, err
				}
				return p, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var p store.BriefingPrefs
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.SyncSaveBriefingPrefs(p)
			}),
		// 单例只导出音色标识。导入、快照和整机恢复共用无回环的写入路径。
		singleton(st, store.LocalVoiceKey, "本地听书默认音色", store.LocalVoiceKey, prefOrderVoice,
			// 参数为导出选项，无凭据字段。返回音色或读取错误。
			func(syncer.ExportOpts) (any, error) { return st.GetLocalVoice() },
			// raw 为远端原始 JSON，合入选项不影响音色。返回解析、校验或保存错误。
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var voice string
				if err := json.Unmarshal(raw, &voice); err != nil {
					return err
				}
				return st.SyncSaveLocalVoice(voice)
			}),
	}
}

type sshKeyPayload struct {
	Name        string    `json:"name"`
	Fingerprint string    `json:"fingerprint"`
	PrivateKey  string    `json:"private_key,omitempty"`
	Passphrase  string    `json:"passphrase,omitempty"`
	HasSecrets  bool      `json:"has_secrets,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type gitAccountPayload struct {
	Name            string    `json:"name"`
	Provider        string    `json:"provider"`
	BaseURL         string    `json:"base_url"`
	Username        string    `json:"username"`
	DefaultProtocol string    `json:"default_protocol"`
	SSHKeyID        string    `json:"ssh_key_id,omitempty"`
	ViaProxy        bool      `json:"via_proxy"`
	Token           string    `json:"token,omitempty"`
	HasSecrets      bool      `json:"has_secrets,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func toGitAccountPayload(a store.GitAccount, includeCreds bool) gitAccountPayload {
	p := gitAccountPayload{
		Name:            a.Name,
		Provider:        a.Provider,
		BaseURL:         a.BaseURL,
		Username:        a.Username,
		DefaultProtocol: a.DefaultProtocol,
		SSHKeyID:        a.SSHKeyID,
		ViaProxy:        a.ViaProxy,
		CreatedAt:       a.CreatedAt.UTC().Truncate(time.Second),
	}
	if includeCreds {
		p.Token = a.Token
		p.HasSecrets = true
	}
	return p
}

type cloudflarePrefPayload struct {
	DefaultZoneID   string `json:"default_zone_id"`
	DefaultZoneName string `json:"default_zone_name"`
	DefaultProxied  bool   `json:"default_proxied"`
	APIToken        string `json:"api_token,omitempty"`
	HasSecrets      bool   `json:"has_secrets,omitempty"`
}

type githubPrefPayload struct {
	PreferToken bool   `json:"prefer_token"`
	Token       string `json:"token,omitempty"`
	HasSecrets  bool   `json:"has_secrets,omitempty"`
}
