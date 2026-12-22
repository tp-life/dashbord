package adapters

import (
	"context"
	"encoding/json"
	"time"

	"dashbord/internal/store"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/workbench/syncer"
)

// PreferencesAdapter syncs global portable preferences, cross-module credentials, and third-party integration settings:
// - ssh_key (managed SSH private keys; private_key/passphrase guarded by sync_credentials)
// - git_account (remote Git hosting accounts; token guarded by sync_credentials)
// - cloudflare (DefaultZoneID/Name/Proxied; APIToken guarded by sync_credentials)
// - ai (Provider/BaseURL/Model/Effort/ViaProxy; APIKey guarded by sync_credentials)
// - github (PreferToken; Token guarded by sync_credentials)
// - notes_image_store (notes.image_store only; SecretKey guarded by sync_credentials; never touches typography)
// - workbench_layout (home widget order, visibility, spans, sidebar placement)
// - sidebar_order (left rail module order & overflow hidden set)
// - weekly_review (auto-gen toggle, schedule time, included modules, parent note ID; excludes weekly_review_local)
//
// Machine-local settings (panel password/session secret, local sudo password, sync config/device_id,
// and per-device feature module switches in features_local) are strictly excluded.
type PreferencesAdapter struct {
	st *store.Store
}

func NewPreferencesAdapter(st *store.Store) *PreferencesAdapter {
	return &PreferencesAdapter{st: st}
}

func (a *PreferencesAdapter) Module() string { return store.SyncModPreferences }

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

type aiPrefPayload struct {
	Provider   string `json:"provider"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	ViaProxy   bool   `json:"via_proxy,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
	HasSecrets bool   `json:"has_secrets,omitempty"`
	// Speech-to-text endpoint (the key only with sync_credentials, like APIKey).
	ASRBaseURL string `json:"asr_base_url,omitempty"`
	ASRModel   string `json:"asr_model,omitempty"`
	ASRAPIKey  string `json:"asr_api_key,omitempty"`
	// Text-to-speech endpoint for 听书 (the key only with sync_credentials, like APIKey).
	TTSBaseURL      string `json:"tts_base_url,omitempty"`
	TTSModel        string `json:"tts_model,omitempty"`
	TTSVoice        string `json:"tts_voice,omitempty"`
	TTSInstructions string `json:"tts_instructions,omitempty"`
	TTSAPIKey       string `json:"tts_api_key,omitempty"`
}

type githubPrefPayload struct {
	PreferToken bool   `json:"prefer_token"`
	Token       string `json:"token,omitempty"`
	HasSecrets  bool   `json:"has_secrets,omitempty"`
}

type plannerSettingsPrefPayload struct {
	AutoDailyEnabled     bool                 `json:"auto_daily_enabled"`
	AutoDailyHour        int                  `json:"auto_daily_hour"`
	AutoDailyMinute      int                  `json:"auto_daily_minute"`
	MaxDailyFocus        int                  `json:"max_daily_focus"`
	WorkdayHours         float64              `json:"workday_hours"`
	WeekendHours         float64              `json:"weekend_hours"`
	Sources              modschedule.PlannerSources `json:"sources"`
	NoteDigestRecentDays int                  `json:"note_digest_recent_days"`
	NoteDigestBatchSize  int                  `json:"note_digest_batch_size"`
	NoteDigestMaxChars   int                  `json:"note_digest_max_chars"`
	NoteUnlockPassword   string               `json:"note_unlock_password,omitempty"`
	HasSecrets           bool                 `json:"has_secrets,omitempty"`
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

type layoutPrefPayload struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Spans  map[string]int `json:"spans,omitempty"`
	Side   []string       `json:"side,omitempty"`
}

