package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const syncSettingsKey = "sync"

// SyncNamespaceUUID is the fixed UUIDv5 namespace shared by store and syncer for deterministic sync IDs.
var SyncNamespaceUUID = uuid.MustParse("7c6b9b42-9c83-4e54-8a11-3d21a8e5f102")

// SyncDeterministicUUID5 returns a stable UUIDv5 derived from parts.
func SyncDeterministicUUID5(parts ...string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte(0)
		}
		b.WriteString(p)
	}
	return uuid.NewSHA1(SyncNamespaceUUID, []byte(b.String())).String()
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

// SyncState tracks the per-entity sync baseline for three-way comparison and ping-pong elimination.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncState struct {
	Module     string
	EntityType string
	EntityID   string
	BaseHash   string
	BaseHLC    string
	FieldHLCs  map[string]string
	LocalDirty bool
	LocalHLC   string
	Deleted    bool
	UpdatedAt  time.Time
}

// SyncCursor tracks the latest consumed log sequence per remote device for a module.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncCursor struct {
	Module         string
	RemoteDeviceID string
	LastSeq        int64
	LastSnapshot   string
	UpdatedAt      time.Time
}

// SyncOutboxItem is a pending local change waiting to be pushed.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncOutboxItem struct {
	ID         int64
	Module     string
	EntityType string
	EntityID   string
	HLC        string
	Deleted    bool
	CreatedAt  time.Time
}

// SyncConflict records a conflict item requiring user visibility or resolution.
// Explicitly excluded from cross-device sync (local conflict queue; resolving an item
// writes the chosen entity state which then syncs normally via the module adapter).
type SyncConflict struct {
	ID               string     `json:"id"`
	Module           string     `json:"module"`
	EntityType       string     `json:"entity_type"`
	EntityID         string     `json:"entity_id"`
	CopyID           string     `json:"copy_id,omitempty"`
	Kind             string     `json:"kind,omitempty"`
	Winner           string     `json:"winner,omitempty"`
	Summary          string     `json:"summary"`
	PayloadJSON      string     `json:"payload_json,omitempty"`
	LocalPayload     string     `json:"-"`
	RemotePayload    string     `json:"-"`
	LocalHLC         string     `json:"local_hlc,omitempty"`
	RemoteHLC        string     `json:"remote_hlc,omitempty"`
	RemoteDeviceName string     `json:"remote_device_name,omitempty"`
	Resolved         bool       `json:"resolved"`
	Resolution       string     `json:"resolution,omitempty"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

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

// SetSyncOutboxHook registers a callback invoked after local user changes enter sync_outbox.
func (s *Store) SetSyncOutboxHook(fn func(module string)) {
	s.syncHookMu.Lock()
	s.syncHook = fn
	s.syncHookMu.Unlock()
}

// SetSyncHLCFunc registers a monotonic HLC generator (wired by syncer.Engine) so local mutations
// receive exact HLC timestamps at edit time instead of wall-clock guesses during Pull.
func (s *Store) SetSyncHLCFunc(fn func() string) {
	s.syncHookMu.Lock()
	s.syncHLCFn = fn
	s.syncHookMu.Unlock()
}

func (s *Store) nextSyncHLC(now time.Time) string {
	s.syncHookMu.Lock()
	fn := s.syncHLCFn
	s.syncHookMu.Unlock()
	if fn != nil {
		if h := fn(); h != "" {
			return h
		}
	}
	devID := "local"
	if s.cipher != nil {
		if cfg, err := s.GetSyncSettings(); err == nil && cfg.DeviceID != "" {
			devID = cfg.DeviceID
		}
	}
	return fmt.Sprintf("%013d-%06d-%s", now.UTC().UnixMilli(), 0, devID)
}

// MaxKnownSyncHLC returns the lexicographically highest HLC stored in sync_state, used to seed
// the sync engine's HLC clock on startup so timestamps remain monotonic across restarts.
func (s *Store) MaxKnownSyncHLC() string {
	var maxBase, maxLocal sql.NullString
	_ = s.db.QueryRow(`SELECT MAX(base_hlc), MAX(local_hlc) FROM sync_state`).Scan(&maxBase, &maxLocal)
	if maxLocal.String > maxBase.String {
		return maxLocal.String
	}
	return maxBase.String
}

// RecordSyncChange records a local user-originated change into sync_outbox and upserts sync_state
// with local_dirty=1 and an exact local_hlc.
// Sync engine merge writes MUST NOT call this method (preventing ping-pong loops).
func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if module == "" || entityType == "" || entityID == "" {
		return
	}
	now := time.Now().UTC()
	hlc := s.nextSyncHLC(now)
	_, _ = s.db.Exec(`INSERT INTO sync_outbox (module, entity_type, entity_id, hlc, deleted, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		module, entityType, entityID, hlc, boolToInt(deleted), now)
	_, _ = s.db.Exec(`
		INSERT INTO sync_state (module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at)
		VALUES (?, ?, ?, '', '', '{}', 1, ?, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			local_dirty = 1,
			local_hlc   = excluded.local_hlc,
			deleted     = excluded.deleted,
			updated_at  = excluded.updated_at
	`, module, entityType, entityID, hlc, boolToInt(deleted), now)

	s.syncHookMu.Lock()
	fn := s.syncHook
	s.syncHookMu.Unlock()
	if fn != nil {
		fn(module)
	}
}

