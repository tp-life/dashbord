package store

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

const syncSettingsKey = "sync"

// SyncNamespaceUUID is the fixed UUIDv5 namespace shared by store and syncer for deterministic sync IDs.
var SyncNamespaceUUID = wbstore.SyncNamespaceUUID

// SyncDeterministicUUID5 returns a stable UUIDv5 derived from parts.
func SyncDeterministicUUID5(parts ...string) string {
	return wbstore.SyncDeterministicUUID5(parts...)
}

// RSSFeedSyncID returns the canonical sync entity ID for an RSS feed.
func RSSFeedSyncID(kind, url string) string {
	return SyncDeterministicUUID5("rss-feed", kind, url)
}

// RSSArticleSyncID returns the canonical sync entity ID for an RSS article state.
func RSSArticleSyncID(kind, url, guid string) string {
	return SyncDeterministicUUID5("rss-article", kind, url, guid)
}

// TodoRepeatNextID returns a deterministic UUIDv5 for the next occurrence of a repeating todo,
// preventing duplicate spawns when two offline devices complete the same cycle independently.
func TodoRepeatNextID(origTodoID string, nextDueUnix int64) string {
	return SyncDeterministicUUID5("todo-repeat", origTodoID, strconv.FormatInt(nextDueUnix, 10))
}

// TodoRepeatSubtaskID returns a deterministic UUIDv5 for a cloned subtask of a repeating todo.
func TodoRepeatSubtaskID(nextTodoID, origSubtaskID string, idx int) string {
	return SyncDeterministicUUID5("todo-repeat-sub", nextTodoID, origSubtaskID, strconv.Itoa(idx))
}

// Sync module IDs.
const (
	SyncModNotes       = "notes"
	SyncModSchedule    = "schedule"
	SyncModProjects    = "projects"
	SyncModRSS         = "rss"
	SyncModMarket      = "market"
	SyncModHosts       = "hosts"
	SyncModProxyd      = "proxyd"
	SyncModTailscale   = "tailscale"
	SyncModFrp         = "frp"
	SyncModPreferences = "preferences"
	SyncModPlugins     = "plugins"
	SyncModWarnings    = "warnings"
	SyncModHot         = "hot"
	SyncModPractice    = "practice"
	SyncModCodelab     = "codelab"
	SyncModDevtools    = "devtools"
	SyncModConnectors  = "connectors"
	SyncModCollect     = "collect"
	SyncModAssets      = "assets"
	SyncModBooks       = "books"
	SyncModGitHub      = "github"
	SyncModModuleData  = "module_data"
)

// AllSyncModules lists the selectable sync modules in UI display order.
var AllSyncModules = []string{
	SyncModNotes,
	SyncModSchedule,
	SyncModProjects,
	SyncModRSS,
	SyncModMarket,
	SyncModHosts,
	SyncModProxyd,
	SyncModTailscale,
	SyncModFrp,
	SyncModPreferences,
	SyncModPlugins,
	SyncModModuleData,
	SyncModWarnings,
	SyncModHot,
	SyncModPractice,
	SyncModCodelab,
	SyncModDevtools,
	SyncModConnectors,
	SyncModCollect,
	SyncModAssets,
	SyncModBooks,
	SyncModGitHub,
}

// SyncModules stores per-module manual enable switches.
type SyncModules struct {
	Notes       bool `json:"notes"`
	Schedule    bool `json:"schedule"`
	Projects    bool `json:"projects"`
	RSS         bool `json:"rss"`
	Market      bool `json:"market"`
	Hosts       bool `json:"hosts"`
	Proxyd      bool `json:"proxyd"`
	Tailscale   bool `json:"tailscale"`
	Frp         bool `json:"frp"`
	Preferences bool `json:"preferences"`
	Plugins     bool `json:"plugins"`
	ModuleData  bool `json:"module_data"`
	Warnings    bool `json:"warnings"`
	Hot         bool `json:"hot"`
	Practice    bool `json:"practice"`
	Codelab     bool `json:"codelab"`
	Devtools    bool `json:"devtools"`
	Connectors  bool `json:"connectors"`
	Collect     bool `json:"collect"`
	Assets      bool `json:"assets"`
	Books       bool `json:"books"`
	GitHub      bool `json:"github"`
}

