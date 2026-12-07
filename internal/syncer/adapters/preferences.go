package adapters

import (
	"context"
	"encoding/json"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// PreferencesAdapter syncs global portable preferences and third-party integration settings:
// - cloudflare (DefaultZoneID/Name/Proxied; APIToken guarded by sync_credentials)
// - ai (Provider/BaseURL/Model/Effort; APIKey guarded by sync_credentials)
// - github (PreferToken; Token guarded by sync_credentials)
// - notes_image_store (notes.image_store only; SecretKey guarded by sync_credentials; never touches typography)
// - workbench_layout (home widget order, visibility, spans, sidebar placement)
// - sidebar_order (left rail module order)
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
	APIKey     string `json:"api_key,omitempty"`
	HasSecrets bool   `json:"has_secrets,omitempty"`
}

type githubPrefPayload struct {
	PreferToken bool   `json:"prefer_token"`
	Token       string `json:"token,omitempty"`
	HasSecrets  bool   `json:"has_secrets,omitempty"`
}

type imageStorePrefPayload struct {
	Type       string `json:"type"`
	Provider   string `json:"provider"`
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	AccessKey  string `json:"access_key"`
	Prefix     string `json:"prefix"`
	PublicBase string `json:"public_base"`
	PathStyle  bool   `json:"path_style"`
	PublicACL  bool   `json:"public_acl"`
	SecretKey  string `json:"secret_key,omitempty"`
	HasSecrets bool   `json:"has_secrets,omitempty"`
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

func isCustomImageStore(img store.ImageStore) bool {
	if img.Type != "" && img.Type != store.ImageStoreLocal {
		return true
	}
	if img.Provider != "" || img.Endpoint != "" || img.Region != "" || img.Bucket != "" ||
		img.AccessKey != "" || img.SecretKey != "" || img.PublicBase != "" || img.PathStyle || img.PublicACL {
		return true
	}
	return img.Prefix != "" && img.Prefix != "notes/{yyyy}/{mm}/"
}

func (a *PreferencesAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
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
				Provider: aiCfg.Provider,
				BaseURL:  aiCfg.BaseURL,
				Model:    aiCfg.Model,
				Effort:   aiCfg.Effort,
			}
			if opts.IncludeCredentials {
				p.APIKey = aiCfg.APIKey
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
		if ns, err := a.st.GetNotesSettings(); err == nil {
			prev, _ := a.st.GetSyncState(store.SyncModPreferences, "pref", "notes_image_store")
			if isCustomImageStore(ns.ImageStore) || (prev != nil && prev.BaseHash != "") {
				p := imageStorePrefPayload{
					Type:       ns.ImageStore.Type,
					Provider:   ns.ImageStore.Provider,
					Endpoint:   ns.ImageStore.Endpoint,
					Region:     ns.ImageStore.Region,
					Bucket:     ns.ImageStore.Bucket,
					AccessKey:  ns.ImageStore.AccessKey,
					Prefix:     ns.ImageStore.Prefix,
					PublicBase: ns.ImageStore.PublicBase,
					PathStyle:  ns.ImageStore.PathStyle,
					PublicACL:  ns.ImageStore.PublicACL,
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
		err := a.st.SyncSaveCloudflareConfig(store.CloudflareConfig{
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
			Provider: p.Provider,
			BaseURL:  p.BaseURL,
			Model:    p.Model,
			Effort:   p.Effort,
			APIKey:   p.APIKey,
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
		err := a.st.SyncSaveNotesImageStore(store.ImageStore{
			Type:       p.Type,
			Provider:   p.Provider,
			Endpoint:   p.Endpoint,
			Region:     p.Region,
			Bucket:     p.Bucket,
			AccessKey:  p.AccessKey,
			SecretKey:  p.SecretKey,
			Prefix:     p.Prefix,
			PublicBase: p.PublicBase,
			PathStyle:  p.PathStyle,
			PublicACL:  p.PublicACL,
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
	}
	return false, nil
}

var prefLabels = map[string]string{
	"cloudflare":        "Cloudflare DNS 配置",
	"ai":                "AI 模型配置",
	"github":            "GitHub 访问配置",
	"notes_image_store": "笔记图床配置",
	"workbench_layout":  "首页工作台布局",
	"sidebar_order":     "侧栏顺序",
	"weekly_review":     "每周回顾设置",
}

func (a *PreferencesAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.Deleted || rec.EntityType != "pref" {
		return syncer.ApplyResult{Applied: false}, nil
	}
	lbl := prefLabels[rec.EntityID]
	if lbl == "" {
		lbl = rec.EntityID
	}
	return applyStandardLWW(lwwEntitySpec{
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

func (a *PreferencesAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if deleted || entityType != "pref" {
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

func (a *PreferencesAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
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
