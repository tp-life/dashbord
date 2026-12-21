package store

import (
	"strings"

	modfrp "github.com/tp-life/dashbord/modules/frp"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
)

// frp records are owned by modules/frp; the flagship keeps the legacy DDL below (schema
// fingerprint) and thin forwarders used by deploy and the sync engine.
type (
	FrpServer = hostmodel.FrpServer
	FrpClient = hostmodel.FrpClient
	FrpProxy  = hostmodel.FrpProxy
)

const FrpExternalPrefix = hostmodel.FrpExternalPrefix

var ErrFrpConflict = modfrp.ErrFrpConflict

// FrpServerSyncEntityID returns the deterministic sync entity ID for an FrpServer.
func FrpServerSyncEntityID(v *FrpServer) string { return hostmodel.FrpServerSyncEntityID(v) }

// NewExternalFrpHostID returns a unique host_id for an external server record.
func NewExternalFrpHostID() string { return hostmodel.NewExternalFrpHostID() }

// FrpStore returns the frp module store bound to this database (host names from the hosts table).
func (s *Store) FrpStore() *modfrp.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("FrpStore: " + err.Error())
	}
	fs := modfrp.NewStore(wb)
	fs.HostName = func(hostID string) string {
		var name string
		_ = s.db.QueryRow(`SELECT name FROM hosts WHERE id = ?`, hostID).Scan(&name)
		return name
	}
	return fs
}