// Enabled reports whether module id is selected by the user.
func (m SyncModules) Enabled(id string) bool {
	switch id {
	case SyncModNotes:
		return m.Notes
	case SyncModSchedule:
		return m.Schedule
	case SyncModProjects:
		return m.Projects
	case SyncModRSS:
		return m.RSS
	case SyncModMarket:
		return m.Market
	case SyncModHosts:
		return m.Hosts
	case SyncModProxyd:
		return m.Proxyd
	case SyncModTailscale:
		return m.Tailscale
	case SyncModFrp:
		return m.Frp
	case SyncModPreferences:
		return m.Preferences
	case SyncModPlugins:
		return m.Plugins
	case SyncModModuleData:
		return m.ModuleData
	case SyncModWarnings:
		return m.Warnings
	case SyncModHot:
		return m.Hot
	case SyncModPractice:
		return m.Practice
	case SyncModCodelab:
		return m.Codelab
	case SyncModDevtools:
		return m.Devtools
	case SyncModConnectors:
		return m.Connectors
	case SyncModCollect:
		return m.Collect
	case SyncModAssets:
		return m.Assets
	case SyncModBooks:
		return m.Books
	case SyncModGitHub:
		return m.GitHub
	default:
		return false
	}
}

// EnabledList returns the ordered list of enabled module IDs.
func (m SyncModules) EnabledList() []string {
	var out []string
	for _, id := range AllSyncModules {
		if m.Enabled(id) {
			out = append(out, id)
		}
	}
	return out
}

// SyncSettings holds independent R2/S3 sync & backup configuration (completely separate from notes.image_store).
type SyncSettings struct {
	Enabled         bool        `json:"enabled"`
	DeviceID        string      `json:"device_id"`
	DeviceName      string      `json:"device_name"`
	Provider        string      `json:"provider"` // r2 | s3 | cos | oss | minio | custom
	Endpoint        string      `json:"endpoint"`
	Region          string      `json:"region"`
	Bucket          string      `json:"bucket"`
	Prefix          string      `json:"prefix"`
	AccessKey       string      `json:"access_key"`
	SecretKey       string      `json:"secret_key,omitempty"`
	HasSecret       bool        `json:"has_secret"`
	PathStyle       bool        `json:"path_style"`
	Passphrase      string      `json:"passphrase,omitempty"`
	HasPassphrase   bool        `json:"has_passphrase"`
	KeyEpoch        int         `json:"key_epoch"`
	IntervalMinutes int         `json:"interval_minutes"`
	Modules         SyncModules `json:"modules"`
	SyncCredentials bool        `json:"sync_credentials"`
	ProxydApplyMode string      `json:"proxyd_apply_mode"` // preview | auto

	// R2 space control & GC limits (defaults stay well inside R2 10 GB free tier).
	QuotaMB            int  `json:"quota_mb"`
	LogRetentionDays   int  `json:"log_retention_days"`
	SnapshotDailyKeep  int  `json:"snapshot_daily_keep"`
	SnapshotWeeklyKeep int  `json:"snapshot_weekly_keep"`
	MaxDeviceBackups   int  `json:"max_device_backups"`
	AutoBackupEnabled  bool `json:"auto_backup_enabled"`
}

// DefaultSyncSettings returns safe defaults with Cloudflare R2 preset and 512 MB quota cap.
func DefaultSyncSettings() SyncSettings {
	host, _ := os.Hostname()
	if strings.TrimSpace(host) == "" {
		host = "Dashbord"
	}
	return SyncSettings{
		Enabled:            false,
		DeviceName:         host,
		Provider:           "r2",
		Region:             "auto",
		Prefix:             "dashbord-sync",
		PathStyle:          true,
		IntervalMinutes:    5,
		Modules:            SyncModules{Notes: true, Schedule: true, Projects: true, RSS: true, Market: true, Preferences: true, Plugins: true, ModuleData: true, Collect: true, Books: true},
		SyncCredentials:    false,
		ProxydApplyMode:    "preview",
		QuotaMB:            512,
		LogRetentionDays:   14,
		SnapshotDailyKeep:  7,
		SnapshotWeeklyKeep: 4,
		MaxDeviceBackups:   5,
		AutoBackupEnabled:  true,
	}
}

