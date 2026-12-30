package frp

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/frp/model"
	"dashbord/modules/hostkit/sealjson"
)

// SyncModFrp is the sync module ID of frp servers (internal/store/sync.go registers the toggle).
const SyncModFrp = "frp"

// 记录仅由本模块定义，安装和同步使用同一组字段。
type (
	FrpServer = model.FrpServer
	FrpClient = model.FrpClient
	FrpProxy  = model.FrpProxy
)

const FrpExternalPrefix = model.FrpExternalPrefix

// FrpServerSyncEntityID 接收 v（可空服务端配置），返回旧版自然键对应的同步标识，空值返回空串，无错误。
// 受管服务按主机归并，外部服务按归一化地址与端口归并，不能使用本机随机行标识。
func FrpServerSyncEntityID(v *FrpServer) string {
	if v == nil {
		return ""
	}
	if !v.External && !strings.HasPrefix(v.HostID, FrpExternalPrefix) && strings.TrimSpace(v.HostID) != "" {
		return wbstore.SyncDeterministicUUID5("frp-server-host", strings.TrimSpace(v.HostID))
	}
	return wbstore.SyncDeterministicUUID5("frp-server-ext", strings.ToLower(strings.TrimSpace(v.Addr)), strconv.Itoa(v.BindPort))
}

// NewExternalFrpHostID 无参数，返回仅用于区分外部来源的随机弱引用，无错误。
func NewExternalFrpHostID() string { return FrpExternalPrefix + uuid.NewString() }

type frpProxySecrets struct {
	SecretKey string `json:"secret_key,omitempty"`
	HTTPPass  string `json:"http_pass,omitempty"`
}

type frpServerSecrets struct {
	Token         string `json:"token"`
	DashboardPass string `json:"dashboard_pass"`
}

type frpClientSecrets struct {
	AdminPass string `json:"admin_pass"`
	ProxyURL  string `json:"proxy_url,omitempty"`
}

// ErrFrpConflict is returned when a unique constraint (one server/client per host, proxy name,
// remote port or subdomain) would be violated.
var ErrFrpConflict = errors.New("frp: conflict")

// Store is the frp module's data access over the host kernel store.
//
// Multi-device sync (AGENTS.md 1.1): frp_servers sync in the "frp" module (keyed by
// FrpServerSyncEntityID, secrets behind IncludeCredentials); frp_clients and frp_proxies are
// explicitly excluded (see model.FrpClient: tunnels would collide on shared frps servers).
type Store struct {
	wb     *wbstore.Store
	db     *sql.DB
	cipher *crypto.Cipher
	// HostName resolves a managed host's display name (deploy module); nil leaves names empty.
	HostName func(hostID string) string
}

// NewStore binds the frp store to the host kernel's *wbstore.Store.
func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb, db: wb.DB(), cipher: wb.Cipher()} }

// WB returns the kernel store (sync state for the adapter).
func (s *Store) WB() *wbstore.Store { return s.wb }

// Host names are filled after a query's rows are closed: the flagship database has a single
// connection, so a lookup while rows are open would wait forever.
func (s *Store) withServerHosts(list []*FrpServer, err error) ([]*FrpServer, error) {
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		v.HostName = s.hostName(v.HostID)
	}
	return list, nil
}

func (s *Store) withServerHost(v *FrpServer, err error) (*FrpServer, error) {
	if err != nil {
		return nil, err
	}
	v.HostName = s.hostName(v.HostID)
	return v, nil
}

func (s *Store) withClientHosts(list []*FrpClient, err error) ([]*FrpClient, error) {
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		v.HostName = s.hostName(v.HostID)
	}
	return list, nil
}

func (s *Store) withClientHost(v *FrpClient, err error) (*FrpClient, error) {
	if err != nil {
		return nil, err
	}
	v.HostName = s.hostName(v.HostID)
	return v, nil
}

func (s *Store) hostName(hostID string) string {
	if s.HostName == nil || hostID == "" || strings.HasPrefix(hostID, FrpExternalPrefix) {
		return ""
	}
	return s.HostName(hostID)
}

