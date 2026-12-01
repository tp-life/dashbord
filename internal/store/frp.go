package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// FrpServer is an frps on a managed host: installed by Dashbord (Managed) or an existing one
// that was adopted (its process and config stay under the user's control).
type FrpServer struct {
	ID            string `json:"id"`
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name,omitempty"` // filled by ListFrpServers
	Addr          string `json:"addr"`                // address frpc dials (public IP or domain)
	BindPort      int    `json:"bind_port"`
	SubdomainHost string `json:"subdomain_host"`
	VhostHTTPPort int    `json:"vhost_http_port"`
	AllowPorts    string `json:"allow_ports"`
	DashboardPort int    `json:"dashboard_port"` // 0 = no web API (adopted servers only)
	DashboardAddr string `json:"dashboard_addr"` // address the API listens on, as seen from the host
	DashboardUser string `json:"dashboard_user"`
	Version       string `json:"version"`
	Managed       bool   `json:"managed"`     // false = adopted: Dashbord never rewrites its config
	ConfigPath    string `json:"config_path"` // config file on the host
	Service       string `json:"service"`     // systemd:<unit> | docker:<container> | process
	// Options holds the full install / settings form (JSON) of a managed server, for the settings dialog.
	Options   string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	// Decrypted secrets, never serialized.
	Token            string `json:"-"`
	DashboardPass    string `json:"-"`
	HasToken         bool   `json:"has_token"`
	SecretUnreadable bool   `json:"secret_unreadable,omitempty"`
	External         bool   `json:"external"` // derived: not on a managed host (known only from an imported frpc config)
}

// FrpExternalPrefix marks the host_id of a server that is not on a managed host.
const FrpExternalPrefix = "external:"

// NewExternalFrpHostID returns a unique host_id for an external server record.
func NewExternalFrpHostID() string { return FrpExternalPrefix + uuid.NewString() }

// FrpClient is an frpc managed by Dashbord, on a managed host or (HostID == "") on this machine.
type FrpClient struct {
	ID        string `json:"id"`
	ServerID  string `json:"server_id"`
	HostID    string `json:"host_id"` // "" = local
	HostName  string `json:"host_name,omitempty"`
	Name      string `json:"name"` // frp "user", prefixes proxy names on the server
	AdminPort int    `json:"admin_port"`
	AdminUser string `json:"admin_user"`
	Version   string `json:"version"`
	// BinPath is an frpc already installed on this machine that Dashbord runs instead of
	// downloading its own ("" = Dashbord's copy). Local clients only.
	BinPath string `json:"bin_path"`
	// Extra is TOML kept verbatim from an imported config, appended to the generated frpc.toml.
	Extra string `json:"extra"`
	// Options holds the client form settings (JSON: transport, log, loginFailExit).
	Options   string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	AdminPass string    `json:"-"`
}

// IsLocal reports whether the client runs on the panel's own machine.
func (c *FrpClient) IsLocal() bool { return c.HostID == "" }

