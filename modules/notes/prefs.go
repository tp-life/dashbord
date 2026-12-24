package notes

import (
	"encoding/json"

	"github.com/tp-life/workbench/syncer"
)

// PrefOrderImageStore places notes_image_store among the "preferences" items: its position in the
// former host-written adapter, so exported records keep their order and bytes.
const PrefOrderImageStore = 60

// PrefSpecs implements syncer.PrefProvider: the custom image store syncs inside the shared
// "preferences" module (typography and the other notes settings sync with the notes module).
func (m *Module) PrefSpecs() []syncer.PrefEntitySpec { return m.st.PrefSpecs() }

// PrefSpecs returns the notes items of the "preferences" module: notes_image_store, exported only
// once notes settings were saved and the store was customised (or synced before), with SecretKey
// guarded by sync_credentials.
func (s *Store) PrefSpecs() []syncer.PrefEntitySpec {
	return []syncer.PrefEntitySpec{{
		ID: "notes_image_store", Label: "笔记图床配置", Order: PrefOrderImageStore,
		Export: func(opts syncer.ExportOpts) (any, bool, error) {
			if ok, _ := s.wb.HasSetting("notes"); !ok {
				return nil, false, nil
			}
			ns, err := s.GetNotesSettings()
			if err != nil {
				return nil, false, err
			}
			prev, _ := s.wb.GetSyncState(syncer.PreferencesModule, "pref", "notes_image_store")
			if !isCustomImageStore(ns.ImageStore) && (prev == nil || prev.BaseHash == "") {
				return nil, false, nil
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
			return p, true, nil
		},
		Apply: func(raw json.RawMessage, opts syncer.ApplyOpts) (bool, error) {
			var p imageStorePrefPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, err
			}
			err := s.SyncSaveNotesImageStore(ImageStore{
				Type: p.Type, AssetSourceID: p.AssetSourceID, Provider: p.Provider, Endpoint: p.Endpoint,
				Region: p.Region, Bucket: p.Bucket, AccessKey: p.AccessKey, SecretKey: p.SecretKey,
				Prefix: p.Prefix, PublicBase: p.PublicBase, PathStyle: p.PathStyle, PublicACL: p.PublicACL,
			}, opts.IncludeCredentials && p.HasSecrets)
			return err == nil, err
		},
	}}
}

// imageStorePrefPayload is the notes_image_store wire payload (field order is part of its bytes).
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

func isCustomImageStore(img ImageStore) bool {
	if img.Type != "" && img.Type != ImageStoreLocal {
		return true
	}
	if img.AssetSourceID != "" || img.Provider != "" || img.Endpoint != "" || img.Region != "" || img.Bucket != "" ||
		img.AccessKey != "" || img.SecretKey != "" || img.PublicBase != "" || img.PathStyle || img.PublicACL {
		return true
	}
	return img.Prefix != "" && img.Prefix != "notes/{yyyy}/{mm}/"
}
