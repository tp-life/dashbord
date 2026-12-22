package store

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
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

// SyncSettings is the kernel sync configuration: Modules is keyed by sync module ID and the proxyd
// apply mode lives in ApplyModes[SyncModProxyd]. It is device-local (sealed in app_settings under
// "sync", never synced).
type SyncSettings = wbstore.SyncSettings

// DefaultSyncSettings returns the flagship defaults: Cloudflare R2 preset, "dashbord-sync" prefix,
// 512 MB quota cap and the default-selected modules.
func DefaultSyncSettings() SyncSettings {
	host, _ := os.Hostname()
	if strings.TrimSpace(host) == "" {
		host = "Dashbord"
	}
	d := wbstore.DefaultSyncSettings()
	d.DeviceName = host
	d.Prefix = "dashbord-sync"
	d.Modules = map[string]bool{
		SyncModNotes: true, SyncModSchedule: true, SyncModProjects: true, SyncModRSS: true, SyncModMarket: true,
		SyncModPreferences: true, SyncModPlugins: true, SyncModModuleData: true, SyncModCollect: true, SyncModBooks: true,
	}
	return d
}

// legacySyncSettings carries the fields that only the pre-kernel flagship JSON had.
type legacySyncSettings struct {
	ProxydApplyMode string `json:"proxyd_apply_mode"`
}

// DecodeSyncSettings parses saved or posted settings JSON. The pre-kernel flagship shape stored the
// proxyd apply mode as "proxyd_apply_mode"; it is folded into ApplyModes unless that already names
// proxyd. The module set in raw replaces the defaults instead of merging with them.
func DecodeSyncSettings(raw []byte, base SyncSettings) (SyncSettings, error) {
	out := base.Clone()
	out.Modules = nil
	if err := json.Unmarshal(raw, &out); err != nil {
		return base, err
	}
	var legacy legacySyncSettings
	_ = json.Unmarshal(raw, &legacy)
	if legacy.ProxydApplyMode != "" {
		if _, ok := out.ApplyModes[SyncModProxyd]; !ok {
			if out.ApplyModes == nil {
				out.ApplyModes = map[string]string{}
			}
			out.ApplyModes[SyncModProxyd] = legacy.ProxydApplyMode
		}
	}
	if out.Modules == nil {
		out.Modules = base.Clone().Modules
	}
	return out, nil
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
	def := DefaultSyncSettings()
	var raw json.RawMessage
	found, err := s.getEncryptedSetting(syncSettingsKey, &raw)
	if err != nil {
		return def, err
	}
	out := def
	if found && len(raw) > 0 {
		if out, err = DecodeSyncSettings(raw, def); err != nil {
			return def, err
		}
	}
	if strings.TrimSpace(out.DeviceID) == "" {
		out.DeviceID = uuid.NewString()
		out = out.Normalized(def)
		_ = s.saveEncryptedSetting(syncSettingsKey, out)
		return out, nil
	}
	return out.Normalized(def), nil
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
	in = in.Normalized(DefaultSyncSettings())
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
	out := cur.Clone()
	out.DeviceID = "" // the server keeps the ID it generated itself
	out.DeviceName = deviceName
	out.Enabled = true
	out.Modules[SyncModProxyd] = false    // desktop proxy config must not land in the server's proxyd
	out.Modules[SyncModTailscale] = false // node settings are per machine
	out.HasSecret, out.HasPassphrase = false, false
	return out, nil
}