func (c SyncSettings) normalized() SyncSettings {
	d := DefaultSyncSettings()
	c.Provider = strings.TrimSpace(strings.ToLower(c.Provider))
	switch c.Provider {
	case "r2", "s3", "cos", "oss", "minio", "custom":
	default:
		c.Provider = d.Provider
	}
	c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	c.Region = strings.TrimSpace(c.Region)
	if c.Region == "" {
		if c.Provider == "r2" {
			c.Region = "auto"
		} else {
			c.Region = "us-east-1"
		}
	}
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.Prefix = strings.Trim(strings.TrimSpace(c.Prefix), "/")
	if c.Prefix == "" {
		c.Prefix = d.Prefix
	}
	c.AccessKey = strings.TrimSpace(c.AccessKey)
	c.DeviceName = strings.TrimSpace(c.DeviceName)
	if c.DeviceName == "" {
		c.DeviceName = d.DeviceName
	}
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 1440 {
		c.IntervalMinutes = d.IntervalMinutes
	}
	if c.ProxydApplyMode != "auto" {
		c.ProxydApplyMode = "preview"
	}
	if c.QuotaMB < 128 {
		c.QuotaMB = 128
	}
	if c.QuotaMB > 8192 {
		c.QuotaMB = 8192
	}
	if c.LogRetentionDays < 1 || c.LogRetentionDays > 365 {
		c.LogRetentionDays = d.LogRetentionDays
	}
	if c.SnapshotDailyKeep < 1 || c.SnapshotDailyKeep > 90 {
		c.SnapshotDailyKeep = d.SnapshotDailyKeep
	}
	if c.SnapshotWeeklyKeep < 0 || c.SnapshotWeeklyKeep > 52 {
		c.SnapshotWeeklyKeep = d.SnapshotWeeklyKeep
	}
	if c.MaxDeviceBackups < 1 || c.MaxDeviceBackups > 30 {
		c.MaxDeviceBackups = d.MaxDeviceBackups
	}
	c.HasSecret = c.SecretKey != ""
	c.HasPassphrase = c.Passphrase != ""
	return c
}

// Redacted returns a copy safe to send to the web UI (no secret key or passphrase plaintext).
func (c SyncSettings) Redacted() SyncSettings {
	c.HasSecret = c.SecretKey != ""
	c.HasPassphrase = c.Passphrase != ""
	c.SecretKey = ""
	c.Passphrase = ""
	return c
}

// SyncState, SyncCursor, SyncOutboxItem, and SyncConflict are aliased from pkg/workbench/store
// so standalone Workbench modules and flagship Dashbord adapters share identical Go types.
type (
	SyncState      = wbstore.SyncState
	SyncCursor     = wbstore.SyncCursor
	SyncOutboxItem = wbstore.SyncOutboxItem
	SyncConflict   = wbstore.SyncConflict
)