func (s *Store) recordSyncChange(mod, entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(mod, entityType, entityID, deleted)
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// ---------- servers ----------

const frpServerCols = `s.id, s.host_id, '', s.addr, s.bind_port, s.subdomain_host, s.vhost_http_port, s.allow_ports,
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
	if !sealjson.UnmarshalChecked(s.cipher, enc, &sec) {
		v.SecretUnreadable = true
	}
	v.Token, v.DashboardPass = sec.Token, sec.DashboardPass
	v.HasToken = v.Token != ""
	return &v, nil
}

// ListFrpServers returns every frps, oldest first.
func (s *Store) ListFrpServers() ([]*FrpServer, error) {
	return s.withServerHosts(s.queryListFrpServers())
}

func (s *Store) queryListFrpServers() ([]*FrpServer, error) {
	rows, err := s.db.Query(`SELECT ` + frpServerCols + ` FROM frp_servers s ORDER BY s.created_at`)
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
	return s.withServerHost(s.queryGetFrpServer(id))
}

func (s *Store) queryGetFrpServer(id string) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s WHERE s.id = ?`, id))
}

// GetFrpServerByHost returns the server installed on a host, or sql.ErrNoRows.
func (s *Store) GetFrpServerByHost(hostID string) (*FrpServer, error) {
	return s.withServerHost(s.queryGetFrpServerByHost(hostID))
}

func (s *Store) queryGetFrpServerByHost(hostID string) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s WHERE s.host_id = ?`, hostID))
}

// UpsertFrpServer stores the server of v.HostID, replacing an earlier install on the same host
// (keeping its id so clients stay attached).
func (s *Store) UpsertFrpServer(v *FrpServer) error {
	var prevSyncID string
	if old, err := s.GetFrpServerByHost(v.HostID); err == nil {
		prevSyncID = FrpServerSyncEntityID(old)
	}
	if err := s.upsertFrpServerRow(v); err != nil {
		return err
	}
	newSyncID := FrpServerSyncEntityID(v)
	if prevSyncID != "" && prevSyncID != newSyncID {
		s.recordSyncChange(SyncModFrp, "frp_server", prevSyncID, true)
	}
	if newSyncID != "" {
		s.recordSyncChange(SyncModFrp, "frp_server", newSyncID, false)
	}
	return nil
}

// SyncUpsertFrpServer applies a remote frp_server record without emitting to sync_outbox.
// It matches existing rows by HostID (for managed/adopted) or Addr:BindPort (for external) so
// existing local frp_clients stay attached to the same local server ID.
func (s *Store) SyncUpsertFrpServer(v *FrpServer) error {
	if strings.HasPrefix(v.HostID, FrpExternalPrefix) || v.External {
		if old, err := s.FindFrpServerByAddr(v.Addr, v.BindPort); err == nil && old.External {
			v.HostID = old.HostID
			v.ID, v.CreatedAt = old.ID, old.CreatedAt
		} else if !strings.HasPrefix(v.HostID, FrpExternalPrefix) {
			v.HostID = NewExternalFrpHostID()
		}
	}
	return s.upsertFrpServerRow(v)
}

func (s *Store) upsertFrpServerRow(v *FrpServer) error {
	enc, err := sealjson.Marshal(s.cipher, frpServerSecrets{Token: v.Token, DashboardPass: v.DashboardPass})
	if err != nil {
		return err
	}
	if old, err := s.GetFrpServerByHost(v.HostID); err == nil {
		v.ID, v.CreatedAt = old.ID, old.CreatedAt
	} else if errors.Is(err, sql.ErrNoRows) {
		if v.ID == "" {
			v.ID = uuid.NewString()
		}
		if v.CreatedAt.IsZero() {
			v.CreatedAt = time.Now().UTC()
		}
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
	if err == nil {
		v.External = strings.HasPrefix(v.HostID, FrpExternalPrefix)
		v.HasToken = v.Token != ""
	}
	return err
}

// FindFrpServerBySyncID finds a server matching its deterministic sync entity ID.
func (s *Store) FindFrpServerBySyncID(syncID string) (*FrpServer, error) {
	list, err := s.ListFrpServers()
	if err != nil {
		return nil, err
	}
	for _, srv := range list {
		if FrpServerSyncEntityID(srv) == syncID {
			return srv, nil
		}
	}
	return nil, sql.ErrNoRows
}

// FindFrpServerByAddr returns the server clients reach at addr:port, or sql.ErrNoRows.
func (s *Store) FindFrpServerByAddr(addr string, port int) (*FrpServer, error) {
	return s.scanFrpServer(s.db.QueryRow(`SELECT `+frpServerCols+` FROM frp_servers s
