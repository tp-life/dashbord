package adapters

import (
	"encoding/json"
	"time"

	"dashbord/internal/store"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
	workbench "github.com/tp-life/workbench"
	wbai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/syncer"
)

// NewPreferencesAdapter returns the kernel preferences adapter (github.com/tp-life/workbench/syncer)
// with the flagship's items. It syncs global portable preferences, cross-module credentials and
// third-party integration settings:
// - ssh_key (managed SSH private keys; private_key/passphrase guarded by sync_credentials)
// - git_account (remote Git hosting accounts; token guarded by sync_credentials)
// - cloudflare (DefaultZoneID/Name/Proxied; APIToken guarded by sync_credentials)
// - ai (Provider/BaseURL/Model/Effort/ViaProxy; APIKey guarded by sync_credentials)
// - github (PreferToken; Token guarded by sync_credentials)
// - notes_image_store (notes.image_store only; SecretKey guarded by sync_credentials; never touches typography)
// - workbench_layout (home widget order, visibility, spans, sidebar placement)
// - sidebar_order (left rail module order & overflow hidden set)
// - weekly_review (auto-gen toggle, schedule time, included modules, parent note ID; excludes weekly_review_local)
// - schedule_settings, planner_settings (note unlock password guarded), ai_user_profile
//
// Spec Order reproduces the record order of the former hand-written adapter (ssh_key → git_account
// → prefs), so payload bytes and CanonicalHash values are unchanged. Machine-local settings (panel
// password/session secret, local sudo password, sync config/device_id, and per-device feature
// module switches in features_local) are strictly excluded.
func NewPreferencesAdapter(st *store.Store) *syncer.PreferencesAdapter {
	return syncer.NewPreferencesAdapter(st.RecordSyncChange, PreferenceSpecs(st)...)
}