func (s *Store) migrateFrp() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS frp_servers (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL UNIQUE,
	addr TEXT NOT NULL,
	bind_port INTEGER NOT NULL,
	subdomain_host TEXT NOT NULL DEFAULT '',
	vhost_http_port INTEGER NOT NULL DEFAULT 8080,
	allow_ports TEXT NOT NULL DEFAULT '',
	dashboard_port INTEGER NOT NULL DEFAULT 7500,
	dashboard_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS frp_clients (
	id TEXT PRIMARY KEY,
	server_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	name TEXT NOT NULL,
	admin_port INTEGER NOT NULL DEFAULT 7400,
	admin_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	UNIQUE(host_id, server_id, name)
);
CREATE TABLE IF NOT EXISTS frp_proxies (
	id TEXT PRIMARY KEY,
	client_id TEXT NOT NULL,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	local_ip TEXT NOT NULL,
	local_port INTEGER NOT NULL,
	remote_port INTEGER NOT NULL DEFAULT 0,
	subdomain TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	UNIQUE(client_id, name)
);
CREATE INDEX IF NOT EXISTS idx_frp_proxies_client ON frp_proxies(client_id);
`)
	if err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"managed", "INTEGER NOT NULL DEFAULT 1"},
		{"dashboard_addr", "TEXT NOT NULL DEFAULT '127.0.0.1'"},
		{"config_path", "TEXT NOT NULL DEFAULT '/etc/frp/frps.toml'"},
		{"service", "TEXT NOT NULL DEFAULT 'systemd:frps.service'"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_servers", c[0], c[1]); err != nil {
			return err
		}
	}
	for _, c := range [][2]string{
		{"bin_path", "TEXT NOT NULL DEFAULT ''"},
		{"extra_toml", "TEXT NOT NULL DEFAULT ''"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
		{"instance_key", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_clients", c[0], c[1]); err != nil {
			return err
		}
	}
	// Migrate legacy single-client-per-host constraint (host_id UNIQUE) to multi-client per host.
	if err := s.migrateFrpClientsMultiHost(); err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"secrets_enc", "TEXT NOT NULL DEFAULT ''"},
		{"target_id", "TEXT NOT NULL DEFAULT ''"},
		{"bind_port", "INTEGER NOT NULL DEFAULT 0"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
		{"fallback_to", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_proxies", c[0], c[1]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateFrpClientsMultiHost() error {
	var ddl string
	if err := s.db.QueryRow(`SELECT COALESCE(sql, '') FROM sqlite_master WHERE type='table' AND name='frp_clients'`).Scan(&ddl); err != nil {
		return err
	}
	if !strings.Contains(ddl, "host_id TEXT NOT NULL UNIQUE") {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`CREATE TABLE frp_clients_new (
			id TEXT PRIMARY KEY,
			server_id TEXT NOT NULL,
			host_id TEXT NOT NULL,
			name TEXT NOT NULL,
			admin_port INTEGER NOT NULL DEFAULT 7400,
			admin_user TEXT NOT NULL DEFAULT 'admin',
			version TEXT NOT NULL DEFAULT '',
			secrets_enc TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			bin_path TEXT NOT NULL DEFAULT '',
			extra_toml TEXT NOT NULL DEFAULT '',
			options_json TEXT NOT NULL DEFAULT '',
			instance_key TEXT NOT NULL DEFAULT '',
			UNIQUE(host_id, server_id, name)
		)`,
		`INSERT INTO frp_clients_new (id, server_id, host_id, name, admin_port, admin_user, version, secrets_enc, created_at, bin_path, extra_toml, options_json, instance_key)
		 SELECT id, server_id, host_id, name, admin_port, admin_user, version, secrets_enc, created_at, bin_path, extra_toml, options_json, instance_key FROM frp_clients`,
		`DROP TABLE frp_clients`,
		`ALTER TABLE frp_clients_new RENAME TO frp_clients`,
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func (s *Store) ListFrpServers() ([]*FrpServer, error) { return s.FrpStore().ListFrpServers() }

func (s *Store) GetFrpServer(id string) (*FrpServer, error) { return s.FrpStore().GetFrpServer(id) }

func (s *Store) GetFrpServerByHost(hostID string) (*FrpServer, error) {
	return s.FrpStore().GetFrpServerByHost(hostID)
}

func (s *Store) UpsertFrpServer(v *FrpServer) error { return s.FrpStore().UpsertFrpServer(v) }

func (s *Store) SyncUpsertFrpServer(v *FrpServer) error { return s.FrpStore().SyncUpsertFrpServer(v) }

func (s *Store) FindFrpServerBySyncID(syncID string) (*FrpServer, error) {
	return s.FrpStore().FindFrpServerBySyncID(syncID)
}

func (s *Store) FindFrpServerByAddr(addr string, port int) (*FrpServer, error) {
	return s.FrpStore().FindFrpServerByAddr(addr, port)
}

func (s *Store) UpdateFrpServerAddr(id, addr string) error {
	return s.FrpStore().UpdateFrpServerAddr(id, addr)
}

func (s *Store) DeleteFrpServer(id string) error { return s.FrpStore().DeleteFrpServer(id) }

func (s *Store) SyncDeleteFrpServerBySyncID(syncID string) (bool, error) {
	return s.FrpStore().SyncDeleteFrpServerBySyncID(syncID)
}

func (s *Store) DeleteFrpByHost(hostID string) { s.FrpStore().DeleteFrpByHost(hostID) }

func (s *Store) ListFrpClients() ([]*FrpClient, error) { return s.FrpStore().ListFrpClients() }

func (s *Store) GetFrpClient(id string) (*FrpClient, error) { return s.FrpStore().GetFrpClient(id) }

func (s *Store) GetFrpClientByHost(hostID string) (*FrpClient, error) {
	return s.FrpStore().GetFrpClientByHost(hostID)
}

func (s *Store) ListFrpClientsByHost(hostID string) ([]*FrpClient, error) {
	return s.FrpStore().ListFrpClientsByHost(hostID)
}

func (s *Store) UpsertFrpClient(v *FrpClient) error { return s.FrpStore().UpsertFrpClient(v) }

func (s *Store) CountFrpClients(serverID string) (int, error) {
	return s.FrpStore().CountFrpClients(serverID)
}

func (s *Store) DeleteFrpClient(id string) error { return s.FrpStore().DeleteFrpClient(id) }

func (s *Store) ListFrpProxies(clientID string) ([]*FrpProxy, error) {
	return s.FrpStore().ListFrpProxies(clientID)
}

func (s *Store) ListFrpProxiesOfServer(serverID string) ([]*FrpProxy, error) {
	return s.FrpStore().ListFrpProxiesOfServer(serverID)
}

func (s *Store) GetFrpProxy(id string) (*FrpProxy, error) { return s.FrpStore().GetFrpProxy(id) }

func (s *Store) SaveFrpProxy(p *FrpProxy) error { return s.FrpStore().SaveFrpProxy(p) }

func (s *Store) InsertFrpProxy(p *FrpProxy) error { return s.FrpStore().InsertFrpProxy(p) }

func (s *Store) ListFrpVisitorsOf(targetID string) ([]*FrpProxy, error) {
	return s.FrpStore().ListFrpVisitorsOf(targetID)
}

func (s *Store) DeleteFrpProxy(id string) error { return s.FrpStore().DeleteFrpProxy(id) }
