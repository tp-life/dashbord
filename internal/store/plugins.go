package store

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/tp-life/workbench/extensions/plugins"
)

/*
 * Frontend JS plugins (kernel github.com/tp-life/workbench/extensions/plugins).
 *
 * Sync ownership (AGENTS.md §1.1):
 *   - plugins rows of source github/local      → sync module "plugins" (entity "plugin")
 *   - plugins rows of source dev and dev_path  → excluded: bound to a directory on this machine
 *   - allow_local_network                      → excluded: per-machine exception, never exported
 *   - plugin_kv with local_only = 0            → sync module "plugins" (entity "kv", one per key)
 *   - plugin_kv with local_only = 1            → excluded: machine-local cache / runtime state
 *   - plugin_schedule_items                    → excluded: runtime projection each device rebuilds
 *   - ~/.dashbord/plugins/ files               → excluded: re-downloadable install artifacts
 *
 * The SQL lives in the kernel (plugins.SQLStore); the flagship keeps its own CREATE statements
 * (schema fingerprint) and its calendar table name plugin_schedule_items.
 */

// Plugin sources.
const (
	PluginSourceGitHub = plugins.PluginSourceGitHub
	PluginSourceLocal  = plugins.PluginSourceLocal
	PluginSourceDev    = plugins.PluginSourceDev
)

// Plugin KV limits.
const (
	PluginKVMaxValueBytes      = plugins.PluginKVMaxValueBytes
	PluginKVMaxTotalBytes      = plugins.PluginKVMaxTotalBytes
	PluginKVMaxLocalValueBytes = plugins.PluginKVMaxLocalValueBytes
	PluginKVMaxLocalTotalBytes = plugins.PluginKVMaxLocalTotalBytes
)

var (
	ErrPluginKVTooLarge = plugins.ErrPluginKVTooLarge
	ErrPluginKVQuota    = plugins.ErrPluginKVQuota
)

type (
	Plugin             = plugins.Plugin
	PluginKV           = plugins.PluginKV
	PluginScheduleItem = plugins.ExternalItem
)

// PluginScheduleItemID is the canonical calendar ID of a plugin item.
func PluginScheduleItemID(pluginID, externalID string) string {
	return plugins.ExternalItemID(pluginID, externalID)
}

// PluginMetaSyncID is the sync entity ID of a plugin row.
func PluginMetaSyncID(pluginID string) string { return plugins.PluginMetaSyncID(pluginID) }

// PluginKVSyncID is the sync entity ID of one plugin KV key.
func PluginKVSyncID(pluginID, key string) string { return plugins.PluginKVSyncID(pluginID, key) }

var pluginsMu sync.Mutex

// Plugins returns the kernel plugin store on this database (calendar table plugin_schedule_items,
// outbox through RecordSyncChange, not-found errors matching ErrNotFound).
func (s *Store) Plugins() *plugins.SQLStore {
	pluginsMu.Lock()
	defer pluginsMu.Unlock()
	if s.plugins == nil {
		ps := plugins.NewSQLStore(s.db, s.cipher, s.RecordSyncChange)
		ps.ItemsTable = "plugin_schedule_items"
		ps.NotFound = ErrNotFound
		s.plugins = ps
	}
	return s.plugins
}

