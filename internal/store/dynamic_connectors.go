package store

import (
	"encoding/json"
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

// Dynamic connector scopes.
const (
	ConnectorScopeShared    = connectors.ConnectorScopeShared
	ConnectorScopePerDevice = connectors.ConnectorScopePerDevice
)

type (
	DynamicConnector      = connectors.DynamicConnector
	DynamicConnectorLocal = connectors.DynamicConnectorLocal
	// DynamicConnectorManaged is this device's install of a managed connector (never synced).
	DynamicConnectorManaged = connectors.ManagedLocal
)

// DynamicConnectorSyncID is the sync entity ID of a connector registration (natural key).
func DynamicConnectorSyncID(id string) string { return connectors.DynamicConnectorSyncID(id) }

// NormStringSet trims, de-duplicates and sorts a string list (never nil).
func NormStringSet(in []string) []string { return connectors.NormStringSet(in) }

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

// ---------------------------------------------------------------- delegation

func (s *Store) ListDynamicConnectors() ([]DynamicConnector, error) {
	return s.Connectors().ListDynamicConnectors()
}
func (s *Store) GetDynamicConnector(id string) (*DynamicConnector, error) {
	return s.Connectors().GetDynamicConnector(id)
}
func (s *Store) SaveDynamicConnector(c DynamicConnector) (*DynamicConnector, error) {
	return s.Connectors().SaveDynamicConnector(c)
}
func (s *Store) SetDynamicConnectorGrants(id string, perms, hosts []string) (*DynamicConnector, error) {
	return s.Connectors().SetDynamicConnectorGrants(id, perms, hosts)
}
func (s *Store) SetDynamicConnectorInstallHints(id string, hints json.RawMessage) error {
	return s.Connectors().SetDynamicConnectorInstallHints(id, hints)
}
func (s *Store) DeleteDynamicConnector(id string) error {
	return s.Connectors().DeleteDynamicConnector(id)
}
func (s *Store) SyncUpsertDynamicConnector(c DynamicConnector, keepLocalSecrets bool) error {
	return s.Connectors().SyncUpsertDynamicConnector(c, keepLocalSecrets)
}
func (s *Store) SyncDeleteDynamicConnector(id string) error {
	return s.Connectors().SyncDeleteDynamicConnector(id)
}
func (s *Store) GetDynamicConnectorLocal(id string) (*DynamicConnectorLocal, error) {
	return s.Connectors().GetDynamicConnectorLocal(id)
}
func (s *Store) ListDynamicConnectorLocals() (map[string]DynamicConnectorLocal, error) {
	return s.Connectors().ListDynamicConnectorLocals()
}
func (s *Store) SaveDynamicConnectorLocal(l DynamicConnectorLocal) error {
	return s.Connectors().SaveDynamicConnectorLocal(l)
}