// FrpProxy is one tunnel of a client.
type FrpProxy struct {
	ID         string    `json:"id"`
	ClientID   string    `json:"client_id"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	LocalIP    string    `json:"local_ip"`
	LocalPort  int       `json:"local_port"`
	RemotePort int       `json:"remote_port"`
	Subdomain  string    `json:"subdomain"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`

	// P2P (stcp / xtcp): the provider side shares SecretKey with its visitors.
	SecretKey string `json:"secret_key,omitempty"`
	// Visitor side (Type "visitor"): TargetID is the stcp / xtcp tunnel it opens, BindPort the
	// local port on the visitor's machine (LocalIP is the bind address).
	TargetID string `json:"target_id,omitempty"`
	BindPort int    `json:"bind_port,omitempty"`
}

type frpProxySecrets struct {
	SecretKey string `json:"secret_key"`
}

type frpServerSecrets struct {
	Token         string `json:"token"`
	DashboardPass string `json:"dashboard_pass"`
}

type frpClientSecrets struct {
	AdminPass string `json:"admin_pass"`
}

// ErrFrpConflict is returned when a unique constraint (one server/client per host, proxy name,
// remote port or subdomain) would be violated.
var ErrFrpConflict = errors.New("frp: conflict")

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
	host_id TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	admin_port INTEGER NOT NULL DEFAULT 7400,
	admin_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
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
	} {
		if err := s.ensureColumn("frp_clients", c[0], c[1]); err != nil {
			return err
		}
	}
	for _, c := range [][2]string{
		{"secrets_enc", "TEXT NOT NULL DEFAULT ''"},
		{"target_id", "TEXT NOT NULL DEFAULT ''"},
		{"bind_port", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := s.ensureColumn("frp_proxies", c[0], c[1]); err != nil {
			return err
		}
	}
	return nil
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// ---------- servers ----------

const frpServerCols = `s.id, s.host_id, COALESCE(h.name, ''), s.addr, s.bind_port, s.subdomain_host, s.vhost_http_port, s.allow_ports,
	s.dashboard_port, s.dashboard_addr, s.dashboard_user, s.version, s.managed, s.config_path, s.service, s.options_json, s.secrets_enc, s.created_at`

func (s *Store) scanFrpServer(row interface{ Scan(...any) error }) (*FrpServer, error) {
	var v FrpServer
	var enc string
	var managed int
	if err := row.Scan(&v.ID, &v.HostID, &v.HostName, &v.Addr, &v.BindPort, &v.SubdomainHost, &v.VhostHTTPPort, &v.AllowPorts,
		&v.DashboardPort, &v.DashboardAddr, &v.DashboardUser, &v.Version, &managed, &v.ConfigPath, &v.Service, &v.Options, &enc, &v.CreatedAt); err != nil {
		return nil, err
	}
	v.Managed = managed == 1
	v.External = strings.HasPrefix(v.HostID, FrpExternalPrefix)
	var sec frpServerSecrets
	if !s.unmarshalProtectedJSONChecked(enc, &sec) {
		v.SecretUnreadable = true
	}
	v.Token, v.DashboardPass = sec.Token, sec.DashboardPass
	v.HasToken = v.Token != ""
	return &v, nil
}

// ListFrpServers returns every frps, oldest first.
func (s *Store) ListFrpServers() ([]*FrpServer, error) {
	rows, err := s.db.Query(`SELECT ` + frpServerCols + ` FROM frp_servers s LEFT JOIN hosts h ON h.id = s.host_id ORDER BY s.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FrpServer{}
	for rows.Next() {
		v, err := s.scanFrpServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetFrpServer returns one server by id.
func (s *Store) GetFrpServer(id string) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s LEFT JOIN hosts h ON h.id = s.host_id WHERE s.id = ?`, id))
}

// GetFrpServerByHost returns the server installed on a host, or sql.ErrNoRows.
func (s *Store) GetFrpServerByHost(hostID string) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s LEFT JOIN hosts h ON h.id = s.host_id WHERE s.host_id = ?`, hostID))
}

// UpsertFrpServer stores the server of v.HostID, replacing an earlier install on the same host
// (keeping its id so clients stay attached).
func (s *Store) UpsertFrpServer(v *FrpServer) error {
	enc, err := s.marshalEncryptedJSON(frpServerSecrets{Token: v.Token, DashboardPass: v.DashboardPass})
	if err != nil {
		return err
	}
	if old, err := s.GetFrpServerByHost(v.HostID); err == nil {
		v.ID, v.CreatedAt = old.ID, old.CreatedAt
	} else if errors.Is(err, sql.ErrNoRows) {
		v.ID, v.CreatedAt = uuid.NewString(), time.Now()
	} else {
		return err
	}
	if v.DashboardAddr == "" {
		v.DashboardAddr = "127.0.0.1"
	}
	managed := 0
	if v.Managed {
		managed = 1
	}
	_, err = s.db.Exec(`INSERT INTO frp_servers (id, host_id, addr, bind_port, subdomain_host, vhost_http_port, allow_ports, dashboard_port, dashboard_addr,
	dashboard_user, version, managed, config_path, service, options_json, secrets_enc, created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET addr=excluded.addr, bind_port=excluded.bind_port, subdomain_host=excluded.subdomain_host,
	vhost_http_port=excluded.vhost_http_port, allow_ports=excluded.allow_ports, dashboard_port=excluded.dashboard_port,
	dashboard_addr=excluded.dashboard_addr, dashboard_user=excluded.dashboard_user, version=excluded.version, managed=excluded.managed,
	config_path=excluded.config_path, service=excluded.service, options_json=excluded.options_json, secrets_enc=excluded.secrets_enc`,
		v.ID, v.HostID, v.Addr, v.BindPort, v.SubdomainHost, v.VhostHTTPPort, v.AllowPorts, v.DashboardPort, v.DashboardAddr,
		v.DashboardUser, v.Version, managed, v.ConfigPath, v.Service, v.Options, enc, v.CreatedAt)
	return err
}