func (s *Store) migratePlugins() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS plugins (
	id                  TEXT PRIMARY KEY,
	name                TEXT NOT NULL,
	version             TEXT NOT NULL,
	description         TEXT NOT NULL DEFAULT '',
	author              TEXT NOT NULL DEFAULT '',
	source              TEXT NOT NULL,
	repo                TEXT NOT NULL DEFAULT '',
	ref                 TEXT NOT NULL DEFAULT '',
	release_tag         TEXT NOT NULL DEFAULT '',
	dev_path            TEXT NOT NULL DEFAULT '',
	enabled             INTEGER NOT NULL DEFAULT 1,
	manifest_json       TEXT NOT NULL,
	granted_perms       TEXT NOT NULL DEFAULT '[]',
	granted_hosts       TEXT NOT NULL DEFAULT '[]',
	allow_local_network INTEGER NOT NULL DEFAULT 0,
	installed_at        DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS plugin_kv (
	plugin_id   TEXT NOT NULL,
	key         TEXT NOT NULL,
	value_json  TEXT NOT NULL DEFAULT '',
	sealed      BLOB,
	secret      INTEGER NOT NULL DEFAULT 0,
	local_only  INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (plugin_id, key)
);
CREATE TABLE IF NOT EXISTS plugin_schedule_items (
	id          TEXT PRIMARY KEY,
	plugin_id   TEXT NOT NULL,
	external_id TEXT NOT NULL,
	title       TEXT NOT NULL,
	start_at    DATETIME NOT NULL,
	end_at      DATETIME NOT NULL,
	all_day     INTEGER NOT NULL DEFAULT 0,
	remind_min  INTEGER NOT NULL DEFAULT 0,
	reminded_at DATETIME,
	done        INTEGER NOT NULL DEFAULT 0,
	link_tab    TEXT NOT NULL DEFAULT '',
	link_ref    TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL,
	UNIQUE (plugin_id, external_id)
);
CREATE INDEX IF NOT EXISTS idx_plugin_sched_range ON plugin_schedule_items(start_at, end_at);
`)
	return err
}

// ---------------------------------------------------------------- delegation

func (s *Store) ListPlugins() ([]Plugin, error)       { return s.Plugins().ListPlugins() }
func (s *Store) GetPlugin(id string) (*Plugin, error) { return s.Plugins().GetPlugin(id) }
func (s *Store) SavePlugin(p Plugin) error            { return s.Plugins().SavePlugin(p) }
func (s *Store) SetPluginEnabled(id string, enabled bool) (*Plugin, error) {
	return s.Plugins().SetPluginEnabled(id, enabled)
}
func (s *Store) SetPluginGrants(id string, perms, hosts []string, allowLocal *bool) (*Plugin, error) {
	return s.Plugins().SetPluginGrants(id, perms, hosts, allowLocal)
}
func (s *Store) DeletePlugin(id string, purgeData bool) error {
	return s.Plugins().DeletePlugin(id, purgeData)
}
func (s *Store) SyncUpsertPlugin(p Plugin) error  { return s.Plugins().SyncUpsertPlugin(p) }
func (s *Store) SyncDeletePlugin(id string) error { return s.Plugins().SyncDeletePlugin(id) }
func (s *Store) ListPluginKV(pluginID string) ([]PluginKV, error) {
	return s.Plugins().ListPluginKV(pluginID)
}
func (s *Store) GetPluginKV(pluginID, key string) (*PluginKV, error) {
	return s.Plugins().GetPluginKV(pluginID, key)
}
func (s *Store) PluginKVUsage(pluginID string) (synced, local int64, err error) {
	return s.Plugins().PluginKVUsage(pluginID)
}
func (s *Store) SetPluginKV(pluginID, key string, value json.RawMessage, secret, localOnly bool) error {
	return s.Plugins().SetPluginKV(pluginID, key, value, secret, localOnly)
}
func (s *Store) DeletePluginKV(pluginID, key string) error {
	return s.Plugins().DeletePluginKV(pluginID, key)
}
func (s *Store) ListSyncedPluginKV() ([]PluginKV, error)   { return s.Plugins().ListSyncedPluginKV() }
func (s *Store) ListAllPluginKVKeys() ([][2]string, error) { return s.Plugins().ListAllPluginKVKeys() }
func (s *Store) SyncUpsertPluginKV(kv PluginKV, includeSecrets bool) error {
	return s.Plugins().SyncUpsertPluginKV(kv, includeSecrets)
}
func (s *Store) SyncDeletePluginKV(pluginID, key string) error {
	return s.Plugins().SyncDeletePluginKV(pluginID, key)
}
func (s *Store) UpsertPluginScheduleItem(it PluginScheduleItem) (*PluginScheduleItem, error) {
	return s.Plugins().UpsertExternalItem(it)
}
func (s *Store) DeletePluginScheduleItem(pluginID, externalID string) error {
	return s.Plugins().DeleteExternalItem(pluginID, externalID)
}
func (s *Store) DeletePluginScheduleItems(pluginID string) error {
	return s.Plugins().DeleteExternalItems(pluginID)
}
func (s *Store) ListPluginScheduleItems(from, to time.Time) ([]PluginScheduleItem, error) {
	return s.Plugins().ListExternalItems(from, to)
}
func (s *Store) SetPluginScheduleItemReminded(id string, occ time.Time) error {
	return s.Plugins().SetExternalItemReminded(id, occ)
}
