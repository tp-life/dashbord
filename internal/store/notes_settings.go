package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Image storage backends for note images.
const (
	ImageStoreLocal       = "local"        // files under the data dir, served by the panel
	ImageStoreS3          = "s3"           // any S3-compatible object storage (COS, OSS, R2, Kodo, AWS, MinIO)
	ImageStoreAssetSource = "asset_source" // reuse a configured OSS source from the Assets module (weak ref)
)

// ImageStore is where uploaded note images go. SecretKey is never sent to the browser.
type ImageStore struct {
	Type string `json:"type"`
	// AssetSourceID references asset_sources.id (weak cross-module reference) when Type == "asset_source".
	AssetSourceID string `json:"asset_source_id,omitempty"`
	// Provider is a UI preset (aws | r2 | cos | oss | kodo | minio | custom); the fields below are
	// what is actually used.
	Provider  string `json:"provider"`
	Endpoint  string `json:"endpoint"` // https://cos.ap-shanghai.myqcloud.com
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key,omitempty"`
	// Prefix is the key prefix; {yyyy} {mm} {dd} are replaced (e.g. "notes/{yyyy}/{mm}/").
	Prefix string `json:"prefix"`
	// PublicBase is the URL images are read from (CDN / custom domain / r2.dev); empty = the
	// bucket's own endpoint URL.
	PublicBase string `json:"public_base"`
	PathStyle  bool   `json:"path_style"`
	// PublicACL sends x-amz-acl: public-read with each upload.
	PublicACL bool `json:"public_acl"`
}

// NotesSettings is the notebook configuration (one encrypted app_settings row).
type NotesSettings struct {
	Theme     string `json:"theme"`      // typography theme of editor, preview and published pages
	CodeTheme string `json:"code_theme"` // syntax highlighting style
	Width     string `json:"width"`      // normal | wide
	// DailyFolderTitle names the parent page of daily notes ("" = 每日笔记).
	DailyFolderTitle string `json:"daily_folder_title"`
	// ClipTemplate renders one flash note appended to the daily note ("" = DefaultClipTemplate).
	ClipTemplate string     `json:"clip_template"`
	ImageStore   ImageStore `json:"image_store"`
}

// NotesTypography is the portable part of NotesSettings synced as notes/settings/typography
// (everything but the machine's image store).
type NotesTypography struct {
	Theme, CodeTheme, Width        string
	DailyFolderTitle, ClipTemplate string
}

// Typography returns the synced part of the settings.
func (ns NotesSettings) Typography() NotesTypography {
	return NotesTypography{Theme: ns.Theme, CodeTheme: ns.CodeTheme, Width: ns.Width, DailyFolderTitle: ns.DailyFolderTitle, ClipTemplate: ns.ClipTemplate}
}

const notesSettingsKey = "notes"

// DefaultNotesSettings is used until the user saves settings.
func DefaultNotesSettings() NotesSettings {
	return NotesSettings{Theme: "default", CodeTheme: "github", Width: "normal", ImageStore: ImageStore{Type: ImageStoreLocal, Prefix: "notes/{yyyy}/{mm}/"}}
}

// GetNotesSettings returns the saved settings merged over the defaults.
func (s *Store) GetNotesSettings() (NotesSettings, error) {
	out := DefaultNotesSettings()
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, notesSettingsKey).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return DefaultNotesSettings(), fmt.Errorf("解析笔记设置失败: %w", err)
	}
	if out.ImageStore.Type == "" {
		out.ImageStore.Type = ImageStoreLocal
	}
	return out, nil
}

// SaveNotesSettings stores the settings encrypted (they include the object storage secret).
func (s *Store) SaveNotesSettings(ns NotesSettings) error {
	prev, _ := s.GetNotesSettings()
	raw, err := json.Marshal(ns)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, notesSettingsKey, enc, time.Now().UTC())
	if err == nil {
		if prev.Typography() != ns.Typography() {
			s.RecordSyncChange(SyncModNotes, "settings", "typography", false)
		}
		if prev.ImageStore != ns.ImageStore {
			s.RecordSyncChange(SyncModPreferences, "pref", "notes_image_store", false)
		}
	}
	return err
}

// SyncSaveNotesTypography updates only the portable fields (theme/code_theme/width, daily note
// folder and flash-note template) from sync, strictly preserving the local machine's ImageStore
// configuration and never emitting to outbox. Empty daily fields mean "use the default".
func (s *Store) SyncSaveNotesTypography(tp NotesTypography) error {
	cur, err := s.GetNotesSettings()
	if err != nil {
		cur = DefaultNotesSettings()
	}
	if tp.Theme != "" {
		cur.Theme = tp.Theme
	}
	if tp.CodeTheme != "" {
		cur.CodeTheme = tp.CodeTheme
	}
	if tp.Width != "" {
		cur.Width = tp.Width
	}
	cur.DailyFolderTitle, cur.ClipTemplate = tp.DailyFolderTitle, tp.ClipTemplate
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, notesSettingsKey, enc, time.Now().UTC())
	return err
}

// SyncSaveNotesImageStore updates ONLY the notes ImageStore fields from sync/restore, strictly preserving
// local typography settings and (when includeSecrets is false) any existing local SecretKey, without emitting to outbox.
func (s *Store) SyncSaveNotesImageStore(img ImageStore, includeSecrets bool) error {
	cur, err := s.GetNotesSettings()
	if err != nil {
		cur = DefaultNotesSettings()
	}
	if img.Type == "" {
		img.Type = ImageStoreLocal
	}
	if !includeSecrets {
		img.SecretKey = cur.ImageStore.SecretKey
	}
	cur.ImageStore = img
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, notesSettingsKey, enc, time.Now().UTC())
	return err
}