// FindFrpServerByAddr returns the server clients reach at addr:port, or sql.ErrNoRows.
func (s *Store) FindFrpServerByAddr(addr string, port int) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s LEFT JOIN hosts h ON h.id = s.host_id
WHERE lower(s.addr) = lower(?) AND s.bind_port = ? ORDER BY s.created_at LIMIT 1`, addr, port))
}

// UpdateFrpServerAddr changes the address clients dial.
func (s *Store) UpdateFrpServerAddr(id, addr string) error {
	_, err := s.db.Exec(`UPDATE frp_servers SET addr = ? WHERE id = ?`, addr, id)
	return err
}

// DeleteFrpServer removes a server record (callers make sure no client uses it).
func (s *Store) DeleteFrpServer(id string) error {
	_, err := s.db.Exec(`DELETE FROM frp_servers WHERE id = ?`, id)
	return err
}

// ---------- clients ----------

const frpClientCols = `c.id, c.server_id, c.host_id, COALESCE(h.name, ''), c.name, c.admin_port, c.admin_user, c.version, c.bin_path, c.extra_toml, c.options_json, c.secrets_enc, c.created_at`

func (s *Store) scanFrpClient(row interface{ Scan(...any) error }) (*FrpClient, error) {
	var v FrpClient
	var enc string
	if err := row.Scan(&v.ID, &v.ServerID, &v.HostID, &v.HostName, &v.Name, &v.AdminPort, &v.AdminUser, &v.Version, &v.BinPath, &v.Extra, &v.Options, &enc, &v.CreatedAt); err != nil {
		return nil, err
	}
	var sec frpClientSecrets
	s.unmarshalProtectedJSON(enc, &sec)
	v.AdminPass = sec.AdminPass
	return &v, nil
}

// ListFrpClients returns every client, local first.
func (s *Store) ListFrpClients() ([]*FrpClient, error) {
	rows, err := s.db.Query(`SELECT ` + frpClientCols + ` FROM frp_clients c LEFT JOIN hosts h ON h.id = c.host_id ORDER BY c.host_id <> '', c.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FrpClient{}
	for rows.Next() {
		v, err := s.scanFrpClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetFrpClient returns one client by id.
func (s *Store) GetFrpClient(id string) (*FrpClient, error) {
	return s.scanFrpClient(s.db.QueryRow(`SELECT `+frpClientCols+` FROM frp_clients c LEFT JOIN hosts h ON h.id = c.host_id WHERE c.id = ?`, id))
}

// GetFrpClientByHost returns the client on a host ("" = local), or sql.ErrNoRows.
func (s *Store) GetFrpClientByHost(hostID string) (*FrpClient, error) {
	return s.scanFrpClient(s.db.QueryRow(`SELECT `+frpClientCols+` FROM frp_clients c LEFT JOIN hosts h ON h.id = c.host_id WHERE c.host_id = ?`, hostID))
}

// UpsertFrpClient stores the client of v.HostID, keeping the id (and tunnels) of an earlier install.
func (s *Store) UpsertFrpClient(v *FrpClient) error {
	enc, err := s.marshalEncryptedJSON(frpClientSecrets{AdminPass: v.AdminPass})
	if err != nil {
		return err
	}
	if old, err := s.GetFrpClientByHost(v.HostID); err == nil {
		v.ID, v.CreatedAt = old.ID, old.CreatedAt
	} else if errors.Is(err, sql.ErrNoRows) {
		v.ID, v.CreatedAt = uuid.NewString(), time.Now()
	} else {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO frp_clients (id, server_id, host_id, name, admin_port, admin_user, version, bin_path, extra_toml, options_json, secrets_enc, created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET server_id=excluded.server_id, name=excluded.name, admin_port=excluded.admin_port,
	admin_user=excluded.admin_user, version=excluded.version, bin_path=excluded.bin_path, extra_toml=excluded.extra_toml,
	options_json=excluded.options_json, secrets_enc=excluded.secrets_enc`,
		v.ID, v.ServerID, v.HostID, v.Name, v.AdminPort, v.AdminUser, v.Version, v.BinPath, v.Extra, v.Options, enc, v.CreatedAt)
	return err
}

// CountFrpClients returns how many clients use a server.
func (s *Store) CountFrpClients(serverID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM frp_clients WHERE server_id = ?`, serverID).Scan(&n)
	return n, err
}

// DeleteFrpClient removes a client and its tunnels.
func (s *Store) DeleteFrpClient(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM frp_proxies WHERE client_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM frp_clients WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- proxies ----------

const frpProxyCols = `id, client_id, name, type, local_ip, local_port, remote_port, subdomain, enabled, created_at, secrets_enc, target_id, bind_port`

func (s *Store) scanFrpProxy(row interface{ Scan(...any) error }) (*FrpProxy, error) {
	var p FrpProxy
	var en int
	var enc string
	if err := row.Scan(&p.ID, &p.ClientID, &p.Name, &p.Type, &p.LocalIP, &p.LocalPort, &p.RemotePort, &p.Subdomain, &en, &p.CreatedAt, &enc, &p.TargetID, &p.BindPort); err != nil {
		return nil, err
	}
	if enc != "" {
		var sec frpProxySecrets
		s.unmarshalProtectedJSON(enc, &sec)
		p.SecretKey = sec.SecretKey
	}
	p.Enabled = en == 1
	return &p, nil
}

// ListFrpProxies returns the tunnels of a client ("" = all clients).
func (s *Store) ListFrpProxies(clientID string) ([]*FrpProxy, error) {
	query := `SELECT ` + frpProxyCols + ` FROM frp_proxies`
	var args []any
	if clientID != "" {
		query += ` WHERE client_id = ?`
		args = append(args, clientID)
	}
	rows, err := s.db.Query(query+` ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FrpProxy{}
	for rows.Next() {
		p, err := s.scanFrpProxy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListFrpProxiesOfServer returns the tunnels of every client attached to a server.
func (s *Store) ListFrpProxiesOfServer(serverID string) ([]*FrpProxy, error) {
	rows, err := s.db.Query(`SELECT p.id, p.client_id, p.name, p.type, p.local_ip, p.local_port, p.remote_port, p.subdomain, p.enabled, p.created_at,
	p.secrets_enc, p.target_id, p.bind_port
FROM frp_proxies p JOIN frp_clients c ON c.id = p.client_id WHERE c.server_id = ? ORDER BY p.created_at`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FrpProxy{}
	for rows.Next() {
		p, err := s.scanFrpProxy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetFrpProxy returns one tunnel.
func (s *Store) GetFrpProxy(id string) (*FrpProxy, error) {
	return s.scanFrpProxy(s.db.QueryRow(`SELECT `+frpProxyCols+` FROM frp_proxies WHERE id = ?`, id))
}

// SaveFrpProxy inserts (empty ID) or updates a tunnel.
func (s *Store) SaveFrpProxy(p *FrpProxy) error {
	en := 0
	if p.Enabled {
		en = 1
	}
	var err error
	if p.ID == "" {
		p.ID, p.CreatedAt = uuid.NewString(), time.Now()
		return s.InsertFrpProxy(p)
	}
	enc, err := s.proxySecrets(p)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE frp_proxies SET name=?, type=?, local_ip=?, local_port=?, remote_port=?, subdomain=?, enabled=?, secrets_enc=?, target_id=?, bind_port=? WHERE id=?`,
		p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, en, enc, p.TargetID, p.BindPort, p.ID)
	if isUniqueErr(err) {
		return ErrFrpConflict
	}
	return err
}

// InsertFrpProxy inserts p with its own id (used to restore a deleted tunnel).
func (s *Store) InsertFrpProxy(p *FrpProxy) error {
	en := 0
	if p.Enabled {
		en = 1
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now()
	}
	enc, err := s.proxySecrets(p)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO frp_proxies (`+frpProxyCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.ClientID, p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, en, p.CreatedAt, enc, p.TargetID, p.BindPort)
	if isUniqueErr(err) {
		return ErrFrpConflict
	}
	return err
}

func (s *Store) proxySecrets(p *FrpProxy) (string, error) {
	if p.SecretKey == "" {
		return "", nil
	}
	return s.marshalEncryptedJSON(frpProxySecrets{SecretKey: p.SecretKey})
}

// ListFrpVisitorsOf returns the visitor tunnels that open the P2P tunnel targetID.
func (s *Store) ListFrpVisitorsOf(targetID string) ([]*FrpProxy, error) {
	rows, err := s.db.Query(`SELECT `+frpProxyCols+` FROM frp_proxies WHERE target_id = ? ORDER BY created_at`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FrpProxy{}
	for rows.Next() {
		p, err := s.scanFrpProxy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteFrpProxy removes a tunnel.
func (s *Store) DeleteFrpProxy(id string) error {
	_, err := s.db.Exec(`DELETE FROM frp_proxies WHERE id = ?`, id)
	return err
}