func normalizeLayoutPayload(l store.WorkbenchLayout) layoutPrefPayload {
	order := l.Order
	if order == nil {
		order = []string{}
	}
	hidden := l.Hidden
	if hidden == nil {
		hidden = []string{}
	}
	var spans map[string]int
	if len(l.Spans) > 0 {
		spans = l.Spans
	}
	var side []string
	if len(l.Side) > 0 {
		side = l.Side
	}
	return layoutPrefPayload{
		Order:  order,
		Hidden: hidden,
		Spans:  spans,
		Side:   side,
	}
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

func (a *PreferencesAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	// 1. Managed SSH keys first (referenced by git_accounts.ssh_key_id and hosts.ssh_key_id).
	keys, err := a.st.ListSSHKeys()
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		p := sshKeyPayload{
			Name:        k.Name,
			Fingerprint: k.Fingerprint,
			CreatedAt:   k.CreatedAt.UTC().Truncate(time.Second),
		}
		if opts.IncludeCredentials {
			p.PrivateKey = k.PrivateKey
			p.Passphrase = k.Passphrase
			p.HasSecrets = true
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "ssh_key",
			EntityID:   k.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 2. Git platform accounts (referenced by projects.git_account_id).
	accounts, err := a.st.ListGitAccounts()
	if err != nil {
		return nil, err
	}
	for _, acc := range accounts {
		p := toGitAccountPayload(acc, opts.IncludeCredentials)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "git_account",
			EntityID:   acc.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	add := func(id string, payload any) {
		raw, _ := json.Marshal(payload)
		h, _ := syncer.CanonicalHash(payload)
		out = append(out, syncer.ChangeRecord{
			EntityType: "pref",
			EntityID:   id,
			Hash:       h,
			Payload:    raw,
		})
	}

	if a.st.HasAppSetting("cloudflare") {
		if cf, err := a.st.GetCloudflareConfig(); err == nil && cf != nil {
			p := cloudflarePrefPayload{
				DefaultZoneID:   cf.DefaultZoneID,
				DefaultZoneName: cf.DefaultZoneName,
				DefaultProxied:  cf.DefaultProxied,
			}
			if opts.IncludeCredentials {
				p.APIToken = cf.APIToken
				p.HasSecrets = true
			}
			add("cloudflare", p)
		}
	}

	if a.st.HasAppSetting("ai") {
		if aiCfg, err := a.st.GetAISettings(); err == nil {
			p := aiPrefPayload{
				Provider:   aiCfg.Provider,
				BaseURL:    aiCfg.BaseURL,
				Model:      aiCfg.Model,
				Effort:     aiCfg.Effort,
				ViaProxy:   aiCfg.ViaProxy,
				ASRBaseURL: aiCfg.ASRBaseURL,
				ASRModel:   aiCfg.ASRModel,

				TTSBaseURL:      aiCfg.TTSBaseURL,
				TTSModel:        aiCfg.TTSModel,
				TTSVoice:        aiCfg.TTSVoice,
				TTSInstructions: aiCfg.TTSInstructions,
			}
			if opts.IncludeCredentials {
				p.APIKey = aiCfg.APIKey
				p.ASRAPIKey = aiCfg.ASRAPIKey
				p.TTSAPIKey = aiCfg.TTSAPIKey
				p.HasSecrets = true
			}
			add("ai", p)
		}
	}

	if a.st.HasAppSetting("github") {
		if gh, err := a.st.GetGitHubSettings(); err == nil {
			p := githubPrefPayload{
				PreferToken: gh.PreferToken,
			}
			if opts.IncludeCredentials {
				p.Token = gh.Token
				p.HasSecrets = true
			}
			add("github", p)
		}
	}

	if a.st.HasAppSetting("notes") {
		if ns, err := a.st.NotesStore().GetNotesSettings(); err == nil {
			prev, _ := a.st.GetSyncState(store.SyncModPreferences, "pref", "notes_image_store")
			if isCustomImageStore(ns.ImageStore) || (prev != nil && prev.BaseHash != "") {
				p := imageStorePrefPayload{
					Type:          ns.ImageStore.Type,
					AssetSourceID: ns.ImageStore.AssetSourceID,
					Provider:      ns.ImageStore.Provider,
					Endpoint:      ns.ImageStore.Endpoint,
					Region:        ns.ImageStore.Region,
					Bucket:        ns.ImageStore.Bucket,
					AccessKey:     ns.ImageStore.AccessKey,
					Prefix:        ns.ImageStore.Prefix,
					PublicBase:    ns.ImageStore.PublicBase,
					PathStyle:     ns.ImageStore.PathStyle,
					PublicACL:     ns.ImageStore.PublicACL,
				}
				if opts.IncludeCredentials {
					p.SecretKey = ns.ImageStore.SecretKey
					p.HasSecrets = true
				}
				add("notes_image_store", p)
			}
		}
	}

	if a.st.HasAppSetting("workbench_layout") {
		if l, err := a.st.GetWorkbenchLayout(); err == nil {
			add("workbench_layout", normalizeLayoutPayload(l))
		}
	}

	if a.st.HasAppSetting("sidebar_order") {
		if l, err := a.st.GetSidebarOrder(); err == nil {
			add("sidebar_order", normalizeLayoutPayload(l))
		}
	}

	if a.st.HasAppSetting("weekly_review") {
		if wr, err := a.st.GetWeeklyReviewSettings(); err == nil {
			add("weekly_review", wr)
		}
	}

	if a.st.HasAppSetting("schedule_settings") {
		if cfg, err := a.st.ScheduleStore().GetScheduleSettings(); err == nil {
			add("schedule_settings", cfg)
		}
	}

	if a.st.HasAppSetting("planner_settings") {
		if ps, err := a.st.ScheduleStore().GetPlannerSettings(); err == nil {
			p := plannerSettingsPrefPayload{
				AutoDailyEnabled:     ps.AutoDailyEnabled,
				AutoDailyHour:        ps.AutoDailyHour,
				AutoDailyMinute:      ps.AutoDailyMinute,
				MaxDailyFocus:        ps.MaxDailyFocus,
				WorkdayHours:         ps.WorkdayHours,
				WeekendHours:         ps.WeekendHours,
				Sources:              ps.Sources,
				NoteDigestRecentDays: ps.NoteDigestRecentDays,
				NoteDigestBatchSize:  ps.NoteDigestBatchSize,
				NoteDigestMaxChars:   ps.NoteDigestMaxChars,
			}
			if opts.IncludeCredentials {
				p.NoteUnlockPassword = ps.NoteUnlockPassword
				p.HasSecrets = true
			}
			add("planner_settings", p)
		}
	}

	if a.st.HasAppSetting("ai_user_profile") {
		if prof, err := a.st.ScheduleStore().GetAIUserProfile(); err == nil {
			add("ai_user_profile", aiUserProfilePrefPayload{
				Content:       prof.Content,
				NeedsRebuild:  prof.NeedsRebuild,
				DigestedCount: prof.DigestedCount,
				UpdatedAt:     prof.UpdatedAt.UTC().Truncate(time.Second),
			})
		}
	}

	return out, nil
}

func (a *PreferencesAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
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

func (a *PreferencesAdapter) applyOne(rec syncer.ChangeRecord, opts syncer.ApplyOpts) (bool, error) {
	if rec.Deleted || rec.EntityType != "pref" {
		return false, nil
	}
	switch rec.EntityID {
	case "cloudflare":
		var p cloudflarePrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.SyncSaveCloudflareConfig(hostmodel.CloudflareConfig{
			APIToken:        p.APIToken,
			DefaultZoneID:   p.DefaultZoneID,
			DefaultZoneName: p.DefaultZoneName,
			DefaultProxied:  p.DefaultProxied,
		}, opts.IncludeCredentials && p.HasSecrets)
		return err == nil, err

	case "ai":
		var p aiPrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.SyncSaveAISettings(store.AISettings{
			Provider:   p.Provider,
			BaseURL:    p.BaseURL,
			Model:      p.Model,
			Effort:     p.Effort,
			ViaProxy:   p.ViaProxy,
			APIKey:     p.APIKey,
			ASRBaseURL: p.ASRBaseURL,
			ASRModel:   p.ASRModel,
			ASRAPIKey:  p.ASRAPIKey,

			TTSBaseURL:      p.TTSBaseURL,
			TTSModel:        p.TTSModel,
			TTSVoice:        p.TTSVoice,
			TTSInstructions: p.TTSInstructions,
			TTSAPIKey:       p.TTSAPIKey,
		}, opts.IncludeCredentials && p.HasSecrets)
		return err == nil, err

	case "github":
		var p githubPrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.SyncSaveGitHubSettings(store.GitHubSettings{
			Token:       p.Token,
			PreferToken: p.PreferToken,
		}, opts.IncludeCredentials && p.HasSecrets)
		return err == nil, err

	case "notes_image_store":
		var p imageStorePrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.NotesStore().SyncSaveNotesImageStore(modnotes.ImageStore{
			Type:          p.Type,
			AssetSourceID: p.AssetSourceID,
			Provider:      p.Provider,
			Endpoint:      p.Endpoint,
			Region:        p.Region,
			Bucket:        p.Bucket,
			AccessKey:     p.AccessKey,
			SecretKey:     p.SecretKey,
			Prefix:        p.Prefix,
			PublicBase:    p.PublicBase,
			PathStyle:     p.PathStyle,
			PublicACL:     p.PublicACL,
		}, opts.IncludeCredentials && p.HasSecrets)
		return err == nil, err

	case "workbench_layout":
		var p layoutPrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.SyncSaveWorkbenchLayout(store.WorkbenchLayout{
			Order:  p.Order,
			Hidden: p.Hidden,
			Spans:  p.Spans,
			Side:   p.Side,
		})
		return err == nil, err

	case "sidebar_order":
		var p layoutPrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.SyncSaveSidebarOrder(store.WorkbenchLayout{
			Order:  p.Order,
			Hidden: p.Hidden,
			Spans:  p.Spans,
			Side:   p.Side,
		})
		return err == nil, err

	case "weekly_review":
		var wr store.WeeklyReviewSettings
		if err := json.Unmarshal(rec.Payload, &wr); err != nil {
			return false, err
		}
		err := a.st.SyncSaveWeeklyReviewSettings(wr)
		return err == nil, err

	case "schedule_settings":
		cfg := modschedule.DefaultScheduleSettings()
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return false, err
		}
		err := a.st.ScheduleStore().SyncSaveScheduleSettings(cfg)
		return err == nil, err

	case "planner_settings":
		var p plannerSettingsPrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.ScheduleStore().SyncSavePlannerSettings(modschedule.PlannerSettings{
			AutoDailyEnabled:     p.AutoDailyEnabled,
			AutoDailyHour:        p.AutoDailyHour,
			AutoDailyMinute:      p.AutoDailyMinute,
			MaxDailyFocus:        p.MaxDailyFocus,
			WorkdayHours:         p.WorkdayHours,
			WeekendHours:         p.WeekendHours,
			Sources:              p.Sources,
			NoteDigestRecentDays: p.NoteDigestRecentDays,
			NoteDigestBatchSize:  p.NoteDigestBatchSize,
			NoteDigestMaxChars:   p.NoteDigestMaxChars,
			NoteUnlockPassword:   p.NoteUnlockPassword,
		}, opts.IncludeCredentials && p.HasSecrets)
		return err == nil, err

	case "ai_user_profile":
		var p aiUserProfilePrefPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return false, err
		}
		err := a.st.ScheduleStore().SyncSaveAIUserProfile(modschedule.AIUserProfile{
			Content:       p.Content,
			NeedsRebuild:  p.NeedsRebuild,
			DigestedCount: p.DigestedCount,
			UpdatedAt:     p.UpdatedAt,
		})
		return err == nil, err
	}
	return false, nil
}

var prefLabels = map[string]string{
	"cloudflare":        "Cloudflare DNS 配置",
	"ai":                "AI 模型配置",
	"github":            "GitHub 访问配置",
	"notes_image_store": "笔记图床配置",
	"workbench_layout":  "首页工作台布局",
	"sidebar_order":     "侧栏固定与排序",
	"weekly_review":     "每周回顾设置",
	"planner_settings":  "每日规划设置",
	"schedule_settings": "日程设置",
	"ai_user_profile":   "AI 个人日常画像",
}

func (a *PreferencesAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "ssh_key":
		var p sshKeyPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModPreferences, EntityType: "ssh_key", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				keys, err := a.st.ListSSHKeys()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, k := range keys {
					if k.ID == rec.EntityID {
						lp := sshKeyPayload{Name: k.Name, Fingerprint: k.Fingerprint, CreatedAt: k.CreatedAt.UTC().Truncate(time.Second)}
						if opts.IncludeCredentials {
							lp.PrivateKey, lp.Passphrase, lp.HasSecrets = k.PrivateKey, k.Passphrase, true
						}
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, k.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				k := store.SSHKey{ID: rec.EntityID, Name: p.Name, Fingerprint: p.Fingerprint, CreatedAt: p.CreatedAt}
				if opts.IncludeCredentials && p.HasSecrets {
					k.PrivateKey, k.Passphrase = p.PrivateKey, p.Passphrase
				}
				err := a.st.SyncUpsertSSHKey(k)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteSSHKey(rec.EntityID) },
		})

	case "git_account":
		var p gitAccountPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModPreferences, EntityType: "git_account", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				accs, err := a.st.ListGitAccounts()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, acc := range accs {
					if acc.ID == rec.EntityID {
						lp := toGitAccountPayload(acc, opts.IncludeCredentials)
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, lp.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertGitAccount(store.GitAccount{
					ID: rec.EntityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
					Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
					SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
				}, opts.IncludeCredentials && p.HasSecrets)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteGitAccount(rec.EntityID) },
		})

	case "pref":
		if rec.Deleted {
			return syncer.ApplyResult{Applied: false}, nil
		}
		lbl := prefLabels[rec.EntityID]
		if lbl == "" {
			lbl = rec.EntityID
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: store.SyncModPreferences, EntityType: "pref", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.ExportEntity(ctx, "pref", rec.EntityID, syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials})
				if err != nil {
					return false, "", nil, lbl, err
				}
				if cur == nil {
					return false, "", nil, lbl, nil
				}
				return true, cur.Hash, cur.Payload, lbl, nil
			},
			RemoteLabel: func() string { return lbl },
			ApplyRemote: func() (bool, error) {
				return a.applyOne(rec, opts)
			},
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *PreferencesAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "ssh_key":
		if deleted {
			_ = a.st.SyncDeleteSSHKey(entityID)
			a.st.RecordSyncChange(store.SyncModPreferences, "ssh_key", entityID, true)
			return nil
		}
		var p sshKeyPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		k := store.SSHKey{ID: entityID, Name: p.Name, Fingerprint: p.Fingerprint, CreatedAt: p.CreatedAt}
		if opts.IncludeCredentials && p.HasSecrets {
			k.PrivateKey, k.Passphrase = p.PrivateKey, p.Passphrase
		}
		if err := a.st.SyncUpsertSSHKey(k); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModPreferences, "ssh_key", entityID, false)
		return nil

	case "git_account":
		if deleted {
			if err := a.st.SyncDeleteGitAccount(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(store.SyncModPreferences, "git_account", entityID, true)
			return nil
		}
		var p gitAccountPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertGitAccount(store.GitAccount{
			ID: entityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
			Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
			SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModPreferences, "git_account", entityID, false)
		return nil

	case "pref":
		if deleted {
			return nil
		}
		ok, err := a.applyOne(syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Payload: payload}, opts)
		if err != nil {
			return err
		}
		if ok {
			a.st.RecordSyncChange(store.SyncModPreferences, "pref", entityID, false)
		}
		return nil
	}
	return nil
}

func (a *PreferencesAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	// Pass 1: ssh_keys (referenced by git_accounts & hosts)
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "ssh_key" {
			continue
		}
		var p sshKeyPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		k := store.SSHKey{ID: rec.EntityID, Name: p.Name, Fingerprint: p.Fingerprint, CreatedAt: p.CreatedAt}
		if opts.IncludeCredentials && p.HasSecrets {
			k.PrivateKey, k.Passphrase = p.PrivateKey, p.Passphrase
		}
		if err := a.st.SyncUpsertSSHKey(k); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	// Pass 2: git_accounts (referenced by projects)
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "git_account" {
			continue
		}
		var p gitAccountPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertGitAccount(store.GitAccount{
			ID: rec.EntityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
			Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
			SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	// Pass 3: preferences
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "pref" {
			continue
		}
		ok, err := a.applyOne(rec, opts)
		if err == nil && ok {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	return res, nil
}