WHERE lower(s.addr) = lower(?) AND s.bind_port = ? ORDER BY s.created_at LIMIT 1`, addr, port))
}

// UpdateFrpServerAddr changes the address clients dial.
func (s *Store) UpdateFrpServerAddr(id, addr string) error {
	old, err := s.GetFrpServer(id)
	if err != nil {
		return err
	}
	oldSyncID := FrpServerSyncEntityID(old)
	if _, err := s.db.Exec(`UPDATE frp_servers SET addr = ? WHERE id = ?`, addr, id); err != nil {
		return err
	}
	old.Addr = addr
	newSyncID := FrpServerSyncEntityID(old)
	if oldSyncID != "" && oldSyncID != newSyncID {
		s.recordSyncChange(SyncModFrp, "frp_server", oldSyncID, true)
	}
	if newSyncID != "" {
		s.recordSyncChange(SyncModFrp, "frp_server", newSyncID, false)
	}
	return nil
}

// DeleteFrpServer 接收 id（本地记录标识），返回删除或引用冲突错误。重复删除不产生墓碑。
// 条件删除与取回自然键在同一条语句中完成，防止读写间隙误删已被客户端引用的配置。
func (s *Store) DeleteFrpServer(id string) error {
	var v FrpServer
	err := s.db.QueryRow(`DELETE FROM frp_servers WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM frp_clients WHERE server_id=frp_servers.id) RETURNING host_id,addr,bind_port`, id).Scan(&v.HostID, &v.Addr, &v.BindPort)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = s.queryGetFrpServer(id); errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return ErrFrpConflict
	}
	if err != nil {
		return err
	}
	s.recordSyncChange(SyncModFrp, "frp_server", FrpServerSyncEntityID(&v), true)
	return nil
}

// SyncDeleteFrpServerBySyncID 接收 syncID（自然键），返回是否已删除和数据库错误，远端合入禁止写入出站队列。
// 在原子删除时同时核对原地址、端口和引用，避免误删查找后被修改的实例或本机隧道依赖。
func (s *Store) SyncDeleteFrpServerBySyncID(syncID string) (bool, error) {
	srv, err := s.FindFrpServerBySyncID(syncID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`DELETE FROM frp_servers WHERE id=? AND host_id=? AND addr=? AND bind_port=? AND NOT EXISTS
 (SELECT 1 FROM frp_clients WHERE server_id=frp_servers.id)`, srv.ID, srv.HostID, srv.Addr, srv.BindPort)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteFrpByHost 接收 hostID（已删除的部署主机标识），返回数据库错误。空标识和外部地址不能代表受管主机。
// 客户端与隧道只在本机运行，先在同一事务清理，再检查其余主机对本服务的引用，防止自引用留下孤立记录。
func (s *Store) DeleteFrpByHost(hostID string) error {
	if strings.TrimSpace(hostID) == "" || strings.HasPrefix(hostID, FrpExternalPrefix) {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM frp_proxies WHERE client_id IN (SELECT id FROM frp_clients WHERE host_id=?)`, hostID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM frp_clients WHERE host_id=?`, hostID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.deleteUnusedServer(hostID)
}

// 客户端记录独立保存在本机。

const frpClientCols = `c.id, c.server_id, c.host_id, '', c.name, c.admin_port, c.admin_user, c.version, c.bin_path, c.extra_toml, c.options_json, c.instance_key, c.secrets_enc, c.created_at`

func (s *Store) scanFrpClient(row interface{ Scan(...any) error }) (*FrpClient, error) {
	var v FrpClient
	var enc string
	if err := row.Scan(&v.ID, &v.ServerID, &v.HostID, &v.HostName, &v.Name, &v.AdminPort, &v.AdminUser, &v.Version, &v.BinPath, &v.Extra, &v.Options, &v.InstanceKey, &enc, &v.CreatedAt); err != nil {
		return nil, err
	}
	var sec frpClientSecrets
	if !sealjson.UnmarshalChecked(s.cipher, enc, &sec) {
		v.SecretUnreadable = true
	}
	v.AdminPass, v.ProxyURL = sec.AdminPass, sec.ProxyURL
	return &v, nil
}

// ListFrpClients returns every client, local first.
func (s *Store) ListFrpClients() ([]*FrpClient, error) {
	return s.withClientHosts(s.queryListFrpClients())
}

func (s *Store) queryListFrpClients() ([]*FrpClient, error) {
	rows, err := s.db.Query(`SELECT ` + frpClientCols + ` FROM frp_clients c ORDER BY c.host_id <> '', c.created_at`)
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
	return s.withClientHost(s.queryGetFrpClient(id))
}

func (s *Store) queryGetFrpClient(id string) (*FrpClient, error) {
	return s.scanFrpClient(s.db.QueryRow(`SELECT `+frpClientCols+` FROM frp_clients c WHERE c.id = ?`, id))
}

// GetFrpClientByHost returns the primary client on a host ("" = local), or sql.ErrNoRows.
func (s *Store) GetFrpClientByHost(hostID string) (*FrpClient, error) {
	return s.withClientHost(s.queryGetFrpClientByHost(hostID))
}

func (s *Store) queryGetFrpClientByHost(hostID string) (*FrpClient, error) {
	return s.scanFrpClient(s.db.QueryRow(`SELECT `+frpClientCols+` FROM frp_clients c WHERE c.host_id = ? ORDER BY c.instance_key <> '', c.created_at LIMIT 1`, hostID))
}

// ListFrpClientsByHost returns all frpc instances on a host ("" = local).
func (s *Store) ListFrpClientsByHost(hostID string) ([]*FrpClient, error) {
	return s.withClientHosts(s.queryListFrpClientsByHost(hostID))
}

func (s *Store) queryListFrpClientsByHost(hostID string) ([]*FrpClient, error) {
	rows, err := s.db.Query(`SELECT `+frpClientCols+` FROM frp_clients c WHERE c.host_id = ? ORDER BY c.instance_key <> '', c.created_at`, hostID)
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

// UpsertFrpClient stores a client: when v.ID is set it updates that client; otherwise it updates
// an existing primary client (instance_key = v.InstanceKey) on v.HostID or creates a new one.
func (s *Store) UpsertFrpClient(v *FrpClient) error {
	enc, err := sealjson.Marshal(s.cipher, frpClientSecrets{AdminPass: v.AdminPass, ProxyURL: v.ProxyURL})
	if err != nil {
		return err
	}
	if v.ID != "" {
		if old, err := s.GetFrpClient(v.ID); err == nil {
			v.CreatedAt = old.CreatedAt
		} else if errors.Is(err, sql.ErrNoRows) {
			v.CreatedAt = time.Now().UTC()
		} else {
			return err
		}
	} else {
		row := s.db.QueryRow(`SELECT `+frpClientCols+` FROM frp_clients c WHERE c.host_id = ? AND c.instance_key = ? LIMIT 1`, v.HostID, v.InstanceKey)
		if old, err := s.scanFrpClient(row); err == nil {
			v.ID, v.CreatedAt = old.ID, old.CreatedAt
		} else if errors.Is(err, sql.ErrNoRows) {
			v.ID, v.CreatedAt = uuid.NewString(), time.Now().UTC()
		} else {
			return err
		}
	}
	_, err = s.db.Exec(`INSERT INTO frp_clients (id, server_id, host_id, name, admin_port, admin_user, version, bin_path, extra_toml, options_json, instance_key, secrets_enc, created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET server_id=excluded.server_id, name=excluded.name, admin_port=excluded.admin_port,
	admin_user=excluded.admin_user, version=excluded.version, bin_path=excluded.bin_path, extra_toml=excluded.extra_toml,
	options_json=excluded.options_json, instance_key=excluded.instance_key, secrets_enc=excluded.secrets_enc`,
		v.ID, v.ServerID, v.HostID, v.Name, v.AdminPort, v.AdminUser, v.Version, v.BinPath, v.Extra, v.Options, v.InstanceKey, enc, v.CreatedAt)
	if isUniqueErr(err) {
		return ErrFrpConflict
	}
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

const frpProxyCols = `id, client_id, name, type, local_ip, local_port, remote_port, subdomain, enabled, created_at, secrets_enc, target_id, bind_port, options_json, fallback_to`

// scanFrpProxy 接收 row（单行扫描接口），返回隧道或读取、编码错误。
// 版本由同一快照的密文和公开字段派生，无需再次查询或额外加锁，解密失败也不能丢弃原版本。
func (s *Store) scanFrpProxy(row interface{ Scan(...any) error }) (*FrpProxy, error) {
	var p FrpProxy
	var en int
	var enc string
	if err := row.Scan(&p.ID, &p.ClientID, &p.Name, &p.Type, &p.LocalIP, &p.LocalPort, &p.RemotePort, &p.Subdomain, &en, &p.CreatedAt, &enc, &p.TargetID, &p.BindPort, &p.Options, &p.FallbackTo); err != nil {
		return nil, err
	}
	p.Enabled = en == 1
	revision, err := proxyRevision(p, enc)
	if err != nil {
		return nil, err
	}
	p.Revision = revision
	if enc != "" {
		var sec frpProxySecrets
		if !sealjson.UnmarshalChecked(s.cipher, enc, &sec) {
			p.SecretUnreadable = true
		}
		p.SecretKey = sec.SecretKey
		p.HTTPPass = sec.HTTPPass
		p.HasHTTPPass = sec.HTTPPass != ""
	}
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
	p.secrets_enc, p.target_id, p.bind_port, p.options_json, p.fallback_to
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
	_, err = s.db.Exec(`UPDATE frp_proxies SET name=?, type=?, local_ip=?, local_port=?, remote_port=?, subdomain=?, enabled=?, secrets_enc=?, target_id=?, bind_port=?, options_json=?, fallback_to=? WHERE id=?`,
		p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, en, enc, p.TargetID, p.BindPort, p.Options, p.FallbackTo, p.ID)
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
	_, err = s.db.Exec(`INSERT INTO frp_proxies (`+frpProxyCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.ClientID, p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, en, p.CreatedAt, enc, p.TargetID, p.BindPort, p.Options, p.FallbackTo)
	if isUniqueErr(err) {
		return ErrFrpConflict
	}
	return err
}

func (s *Store) proxySecrets(p *FrpProxy) (string, error) {
	if p.SecretKey == "" && p.HTTPPass == "" {
		return "", nil
	}
	return sealjson.Marshal(s.cipher, frpProxySecrets{SecretKey: p.SecretKey, HTTPPass: p.HTTPPass})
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

// deleteUnusedServer 接收 hostID（远端主机标识），返回条件删除或读取错误。不存在和仍被引用时保留当前状态。
// SQLite 在同一条写语句内检查引用并删除，无需在访问外部能力期间持锁。仅成功删除后按原有自然键记录出站。
func (s *Store) deleteUnusedServer(hostID string) error {
	if strings.TrimSpace(hostID) == "" || strings.HasPrefix(hostID, FrpExternalPrefix) {
		return errors.New("需要受管主机标识")
	}
	var deleted FrpServer
	err := s.db.QueryRow(`DELETE FROM frp_servers WHERE host_id=? AND NOT EXISTS
 (SELECT 1 FROM frp_clients WHERE server_id=frp_servers.id) RETURNING host_id`, hostID).Scan(&deleted.HostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.recordSyncChange(SyncModFrp, "frp_server", FrpServerSyncEntityID(&deleted), true)
	return nil
}
