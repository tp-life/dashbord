package store

import (
	"sync"

	"github.com/tp-life/workbench/extensions/connectors"
)

/*
 * Dynamic external connectors (kernel github.com/tp-life/workbench/extensions/connectors).
 *
 * dynamic_connectors is the portable registration ("which tools I use and how to reach them"); it
 * takes part in the "connectors" sync module. dynamic_connector_local is this device's state
 * (enabled, trust confirmation, local address, service binding, cached manifest …) and is NEVER
 * synced: it is bound to this machine and its network. The SQL lives in the kernel
 * (connectors.SQLStore); the flagship keeps its own CREATE statements (schema fingerprint).
 */

var connectorsMu sync.Mutex

// Connectors returns the kernel connector store on this database (outbox through
// RecordSyncChange, not-found errors matching ErrNotFound).
func (s *Store) Connectors() *connectors.SQLStore {
	connectorsMu.Lock()
	defer connectorsMu.Unlock()
	if s.connectors == nil {
		cs := connectors.NewSQLStore(s.db, s.cipher, s.RecordSyncChange)
		cs.NotFound = ErrNotFound
		s.connectors = cs
	}
	return s.connectors
}

func (s *Store) migrateDynamicConnectors() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS dynamic_connectors (
	id                   TEXT PRIMARY KEY,
	name                 TEXT NOT NULL DEFAULT '',
	scope                TEXT NOT NULL DEFAULT 'shared',
	expected_manifest_id TEXT NOT NULL DEFAULT '',
	base_url             TEXT NOT NULL DEFAULT '',
	manifest_path        TEXT NOT NULL DEFAULT '/.well-known/dashbord-connector.json',
	auth_type            TEXT NOT NULL DEFAULT 'none',
	auth_settings_json   TEXT NOT NULL DEFAULT '{}',
	secrets_enc          TEXT NOT NULL DEFAULT '',
	granted_perms_json   TEXT NOT NULL DEFAULT '[]',
	granted_hosts_json   TEXT NOT NULL DEFAULT '[]',
	install_hints_json   TEXT NOT NULL DEFAULT '{}',
	created_at           DATETIME NOT NULL,
	updated_at           DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS dynamic_connector_local (
	connector_id         TEXT PRIMARY KEY,
	enabled              INTEGER NOT NULL DEFAULT 0,
	trusted              INTEGER NOT NULL DEFAULT 0,
	trusted_url          TEXT NOT NULL DEFAULT '',
	override_base_url    TEXT NOT NULL DEFAULT '',
	runtime_mode         TEXT NOT NULL DEFAULT 'external',
	service_ref_json     TEXT NOT NULL DEFAULT '',
	service_spec_json    TEXT NOT NULL DEFAULT '',
	dev_mode             INTEGER NOT NULL DEFAULT 0,
	cached_manifest_json TEXT NOT NULL DEFAULT '',
	manifest_etag        TEXT NOT NULL DEFAULT '',
	manifest_sig         TEXT NOT NULL DEFAULT '',
	ui_nonce             INTEGER NOT NULL DEFAULT 1,
	pending_perms_json   TEXT NOT NULL DEFAULT '[]',
	pending_hosts_json   TEXT NOT NULL DEFAULT '[]',
	manifest_fetched_at  DATETIME,
	updated_at           DATETIME NOT NULL
);`)
	if err != nil {
		return err
	}
	// Schema 28: managed connector columns (runtime_mode / install_source / source_repo /
	// installed_version on the registration, managed_json on this device's row), added by the
	// kernel store's idempotent migration so fresh and upgraded databases match.
	return s.Connectors().Migrate()
}
