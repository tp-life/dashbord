// 主机档案和绑定关系只由部署仓储写入。主机与凭据在不同通道合入，允许暂时缺少密钥。
package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (s *Store) validateJumpHost(hostID, jumpHostID string) error {
	jumpHostID = strings.TrimSpace(jumpHostID)
	if jumpHostID == "" {
		return nil
	}
	if hostID != "" && jumpHostID == hostID {
		return errors.New("跳板机不能选择机器自身")
	}
	visited := map[string]bool{}
	if hostID != "" {
		visited[hostID] = true
	}
	curr := jumpHostID
	for depth := 0; curr != ""; depth++ {
		if depth >= 5 {
			return errors.New("跳板机链路不能超过 5 级")
		}
		if visited[curr] {
			return errors.New("跳板机配置存在循环依赖，请检查链路")
		}
		visited[curr] = true
		var nextJump string
		err := s.db.QueryRow(`SELECT jump_host_id FROM hosts WHERE id=?`, curr).Scan(&nextJump)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("所选跳板机不存在")
			}
			return err
		}
		curr = strings.TrimSpace(nextJump)
	}
	return nil
}

// CreateHost 接收 in（HostInput，新主机资料），返回已保存的主机或校验、加密和持久化错误。
// 托管密钥从核对到单条 INSERT 期间禁止本机删除。其他认证方式不占用绑定锁，无需跨所有者事务。
func (s *Store) CreateHost(in HostInput) (*Host, error) {
    if in.AuthType=="managed_key"{
        s.hooks.ManagedKeyMu.Lock()
        defer s.hooks.ManagedKeyMu.Unlock()
        if err:=s.checkManagedBinding(nil,in);err!=nil{return nil,err}
    }
	now := time.Now().UTC()
	id := uuid.NewString()
	if in.Port <= 0 {
		in.Port = 22
	}
	if strings.TrimSpace(in.GroupName) == "" {
		in.GroupName = "默认分组"
	}
	if in.AuthType == "" {
		in.AuthType = "password"
	}
	jumpHostID := strings.TrimSpace(in.JumpHostID)
	if err := s.validateJumpHost(id, jumpHostID); err != nil {
		return nil, err
	}

	passEnc, err := s.cipher.Encrypt(in.Password)
	if err != nil {
		return nil, err
	}
	keyEnc, err := s.cipher.Encrypt(in.KeyContent)
	if err != nil {
		return nil, err
	}
	sudoEnc, err := s.cipher.Encrypt(in.SudoPassword)
	if err != nil {
		return nil, err
	}

	_, err = s.db.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), now, now)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.LocalKeyPath) != "" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.recordSyncChange(SyncModHosts, "host", id, false)
	return s.GetHost(id)
}

// UpdateHost 接收 id（主机标识）与 in（HostInput，编辑结果），返回保存后的主机或授权、校验、加密与写入错误。
// 读取旧值前获取绑定锁，避免另一条更新先解绑后删除密钥，本次仍按未改动的旧引用放行。主机资料单条更新。
func (s *Store) UpdateHost(id string, in HostInput) (*Host, error) {
    s.hooks.ManagedKeyMu.Lock()
    defer s.hooks.ManagedKeyMu.Unlock()
	if IsLocalHostID(id) {
		return nil, errors.New("本机为内置部署目标，不可修改")
	}
	existing, err := s.GetHost(id)
	if err != nil {
		return nil, err
	}
    if err:=s.checkManagedBinding(existing,in);err!=nil{return nil,err}
	if in.Port <= 0 {
		in.Port = 22
	}
	if strings.TrimSpace(in.GroupName) == "" {
		in.GroupName = "默认分组"
	}
	jumpHostID := strings.TrimSpace(in.JumpHostID)
	if err := s.validateJumpHost(id, jumpHostID); err != nil {
		return nil, err
	}

	// Keep existing secrets if incoming fields are blank
	password := existing.Password
	if in.Password != "" {
		password = in.Password
	} else if in.ClearPassword {
		password = ""
	}
	keyContent := existing.KeyContent
	if in.KeyContent != "" {
		keyContent = in.KeyContent
	}
	sudoPassword := existing.SudoPassword
	if in.SudoPassword != "" {
		sudoPassword = in.SudoPassword
	} else if in.ClearSudoPassword {
		sudoPassword = ""
	}

	passEnc, err := s.cipher.Encrypt(password)
	if err != nil {
		return nil, err
	}
	keyEnc, err := s.cipher.Encrypt(keyContent)
	if err != nil {
		return nil, err
	}
	sudoEnc, err := s.cipher.Encrypt(sudoPassword)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	hostKeyFP := existing.HostKeyFP
	if strings.TrimSpace(in.Host) != existing.Host || in.Port != existing.Port {
		hostKeyFP = ""
	}
	_, err = s.db.Exec(`
		UPDATE hosts SET
			name=?, group_name=?, host=?, port=?, username=?, auth_type=?,
			password_enc=?, key_path=?, ssh_key_id=?, key_content_enc=?, sudo_password_enc=?, use_ssh_pass_for_sudo=?,
			jump_host_id=?, via_proxy=?, host_key_fp=?, updated_at=?
		WHERE id=?
	`, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), hostKeyFP, now, id)
	if err != nil {
		return nil, err
	}
	if in.AuthType == "key_file" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.recordSyncChange(SyncModHosts, "host", id, false)
	return s.GetHost(id)
}

