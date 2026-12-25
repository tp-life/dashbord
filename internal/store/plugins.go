package store

import (
	"sync"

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