// ListSyncOutbox returns pending outbox items for a module (or all modules when module == "").
func (s *Store) ListSyncOutbox(module string) ([]SyncOutboxItem, error) {
	var rows *sql.Rows
	var err error
	if module == "" {
		rows, err = s.db.Query(`SELECT id, module, entity_type, entity_id, hlc, deleted, created_at FROM sync_outbox ORDER BY id ASC`)
	} else {
		rows, err = s.db.Query(`SELECT id, module, entity_type, entity_id, hlc, deleted, created_at FROM sync_outbox WHERE module=? ORDER BY id ASC`, module)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncOutboxItem
	for rows.Next() {
		var it SyncOutboxItem
		var del int
		if err := rows.Scan(&it.ID, &it.Module, &it.EntityType, &it.EntityID, &it.HLC, &del, &it.CreatedAt); err != nil {
			return nil, err
		}
		it.Deleted = del != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountSyncOutbox returns the number of distinct pending entities per module.
func (s *Store) CountSyncOutbox() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT module, COUNT(DISTINCT entity_type || ':' || entity_id) FROM sync_outbox GROUP BY module`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var mod string
		var cnt int
		if err := rows.Scan(&mod, &cnt); err != nil {
			return nil, err
		}
		out[mod] = cnt
	}
	return out, rows.Err()
}

// ClearSyncOutboxUpTo removes outbox records for module with id <= maxID.
func (s *Store) ClearSyncOutboxUpTo(module string, maxID int64) error {
	_, err := s.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND id<=?`, module, maxID)
	return err
}

// ClearSyncOutboxEntity removes pending outbox entries for one specific entity.
func (s *Store) ClearSyncOutboxEntity(module, entityType, entityID string) error {
	_, err := s.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND entity_type=? AND entity_id=?`, module, entityType, entityID)
	return err
}

// GetSyncState loads the sync baseline for one entity, or nil if never synced.
func (s *Store) GetSyncState(module, entityType, entityID string) (*SyncState, error) {
	var st SyncState
	var fieldJSON string
	var dirty, del int
	err := s.db.QueryRow(`SELECT module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at
		FROM sync_state WHERE module=? AND entity_type=? AND entity_id=?`, module, entityType, entityID).
		Scan(&st.Module, &st.EntityType, &st.EntityID, &st.BaseHash, &st.BaseHLC, &fieldJSON, &dirty, &st.LocalHLC, &del, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st.LocalDirty = dirty != 0
	st.Deleted = del != 0
	st.FieldHLCs = map[string]string{}
	if fieldJSON != "" {
		_ = json.Unmarshal([]byte(fieldJSON), &st.FieldHLCs)
	}
	return &st, nil
}

// ListSyncStates returns all sync_state entries for a module.
func (s *Store) ListSyncStates(module string) ([]SyncState, error) {
	rows, err := s.db.Query(`SELECT module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at
		FROM sync_state WHERE module=?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncState
	for rows.Next() {
		var st SyncState
		var fieldJSON string
		var dirty, del int
		if err := rows.Scan(&st.Module, &st.EntityType, &st.EntityID, &st.BaseHash, &st.BaseHLC, &fieldJSON, &dirty, &st.LocalHLC, &del, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.LocalDirty = dirty != 0
		st.Deleted = del != 0
		st.FieldHLCs = map[string]string{}
		if fieldJSON != "" {
			_ = json.Unmarshal([]byte(fieldJSON), &st.FieldHLCs)
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// UpsertSyncState saves or updates one entity's baseline state.
func (s *Store) UpsertSyncState(st SyncState) error {
	if st.FieldHLCs == nil {
		st.FieldHLCs = map[string]string{}
	}
	rawFields, _ := json.Marshal(st.FieldHLCs)
	now := time.Now().UTC()
	_, err := s.db.Exec(`
		INSERT INTO sync_state (module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			base_hash=excluded.base_hash,
			base_hlc=excluded.base_hlc,
			field_hlcs=excluded.field_hlcs,
			local_dirty=excluded.local_dirty,
			local_hlc=excluded.local_hlc,
			deleted=excluded.deleted,
			updated_at=excluded.updated_at
	`, st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC, string(rawFields), boolToInt(st.LocalDirty), st.LocalHLC, boolToInt(st.Deleted), now)
	return err
}

// ResetSyncStateForModule clears sync_state, cursors, and outbox for one module (used on full restore).
func (s *Store) ResetSyncStateForModule(module string) error {
	_, _ = s.db.Exec(`DELETE FROM sync_state WHERE module=?`, module)
	_, _ = s.db.Exec(`DELETE FROM sync_cursors WHERE module=?`, module)
	_, _ = s.db.Exec(`DELETE FROM sync_outbox WHERE module=?`, module)
	return nil
}

// GetSyncCursor returns the cursor for (module, remoteDeviceID).
func (s *Store) GetSyncCursor(module, remoteDeviceID string) (SyncCursor, error) {
	var c SyncCursor
	err := s.db.QueryRow(`SELECT module, remote_device_id, last_seq, last_snapshot, updated_at
		FROM sync_cursors WHERE module=? AND remote_device_id=?`, module, remoteDeviceID).
		Scan(&c.Module, &c.RemoteDeviceID, &c.LastSeq, &c.LastSnapshot, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncCursor{Module: module, RemoteDeviceID: remoteDeviceID}, nil
	}
	return c, err
}

// ListSyncCursors returns all cursors for a module.
func (s *Store) ListSyncCursors(module string) ([]SyncCursor, error) {
	rows, err := s.db.Query(`SELECT module, remote_device_id, last_seq, last_snapshot, updated_at FROM sync_cursors WHERE module=?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncCursor
	for rows.Next() {
		var c SyncCursor
		if err := rows.Scan(&c.Module, &c.RemoteDeviceID, &c.LastSeq, &c.LastSnapshot, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpsertSyncCursor updates the cursor for (module, remoteDeviceID).
func (s *Store) UpsertSyncCursor(c SyncCursor) error {
	_, err := s.db.Exec(`
		INSERT INTO sync_cursors (module, remote_device_id, last_seq, last_snapshot, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(module, remote_device_id) DO UPDATE SET
			last_seq=excluded.last_seq,
			last_snapshot=excluded.last_snapshot,
			updated_at=excluded.updated_at
	`, c.Module, c.RemoteDeviceID, c.LastSeq, c.LastSnapshot, time.Now().UTC())
	return err
}

const conflictPayloadEncPrefix = "enc:"

func (s *Store) sealConflictPayload(plain string) string {
	if plain == "" || s.cipher == nil {
		return plain
	}
	enc, err := s.cipher.Encrypt(plain)
	if err != nil {
		return plain
	}
	return conflictPayloadEncPrefix + enc
}

func (s *Store) openConflictPayload(stored string) string {
	if !strings.HasPrefix(stored, conflictPayloadEncPrefix) || s.cipher == nil {
		return stored
	}
	plain, err := s.cipher.Decrypt(strings.TrimPrefix(stored, conflictPayloadEncPrefix))
	if err != nil {
		return ""
	}
	return plain
}

// AddSyncConflict records a new conflict (idempotent by ID).
func (s *Store) AddSyncConflict(c SyncConflict) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.Kind == "" {
		if c.EntityType == "proxyd_pending" {
			c.Kind = "proxyd_pending"
		} else if c.CopyID != "" {
			c.Kind = "note_copy"
		} else {
			c.Kind = "edit_conflict"
		}
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	locSealed := s.sealConflictPayload(c.LocalPayload)
	remSealed := s.sealConflictPayload(c.RemotePayload)
	_, err := s.db.Exec(`
		INSERT INTO sync_conflicts (
			id, module, entity_type, entity_id, copy_id, kind, winner, summary,
			payload_json, local_payload, remote_payload, local_hlc, remote_hlc,
			remote_device_name, resolved, resolution, resolved_at, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			copy_id=excluded.copy_id,
			kind=excluded.kind,
			winner=excluded.winner,
			summary=excluded.summary,
			payload_json=excluded.payload_json,
			local_payload=excluded.local_payload,
			remote_payload=excluded.remote_payload,
			local_hlc=excluded.local_hlc,
			remote_hlc=excluded.remote_hlc,
			remote_device_name=excluded.remote_device_name,
			resolved=excluded.resolved,
			resolution=excluded.resolution,
			resolved_at=excluded.resolved_at
	`, c.ID, c.Module, c.EntityType, c.EntityID, c.CopyID, c.Kind, c.Winner, c.Summary,
		c.PayloadJSON, locSealed, remSealed, c.LocalHLC, c.RemoteHLC,
		c.RemoteDeviceName, boolToInt(c.Resolved), c.Resolution, c.ResolvedAt, c.CreatedAt)
	return err
}

// ListSyncConflicts returns conflicts, optionally filtering to unresolved only.
func (s *Store) ListSyncConflicts(onlyOpen bool) ([]SyncConflict, error) {
	return s.ListSyncConflictsFiltered(onlyOpen, "")
}

// ListSyncConflictsFiltered returns conflicts filtered by open state and optional module.
func (s *Store) ListSyncConflictsFiltered(onlyOpen bool, module string) ([]SyncConflict, error) {
	q := `SELECT id, module, entity_type, entity_id, copy_id, kind, winner, summary,
		payload_json, local_payload, remote_payload, local_hlc, remote_hlc,
		remote_device_name, resolved, resolution, resolved_at, created_at
		FROM sync_conflicts`
	var conds []string
	var args []any
	if onlyOpen {
		conds = append(conds, `resolved=0`)
	}
	if module != "" {
		conds = append(conds, `module=?`)
		args = append(args, module)
	}
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	q += ` ORDER BY resolved ASC, created_at DESC LIMIT 200`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncConflict{}
	for rows.Next() {
		var c SyncConflict
		var res int
		var locEnc, remEnc string
		var resolvedAt sql.NullTime
		if err := rows.Scan(
			&c.ID, &c.Module, &c.EntityType, &c.EntityID, &c.CopyID, &c.Kind, &c.Winner, &c.Summary,
			&c.PayloadJSON, &locEnc, &remEnc, &c.LocalHLC, &c.RemoteHLC,
			&c.RemoteDeviceName, &res, &c.Resolution, &resolvedAt, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		c.Resolved = res != 0
		if resolvedAt.Valid {
			t := resolvedAt.Time.UTC()
			c.ResolvedAt = &t
		}
		c.LocalPayload = s.openConflictPayload(locEnc)
		c.RemotePayload = s.openConflictPayload(remEnc)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ResolveSyncConflict marks a conflict resolved with default "dismiss" resolution.
func (s *Store) ResolveSyncConflict(id string) error {
	return s.ResolveSyncConflictWithAction(id, "dismiss")
}

// ResolveSyncConflictWithAction marks a conflict resolved and records the chosen resolution action.
func (s *Store) ResolveSyncConflictWithAction(id, resolution string) error {
	if resolution == "" {
		resolution = "dismiss"
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`UPDATE sync_conflicts SET resolved=1, resolution=?, resolved_at=? WHERE id=?`, resolution, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetSyncConflict returns one conflict by ID.
func (s *Store) GetSyncConflict(id string) (*SyncConflict, error) {
	var c SyncConflict
	var res int
	var locEnc, remEnc string
	var resolvedAt sql.NullTime
	err := s.db.QueryRow(`SELECT id, module, entity_type, entity_id, copy_id, kind, winner, summary,
		payload_json, local_payload, remote_payload, local_hlc, remote_hlc,
		remote_device_name, resolved, resolution, resolved_at, created_at
		FROM sync_conflicts WHERE id=?`, id).
		Scan(
			&c.ID, &c.Module, &c.EntityType, &c.EntityID, &c.CopyID, &c.Kind, &c.Winner, &c.Summary,
			&c.PayloadJSON, &locEnc, &remEnc, &c.LocalHLC, &c.RemoteHLC,
			&c.RemoteDeviceName, &res, &c.Resolution, &resolvedAt, &c.CreatedAt,
		)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Resolved = res != 0
	if resolvedAt.Valid {
		t := resolvedAt.Time.UTC()
		c.ResolvedAt = &t
	}
	c.LocalPayload = s.openConflictPayload(locEnc)
	c.RemotePayload = s.openConflictPayload(remEnc)
	return &c, nil
}

// BackfillSyncFieldHLCs stores field baselines for an entity that has none yet. It writes nothing when
// the entity changed in the meantime, so a pending local edit is never marked clean.
func (s *Store) BackfillSyncFieldHLCs(st SyncState) {
	raw, err := json.Marshal(st.FieldHLCs)
	if err != nil {
		return
	}
	_, _ = s.db.Exec(`UPDATE sync_state SET field_hlcs=? WHERE module=? AND entity_type=? AND entity_id=? AND base_hash=? AND base_hlc=? AND local_dirty=0`,
		string(raw), st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC)
}