func (s *Store) migrateSync() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS sync_state (
	module      TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	base_hash   TEXT NOT NULL DEFAULT '',
	base_hlc    TEXT NOT NULL DEFAULT '',
	field_hlcs  TEXT NOT NULL DEFAULT '{}',
	local_dirty INTEGER NOT NULL DEFAULT 0,
	local_hlc   TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (module, entity_type, entity_id)
);
CREATE TABLE IF NOT EXISTS sync_cursors (
	module           TEXT NOT NULL,
	remote_device_id TEXT NOT NULL,
	last_seq         INTEGER NOT NULL DEFAULT 0,
	last_snapshot    TEXT NOT NULL DEFAULT '',
	updated_at       DATETIME NOT NULL,
	PRIMARY KEY (module, remote_device_id)
);
CREATE TABLE IF NOT EXISTS sync_outbox (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	module      TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	hlc         TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sync_outbox_mod ON sync_outbox(module, id);
CREATE TABLE IF NOT EXISTS sync_conflicts (
	id                 TEXT PRIMARY KEY,
	module             TEXT NOT NULL,
	entity_type        TEXT NOT NULL,
	entity_id          TEXT NOT NULL,
	copy_id            TEXT NOT NULL DEFAULT '',
	kind               TEXT NOT NULL DEFAULT 'edit_conflict',
	winner             TEXT NOT NULL DEFAULT '',
	summary            TEXT NOT NULL DEFAULT '',
	payload_json       TEXT NOT NULL DEFAULT '',
	local_payload      TEXT NOT NULL DEFAULT '',
	remote_payload     TEXT NOT NULL DEFAULT '',
	local_hlc          TEXT NOT NULL DEFAULT '',
	remote_hlc         TEXT NOT NULL DEFAULT '',
	remote_device_name TEXT NOT NULL DEFAULT '',
	resolved           INTEGER NOT NULL DEFAULT 0,
	resolution         TEXT NOT NULL DEFAULT '',
	resolved_at        DATETIME,
	created_at         DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sync_conflicts_open ON sync_conflicts(resolved, created_at DESC);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("sync_state", "local_hlc", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for _, col := range [][2]string{
		{"kind", "TEXT NOT NULL DEFAULT 'edit_conflict'"},
		{"winner", "TEXT NOT NULL DEFAULT ''"},
		{"local_payload", "TEXT NOT NULL DEFAULT ''"},
		{"remote_payload", "TEXT NOT NULL DEFAULT ''"},
		{"local_hlc", "TEXT NOT NULL DEFAULT ''"},
		{"remote_hlc", "TEXT NOT NULL DEFAULT ''"},
		{"remote_device_name", "TEXT NOT NULL DEFAULT ''"},
		{"resolution", "TEXT NOT NULL DEFAULT ''"},
		{"resolved_at", "DATETIME"},
	} {
		if err := s.ensureColumn("sync_conflicts", col[0], col[1]); err != nil {
			return err
		}
	}
	// Clean up legacy sync tracking rows for ssh_key (moved from hosts -> preferences)
	// and git_account (moved from projects -> preferences) so syncer never mistakes the
	// module relocation for local deletions and broadcasts tombstones to older devices.
	_, _ = s.db.Exec(`DELETE FROM sync_state WHERE (module=? AND entity_type='ssh_key') OR (module=? AND entity_type='git_account')`, SyncModHosts, SyncModProjects)
	_, _ = s.db.Exec(`DELETE FROM sync_outbox WHERE (module=? AND entity_type='ssh_key') OR (module=? AND entity_type='git_account')`, SyncModHosts, SyncModProjects)
	return nil
}

// GetSyncSettings returns the independent sync configuration, initializing a stable device_id once.
func (s *Store) GetSyncSettings() (SyncSettings, error) {
	out := DefaultSyncSettings()
	found, err := s.getEncryptedSetting(syncSettingsKey, &out)
	if err != nil {
		return DefaultSyncSettings(), err
	}
	if !found || strings.TrimSpace(out.DeviceID) == "" {
		out.DeviceID = uuid.NewString()
		out = out.normalized()
		_ = s.saveEncryptedSetting(syncSettingsKey, out)
		return out, nil
	}
	return out.normalized(), nil
}

// SaveSyncSettings persists sync settings while preserving SecretKey and Passphrase if omitted.
func (s *Store) SaveSyncSettings(in SyncSettings) (SyncSettings, error) {
	cur, err := s.GetSyncSettings()
	if err != nil {
		return SyncSettings{}, err
	}
	if in.DeviceID == "" {
		in.DeviceID = cur.DeviceID
	}
	if in.SecretKey == "" {
		in.SecretKey = cur.SecretKey
	}
	if in.Passphrase == "" {
		in.Passphrase = cur.Passphrase
	}
	if in.KeyEpoch == 0 {
		in.KeyEpoch = cur.KeyEpoch
	}
	in = in.normalized()
	if err := s.saveEncryptedSetting(syncSettingsKey, in); err != nil {
		return SyncSettings{}, err
	}
	return in, nil
}

// RecordSyncChange records a local user-originated change into sync_outbox and upserts sync_state
// with local_dirty=1 and an exact local_hlc (kernel SyncTables).
// Sync engine merge writes MUST NOT call this method (preventing ping-pong loops).
func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	_ = s.SyncTables.RecordSyncChange(module, entityType, entityID, deleted)
}

// AddSyncConflict records a new conflict (idempotent by ID); proxyd preview items get their own kind.
func (s *Store) AddSyncConflict(c SyncConflict) error {
	if c.Kind == "" && c.EntityType == "proxyd_pending" {
		c.Kind = "proxyd_pending"
	}
	return s.SyncTables.AddSyncConflict(c)
}

// ServerSyncSettings derives the new instance's sync settings from this device's: same storage and
// passphrase, but its own device ID and name, and never the modules that act on the machine itself.
func ServerSyncSettings(cur SyncSettings, deviceName string) (SyncSettings, error) {
	if strings.TrimSpace(cur.Bucket) == "" || strings.TrimSpace(cur.AccessKey) == "" || cur.SecretKey == "" {
		return SyncSettings{}, errors.New("本机尚未配置同步存储")
	}
	if cur.Passphrase == "" {
		return SyncSettings{}, errors.New("本机尚未设置同步口令")
	}
	out := cur
	out.DeviceID = "" // the server keeps the ID it generated itself
	out.DeviceName = deviceName
	out.Enabled = true
	out.Modules.Proxyd = false    // desktop proxy config must not land in the server's proxyd
	out.Modules.Tailscale = false // node settings are per machine
	out.HasSecret, out.HasPassphrase = false, false
	return out, nil
}

// Kernel converts these settings to the kernel sync engine's shape: module switches become a
// map keyed by module ID and the proxyd apply mode becomes ApplyModes["proxyd"].
func (c SyncSettings) Kernel() wbstore.SyncSettings {
	mods := map[string]bool{}
	if raw, err := json.Marshal(c.Modules); err == nil {
		_ = json.Unmarshal(raw, &mods)
	}
	return wbstore.SyncSettings{
		Enabled:            c.Enabled,
		DeviceID:           c.DeviceID,
		DeviceName:         c.DeviceName,
		Provider:           c.Provider,
		Endpoint:           c.Endpoint,
		Region:             c.Region,
		Bucket:             c.Bucket,
		Prefix:             c.Prefix,
		AccessKey:          c.AccessKey,
		SecretKey:          c.SecretKey,
		HasSecret:          c.HasSecret,
		PathStyle:          c.PathStyle,
		Passphrase:         c.Passphrase,
		HasPassphrase:      c.HasPassphrase,
		KeyEpoch:           c.KeyEpoch,
		IntervalMinutes:    c.IntervalMinutes,
		Modules:            mods,
		SyncCredentials:    c.SyncCredentials,
		ApplyModes:         map[string]string{SyncModProxyd: c.ProxydApplyMode},
		QuotaMB:            c.QuotaMB,
		LogRetentionDays:   c.LogRetentionDays,
		SnapshotDailyKeep:  c.SnapshotDailyKeep,
		SnapshotWeeklyKeep: c.SnapshotWeeklyKeep,
		MaxDeviceBackups:   c.MaxDeviceBackups,
		AutoBackupEnabled:  c.AutoBackupEnabled,
	}
}

// SyncSettingsFromKernel is the inverse of SyncSettings.Kernel (unknown module IDs are dropped).
func SyncSettingsFromKernel(k wbstore.SyncSettings) SyncSettings {
	var mods SyncModules
	if raw, err := json.Marshal(k.Modules); err == nil {
		_ = json.Unmarshal(raw, &mods)
	}
	return SyncSettings{
		Enabled:            k.Enabled,
		DeviceID:           k.DeviceID,
		DeviceName:         k.DeviceName,
		Provider:           k.Provider,
		Endpoint:           k.Endpoint,
		Region:             k.Region,
		Bucket:             k.Bucket,
		Prefix:             k.Prefix,
		AccessKey:          k.AccessKey,
		SecretKey:          k.SecretKey,
		HasSecret:          k.HasSecret,
		PathStyle:          k.PathStyle,
		Passphrase:         k.Passphrase,
		HasPassphrase:      k.HasPassphrase,
		KeyEpoch:           k.KeyEpoch,
		IntervalMinutes:    k.IntervalMinutes,
		Modules:            mods,
		SyncCredentials:    k.SyncCredentials,
		ProxydApplyMode:    k.ApplyMode(SyncModProxyd),
		QuotaMB:            k.QuotaMB,
		LogRetentionDays:   k.LogRetentionDays,
		SnapshotDailyKeep:  k.SnapshotDailyKeep,
		SnapshotWeeklyKeep: k.SnapshotWeeklyKeep,
		MaxDeviceBackups:   k.MaxDeviceBackups,
		AutoBackupEnabled:  k.AutoBackupEnabled,
	}
}