func (s *Store) UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools InstalledTools, status, lastErr string) (*Host, error) {
	existing, err := s.GetHost(id)
	if err != nil {
		return nil, err
	}
	prevBoot := existing.PreviousBootTime
	rebooted := existing.RebootedRecently
	if bootTime != "" {
		if existing.LastBootTime != "" && existing.LastBootTime != bootTime {
			prevBoot = existing.LastBootTime
			rebooted = true
		} else if existing.LastBootTime == "" {
			prevBoot = bootTime
		}
	}

	toolsJSON, _ := json.Marshal(tools)
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		UPDATE hosts SET
			os_info=?, arch=?, last_boot_time=?, previous_boot_time=?, rebooted_recently=?, uptime_text=?,
			cpu_usage=?, mem_usage=?, disk_usage=?, installed_tools_json=?, status=?, last_error=?,
			last_checked_at=?, updated_at=?
		WHERE id=?
	`, osInfo, arch, bootTime, prevBoot, boolToInt(rebooted), uptimeText,
		cpu, mem, disk, string(toolsJSON), status, lastErr, now, now, id)
	if err != nil {
		return nil, err
	}
	return s.GetHost(id)
}

// SetHostOSFamily records the OS family detected by the last successful probe (see Host.OSFamily).
func (s *Store) SetHostOSFamily(id, family string) error {
	_, err := s.db.Exec(`UPDATE hosts SET os_family=? WHERE id=?`, strings.TrimSpace(family), id)
	return err
}

// SetHostTailscaleIPs records the host's own Tailscale addresses (from a probe or a tailnet join);
// they link the host to its Tailscale node even when it is managed through another address.
func (s *Store) SetHostTailscaleIPs(id string, ips []string) error {
	_, err := s.db.Exec(`UPDATE hosts SET tailscale_ips=? WHERE id=?`, strings.Join(ips, " "), id)
	return err
}

// SaveHostProbeComponents 接收 id（主机标识）、c（新状态）与 complete（穿透是否完整返回）。
// 返回实际落库状态或编解码、写入错误。巡检是本机运行缓存，不更新同步时间戳，也不写出站队列。
func (s *Store) SaveHostProbeComponents(id string, c HostComponents, complete bool) (HostComponents, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return HostComponents{}, err
	}
	// 失败时只替换通用组件，避免以巡检开始时的快照覆盖并发成功的穿透巡检。
	// 单条更新在 SQLite 写锁内合并并返回最终值，不需额外读事务。旧库空串按空对象处理。
	query := `UPDATE hosts SET components_json=?1 WHERE id=?2 RETURNING components_json`
	if !complete {
		query = `UPDATE hosts SET components_json=json_set(
 CASE WHEN json_valid(components_json) THEN CASE WHEN json_type(components_json)='object' THEN components_json ELSE '{}' END ELSE '{}' END,
 '$.headscale',json_extract(?1,'$.headscale'),
 '$.tailscale',json_extract(?1,'$.tailscale'),
 '$.proxynode',json_extract(?1,'$.proxynode'))
 WHERE id=?2 RETURNING components_json`
	}
	var saved []byte
	if err := s.db.QueryRow(query, string(raw), id).Scan(&saved); err != nil {
		return HostComponents{}, err
	}
	var result HostComponents
	if err := json.Unmarshal(saved, &result); err != nil {
		return HostComponents{}, err
	}
	return result, nil
}

// SetHostAddress changes only the SSH address of a host (e.g. switching it to its Tailscale IP).
func (s *Store) SetHostAddress(id, addr string) error {
	if IsLocalHostID(id) {
		return errors.New("本机为内置部署目标，不可修改")
	}
	_, err := s.db.Exec(`UPDATE hosts SET host=?, updated_at=? WHERE id=?`, strings.TrimSpace(addr), time.Now().UTC(), id)
	if err == nil {
		s.recordSyncChange(SyncModHosts, "host", id, false)
	}
	return err
}

func (s *Store) AckHostReboot(id string) error {
	if IsLocalHostID(id) {
		return nil
	}
	_, err := s.db.Exec(`UPDATE hosts SET rebooted_recently=0, previous_boot_time=last_boot_time, updated_at=? WHERE id=?`, time.Now().UTC(), id)
	return err
}

func (s *Store) SetHostKeyFP(id, fp string) error {
	if IsLocalHostID(id) {
		return nil
	}
	_, err := s.db.Exec(`UPDATE hosts SET host_key_fp=?, updated_at=? WHERE id=?`, strings.TrimSpace(fp), time.Now().UTC(), id)
	if err == nil {
		s.recordSyncChange(SyncModHosts, "host", id, false)
	}
	return err
}

func (s *Store) ResetHostKeyFP(id string) (*Host, error) {
	if _, err := s.GetHost(id); err != nil {
		return nil, err
	}
	if err := s.SetHostKeyFP(id, ""); err != nil {
		return nil, err
	}
	return s.GetHost(id)
}

func (s *Store) DeleteHost(id string) error {
	if IsLocalHostID(id) {
		return errors.New("本机为内置部署目标，不可删除")
	}
	// Prevent silently breaking hosts that use this host as a jump bastion
	rows, err := s.db.Query(`SELECT name FROM hosts WHERE jump_host_id=?`, id)
	if err == nil {
		var dependents []string
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				dependents = append(dependents, n)
			}
		}
		_ = rows.Close()
		if len(dependents) > 0 {
			return fmt.Errorf("无法删除：以下机器正通过该机作为跳板机连接（%s），请先修改它们的跳板机设置", strings.Join(dependents, "、"))
		}
	}

	var depIDs []string
	if dRows, dErr := s.db.Query(`SELECT id FROM deployments WHERE host_id=?`, id); dErr == nil {
		for dRows.Next() {
			var did string
			if dRows.Scan(&did) == nil {
				depIDs = append(depIDs, did)
			}
		}
		_ = dRows.Close()
	}

	res, err := s.db.Exec(`DELETE FROM hosts WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`DELETE FROM deployments WHERE host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, id)
	s.onHostDeleted(id)
	s.recordSyncChange(SyncModHosts, "host", id, true)
	for _, did := range depIDs {
		s.recordSyncChange(SyncModProjects, "deployment", did, true)
	}
	return nil
}

// HostSyncRow holds only static, portable host configuration (runtime probes are strictly excluded).
type HostSyncRow struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	GroupName         string    `json:"group_name"`
	Host              string    `json:"host"`
	Port              int       `json:"port"`
	Username          string    `json:"username"`
	AuthType          string    `json:"auth_type"`
	KeyPath           string    `json:"key_path"`
	SSHKeyID          string    `json:"ssh_key_id"`
	UseSSHPassForSudo bool      `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string    `json:"jump_host_id"`
	ViaProxy          bool      `json:"via_proxy"`
	HostKeyFP         string    `json:"host_key_fp"`
	Password          string    `json:"password,omitempty"`
	KeyContent        string    `json:"key_content,omitempty"`
	SudoPassword      string    `json:"sudo_password,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// SyncUpsertHost 接收 r（HostSyncRow，远端主机）和 includeSecrets（是否接收凭据），返回加密或写入错误。
// 与本机绑定操作串行，但远端不强制解析密钥。单条合入保留本机探活与路径，不重复登记出站。
func (s *Store) SyncUpsertHost(r HostSyncRow, includeSecrets bool) error {
    s.hooks.ManagedKeyMu.Lock()
    defer s.hooks.ManagedKeyMu.Unlock()
	existing, _ := s.getHostShallow(r.ID)
	password := ""
	keyContent := ""
	sudoPassword := ""
	if includeSecrets {
		password, keyContent, sudoPassword = r.Password, r.KeyContent, r.SudoPassword
	} else if existing != nil {
		password, keyContent, sudoPassword = existing.Password, existing.KeyContent, existing.SudoPassword
	}
	passEnc, err := s.cipher.Encrypt(password)
	if err != nil {
		return err
	}
	keyEnc, err := s.cipher.Encrypt(keyContent)
	if err != nil {
		return err
	}
	sudoEnc, err := s.cipher.Encrypt(sudoPassword)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.Port <= 0 {
		r.Port = 22
	}
	if r.GroupName == "" {
		r.GroupName = "默认分组"
	}
	if r.AuthType == "" {
		r.AuthType = "password"
	}
	_, err = s.db.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, host_key_fp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, group_name=excluded.group_name, host=excluded.host, port=excluded.port,
			username=excluded.username, auth_type=excluded.auth_type,
			password_enc=excluded.password_enc, key_path=excluded.key_path, ssh_key_id=excluded.ssh_key_id,
			key_content_enc=excluded.key_content_enc, sudo_password_enc=excluded.sudo_password_enc,
			use_ssh_pass_for_sudo=excluded.use_ssh_pass_for_sudo, jump_host_id=excluded.jump_host_id,
			via_proxy=excluded.via_proxy, host_key_fp=excluded.host_key_fp, updated_at=excluded.updated_at
	`, r.ID, r.Name, r.GroupName, r.Host, r.Port, r.Username, r.AuthType,
		passEnc, r.KeyPath, r.SSHKeyID, keyEnc, sudoEnc, boolToInt(r.UseSSHPassForSudo),
		r.JumpHostID, boolToInt(r.ViaProxy), r.HostKeyFP, r.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteHost deletes a host from sync without emitting to outbox.
func (s *Store) SyncDeleteHost(id string) error {
	_, _ = s.db.Exec(`UPDATE hosts SET jump_host_id='' WHERE jump_host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM deployments WHERE host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM hosts WHERE id=?`, id)
	return err
}

const hostSelectSQL = `
	SELECT h.id, h.name, h.group_name, h.host, h.port, h.username, h.auth_type,
		h.password_enc, h.key_path, h.ssh_key_id, COALESCE(ho.local_key_path, ''),
		h.key_content_enc, h.sudo_password_enc, h.use_ssh_pass_for_sudo,
		h.jump_host_id, COALESCE(j.name, ''), h.host_key_fp, h.via_proxy,
		h.os_info, h.os_family, h.arch, h.last_boot_time, h.previous_boot_time, h.rebooted_recently, h.uptime_text,
		h.cpu_usage, h.mem_usage, h.disk_usage, h.installed_tools_json, h.components_json, h.tailscale_ips, h.status, h.last_error,
		h.last_checked_at, h.created_at, h.updated_at
	FROM hosts h
	LEFT JOIN hosts j ON j.id = h.jump_host_id
	LEFT JOIN host_local_overrides ho ON ho.host_id = h.id
`

func (s *Store) getHostShallow(id string) (*Host, error) {
	row := s.db.QueryRow(hostSelectSQL+` WHERE h.id=?`, id)
	h, err := s.scanHost(row)
	if err != nil {
		return nil, err
	}
	s.resolveManagedKey(h)
	return h, nil
}

func (s *Store) GetHost(id string) (*Host, error) {
	if IsLocalHostID(id) {
		return s.localHost(), nil
	}
	h, err := s.getHostShallow(id)
	if err != nil {
		return nil, err
	}
	if h.JumpHostID != "" {
		// Resolve full jump chain outermost-first: [bastion1, bastion2, ...]
		visited := map[string]bool{h.ID: true}
		var rev []*Host
		currID := h.JumpHostID
		for depth := 0; currID != "" && depth < 5; depth++ {
			if visited[currID] {
				break
			}
			visited[currID] = true
			hop, hopErr := s.getHostShallow(currID)
			if hopErr != nil {
				break
			}
			rev = append(rev, hop)
			currID = hop.JumpHostID
		}
		for i := len(rev) - 1; i >= 0; i-- {
			h.JumpChain = append(h.JumpChain, rev[i])
		}
	}
	return h, nil
}

func (s *Store) ListHosts() ([]Host, error) {
	rows, err := s.db.Query(hostSelectSQL + ` ORDER BY h.group_name ASC, h.name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hosts := make([]Host, 0)
	byID := make(map[string]*Host)
	for rows.Next() {
		h, err := s.scanHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, *h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	for i := range hosts {
		s.resolveManagedKey(&hosts[i])
	}
	for i := range hosts {
		byID[hosts[i].ID] = &hosts[i]
	}
	for i := range hosts {
		if hosts[i].JumpHostID == "" {
			continue
		}
		visited := map[string]bool{hosts[i].ID: true}
		var rev []*Host
		currID := hosts[i].JumpHostID
		for depth := 0; currID != "" && depth < 5; depth++ {
			if visited[currID] {
				break
			}
			visited[currID] = true
			hop, ok := byID[currID]
			if !ok {
				break
			}
			hopCopy := *hop
			hopCopy.JumpChain = nil
			rev = append(rev, &hopCopy)
			currID = hop.JumpHostID
		}
		for j := len(rev) - 1; j >= 0; j-- {
			hosts[i].JumpChain = append(hosts[i].JumpChain, rev[j])
		}
	}
	return hosts, nil
}

func (s *Store) scanHost(sc scanner) (*Host, error) {
	var h Host
	var passEnc, keyEnc, sudoEnc, toolsJSON, componentsJSON string
	var useSSHPass, rebooted, viaProxy int
	var lastChecked sql.NullTime
	var tsIPs string

	err := sc.Scan(
		&h.ID, &h.Name, &h.GroupName, &h.Host, &h.Port, &h.Username, &h.AuthType,
		&passEnc, &h.KeyPath, &h.SSHKeyID, &h.LocalKeyPath,
		&keyEnc, &sudoEnc, &useSSHPass,
		&h.JumpHostID, &h.JumpHostName, &h.HostKeyFP, &viaProxy,
		&h.OSInfo, &h.OSFamily, &h.Arch, &h.LastBootTime, &h.PreviousBootTime, &rebooted, &h.UptimeText,
		&h.CPUUsage, &h.MemUsage, &h.DiskUsage, &toolsJSON, &componentsJSON, &tsIPs, &h.Status, &h.LastError,
		&lastChecked, &h.CreatedAt, &h.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	hostID := h.ID
	h.SaveHostKeyFP = func(fp string) error {
		return s.SetHostKeyFP(hostID, fp)
	}

	h.UseSSHPassForSudo = useSSHPass == 1
	h.ViaProxy = viaProxy == 1
	h.RebootedRecently = rebooted == 1
	if lastChecked.Valid {
		t := lastChecked.Time
		h.LastCheckedAt = &t
	}
	_ = json.Unmarshal([]byte(toolsJSON), &h.InstalledTools)
	h.TailscaleIPs = strings.Fields(tsIPs)
	trimmedComp := strings.TrimSpace(componentsJSON)
	if trimmedComp != "" && trimmedComp != "{}" {
		_ = json.Unmarshal([]byte(trimmedComp), &h.Components)
	} else if h.InstalledTools.Tailscale || len(h.TailscaleIPs) > 0 {
		// Backward compatibility for rows probed before components_json existed.
		h.Components.Tailscale.Installed = true
		h.Components.Tailscale.Running = len(h.TailscaleIPs) > 0
		if len(h.TailscaleIPs) > 0 {
			h.Components.Tailscale.Summary = h.TailscaleIPs[0]
		}
	}

	if passEnc != "" {
		h.HasPassword = true
		h.Password, _ = s.cipher.Decrypt(passEnc)
	}
	if keyEnc != "" {
		h.HasKeyContent = true
		h.KeyContent, _ = s.cipher.Decrypt(keyEnc)
	}
	if sudoEnc != "" {
		h.HasSudoPassword = true
		h.SudoPassword, _ = s.cipher.Decrypt(sudoEnc)
	}
	if h.AuthType == "key_file" {
		eff := h.LocalKeyPath
		if eff == "" {
			eff = h.KeyPath
		}
		if eff != "" && !checkLocalKeyFileExists(eff) {
			h.KeyFileMissing = true
		}
	}
	return &h, nil
}

// ---------- Projects (delegated to modules/projects via projects_compat.go) ----------

// ---------- Artifacts ----------

// SetHostLocalKeyPath sets or clears a machine-local key_file path override (NEVER synced!).
func (s *Store) SetHostLocalKeyPath(hostID, localPath string) error {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		_, err := s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, hostID)
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO host_local_overrides (host_id, local_key_path, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(host_id) DO UPDATE SET local_key_path=excluded.local_key_path, updated_at=excluded.updated_at
	`, hostID, localPath, time.Now().UTC())
	return err
}

// GetHostLocalKeyPath returns the local override key_file path for hostID, or "".
func (s *Store) GetHostLocalKeyPath(hostID string) string {
	var p string
	_ = s.db.QueryRow(`SELECT local_key_path FROM host_local_overrides WHERE host_id=?`, hostID).Scan(&p)
	return p
}

// checkLocalKeyFileExists checks whether a key_file path (supporting ~/) exists on disk on this machine.
func checkLocalKeyFileExists(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	_, err := os.Stat(p)
	return err == nil
}