// Preference spec orders (lower first; referenced entities first).
const (
	prefOrderSSHKey     = 10
	prefOrderGitAccount = 20
	prefOrderCloudflare = 30
	prefOrderAI         = workbench.PrefOrderAI // 40
	prefOrderGitHub     = 50
	prefOrderImageStore = 60
	prefOrderLayout     = workbench.PrefOrderLayout // 70
	prefOrderSidebar    = 80
	prefOrderWeekly     = 90
	prefOrderSchedule   = 100
	prefOrderPlanner    = 110
	prefOrderAIProfile  = 120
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

// PreferenceSpecs are the flagship's preference items.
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
		singleton(st, "notes_image_store", "笔记图床配置", "notes", prefOrderImageStore,
			func(opts syncer.ExportOpts) (any, error) {
				ns, err := st.NotesStore().GetNotesSettings()
				if err != nil {
					return nil, err
				}
				prev, _ := st.GetSyncState(store.SyncModPreferences, "pref", "notes_image_store")
				if !isCustomImageStore(ns.ImageStore) && (prev == nil || prev.BaseHash == "") {
					return nil, nil
				}
				img := ns.ImageStore
				p := imageStorePrefPayload{
					Type: img.Type, AssetSourceID: img.AssetSourceID, Provider: img.Provider, Endpoint: img.Endpoint,
					Region: img.Region, Bucket: img.Bucket, AccessKey: img.AccessKey, Prefix: img.Prefix,
					PublicBase: img.PublicBase, PathStyle: img.PathStyle, PublicACL: img.PublicACL,
				}
				if opts.IncludeCredentials {
					p.SecretKey = img.SecretKey
					p.HasSecrets = true
				}
				return p, nil
			},
			func(raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p imageStorePrefPayload
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.NotesStore().SyncSaveNotesImageStore(modnotes.ImageStore{
					Type: p.Type, AssetSourceID: p.AssetSourceID, Provider: p.Provider, Endpoint: p.Endpoint,
					Region: p.Region, Bucket: p.Bucket, AccessKey: p.AccessKey, SecretKey: p.SecretKey,
					Prefix: p.Prefix, PublicBase: p.PublicBase, PathStyle: p.PathStyle, PublicACL: p.PublicACL,
				}, opts.IncludeCredentials && p.HasSecrets)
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
		singleton(st, "schedule_settings", "日程设置", "schedule_settings", prefOrderSchedule,
			func(syncer.ExportOpts) (any, error) {
				cfg, err := st.ScheduleStore().GetScheduleSettings()
				if err != nil {
					return nil, err
				}
				return cfg, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				cfg := modschedule.DefaultScheduleSettings()
				if err := unmarshalInto(raw, &cfg); err != nil {
					return err
				}
				return st.ScheduleStore().SyncSaveScheduleSettings(cfg)
			}),
		singleton(st, "planner_settings", "每日规划设置", "planner_settings", prefOrderPlanner,
			func(opts syncer.ExportOpts) (any, error) {
				ps, err := st.ScheduleStore().GetPlannerSettings()
				if err != nil {
					return nil, err
				}
				p := plannerSettingsPrefPayload{
					AutoDailyEnabled: ps.AutoDailyEnabled, AutoDailyHour: ps.AutoDailyHour, AutoDailyMinute: ps.AutoDailyMinute,
					MaxDailyFocus: ps.MaxDailyFocus, WorkdayHours: ps.WorkdayHours, WeekendHours: ps.WeekendHours,
					Sources: ps.Sources, NoteDigestRecentDays: ps.NoteDigestRecentDays, NoteDigestBatchSize: ps.NoteDigestBatchSize,
					NoteDigestMaxChars: ps.NoteDigestMaxChars,
				}
				if opts.IncludeCredentials {
					p.NoteUnlockPassword = ps.NoteUnlockPassword
					p.HasSecrets = true
				}
				return p, nil
			},
			func(raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p plannerSettingsPrefPayload
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.ScheduleStore().SyncSavePlannerSettings(modschedule.PlannerSettings{
					AutoDailyEnabled: p.AutoDailyEnabled, AutoDailyHour: p.AutoDailyHour, AutoDailyMinute: p.AutoDailyMinute,
					MaxDailyFocus: p.MaxDailyFocus, WorkdayHours: p.WorkdayHours, WeekendHours: p.WeekendHours,
					Sources: p.Sources, NoteDigestRecentDays: p.NoteDigestRecentDays, NoteDigestBatchSize: p.NoteDigestBatchSize,
					NoteDigestMaxChars: p.NoteDigestMaxChars, NoteUnlockPassword: p.NoteUnlockPassword,
				}, opts.IncludeCredentials && p.HasSecrets)
			}),
		singleton(st, "ai_user_profile", "AI 个人日常画像", "ai_user_profile", prefOrderAIProfile,
			func(syncer.ExportOpts) (any, error) {
				prof, err := st.ScheduleStore().GetAIUserProfile()
				if err != nil {
					return nil, err
				}
				return aiUserProfilePrefPayload{
					Content: prof.Content, NeedsRebuild: prof.NeedsRebuild, DigestedCount: prof.DigestedCount,
					UpdatedAt: prof.UpdatedAt.UTC().Truncate(time.Second),
				}, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var p aiUserProfilePrefPayload
				if err := unmarshalInto(raw, &p); err != nil {
					return err
				}
				return st.ScheduleStore().SyncSaveAIUserProfile(modschedule.AIUserProfile{
					Content: p.Content, NeedsRebuild: p.NeedsRebuild, DigestedCount: p.DigestedCount, UpdatedAt: p.UpdatedAt,
				})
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

type plannerSettingsPrefPayload struct {
	AutoDailyEnabled     bool                       `json:"auto_daily_enabled"`
	AutoDailyHour        int                        `json:"auto_daily_hour"`
	AutoDailyMinute      int                        `json:"auto_daily_minute"`
	MaxDailyFocus        int                        `json:"max_daily_focus"`
	WorkdayHours         float64                    `json:"workday_hours"`
	WeekendHours         float64                    `json:"weekend_hours"`
	Sources              modschedule.PlannerSources `json:"sources"`
	NoteDigestRecentDays int                        `json:"note_digest_recent_days"`
	NoteDigestBatchSize  int                        `json:"note_digest_batch_size"`
	NoteDigestMaxChars   int                        `json:"note_digest_max_chars"`
	NoteUnlockPassword   string                     `json:"note_unlock_password,omitempty"`
	HasSecrets           bool                       `json:"has_secrets,omitempty"`
}

type aiUserProfilePrefPayload struct {
	Content       string    `json:"content"`
	NeedsRebuild  bool      `json:"needs_rebuild,omitempty"`
	DigestedCount int       `json:"digested_count,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type imageStorePrefPayload struct {
	Type          string `json:"type"`
	AssetSourceID string `json:"asset_source_id,omitempty"`
	Provider      string `json:"provider"`
	Endpoint      string `json:"endpoint"`
	Region        string `json:"region"`
	Bucket        string `json:"bucket"`
	AccessKey     string `json:"access_key"`
	Prefix        string `json:"prefix"`
	PublicBase    string `json:"public_base"`
	PathStyle     bool   `json:"path_style"`
	PublicACL     bool   `json:"public_acl"`
	SecretKey     string `json:"secret_key,omitempty"`
	HasSecrets    bool   `json:"has_secrets,omitempty"`
}

func isCustomImageStore(img modnotes.ImageStore) bool {
	if img.Type != "" && img.Type != modnotes.ImageStoreLocal {
		return true
	}
	if img.AssetSourceID != "" || img.Provider != "" || img.Endpoint != "" || img.Region != "" || img.Bucket != "" ||
		img.AccessKey != "" || img.SecretKey != "" || img.PublicBase != "" || img.PathStyle || img.PublicACL {
		return true
	}
	return img.Prefix != "" && img.Prefix != "notes/{yyyy}/{mm}/"
}
