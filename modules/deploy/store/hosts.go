// 主机档案和绑定关系只由部署仓储写入。主机与凭据在不同通道合入，允许暂时缺少密钥。
package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/records"
)

// validateJumpHost 接收 hostID 与 jumpHostID（当前机器和跳板机标识），返回循环、缺失、深度或查询错误。
// 只读链路校验不持有事务，写入时再次核对直接引用，实际建立会话前仍需完整解析链路。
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
	if in.AuthType == "managed_key" {
		s.hooks.ManagedKeyMu.Lock()
		defer s.hooks.ManagedKeyMu.Unlock()
		if err := s.checkManagedBinding(nil, in); err != nil {
			return nil, err
		}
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
	// 托管认证只能通过标识解析。表单遗留的内联内容不能成为绕过密钥撤销的备用凭据。
	if in.AuthType == "managed_key" {
		in.KeyContent = ""
	}
	keyEnc, err := s.cipher.Encrypt(in.KeyContent)
	if err != nil {
		return nil, err
	}
	sudoEnc, err := s.cipher.Encrypt(in.SudoPassword)
	if err != nil {
		return nil, err
	}

	// 与主机删除在 SQLite 写入点互斥。若跳板刚被删除，本语句不会插入带失效目标的新机器。
	result, err := s.db.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, created_at, updated_at
		) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
          WHERE ?='' OR EXISTS(SELECT 1 FROM hosts WHERE id=?)
	`, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), now, now, jumpHostID, jumpHostID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errors.New("跳板机已不可用，请重新选择")
	}
	if strings.TrimSpace(in.LocalKeyPath) != "" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.recordSyncChange(SyncModHosts, "host", id, false)
	return s.hostForDisplay(id)
}

// UpdateHost 接收 id（主机标识）与 in（HostInput，编辑结果），返回保存后的主机或授权、校验、加密与写入错误。
// 读取旧值前获取绑定锁，避免另一条更新先解绑后删除密钥，本次仍按未改动的旧引用放行。主机资料单条更新。
func (s *Store) UpdateHost(id string, in HostInput) (*Host, error) {
	s.hooks.ManagedKeyMu.Lock()
	defer s.hooks.ManagedKeyMu.Unlock()
	if IsLocalHostID(id) {
		return nil, errors.New("本机为内置部署目标，不可修改")
	}
	// 编辑只读取主机自身存储的字段，不加载用于拨号的托管私钥和跳板链，避免改名时复制密钥库明文。
	existing, err := s.scanHost(s.db.QueryRow(hostSelectSQL+" WHERE h.id=?", id))
	if err != nil {
		return nil, err
	}
	if err := s.checkManagedBinding(existing, in); err != nil {
		return nil, err
	}
	if in.Port <= 0 {
		in.Port = 22
	}
	if strings.TrimSpace(in.GroupName) == "" {
		in.GroupName = "默认分组"
	}
	jumpHostID := strings.TrimSpace(in.JumpHostID)
	// 同步到达顺序可能使已有跳板暂时缺席。保留原标识时允许编辑，改变目标才重新验证。
	if jumpHostID != existing.JumpHostID {
		if err := s.validateJumpHost(id, jumpHostID); err != nil {
			return nil, err
		}
	}

	// 空表单字段保留原凭据，显式清空以及切换到托管认证时按对应规则处理。
	password := existing.Password
	if in.Password != "" {
		password = in.Password
	} else if in.ClearPassword {
		password = ""
	}
	keyContent := existing.KeyContent
	if in.AuthType == "managed_key" {
		keyContent = ""
	} else if in.KeyContent != "" {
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
	// 目标路径改变时随档案原子撤销旧机器的在线时间和启动基线，避免下一次巡检前借用原机器的资源。
	changed := boolToInt(strings.TrimSpace(in.Host) != existing.Host || in.Port != existing.Port ||
		strings.TrimSpace(in.Username) != existing.Username || jumpHostID != existing.JumpHostID || in.ViaProxy != existing.ViaProxy)
	result, err := s.db.Exec(`
		UPDATE hosts SET
			status=CASE WHEN ?1 THEN 'unknown' ELSE status END, last_checked_at=CASE WHEN ?1 THEN NULL ELSE last_checked_at END,
			last_boot_time=CASE WHEN ?1 THEN '' ELSE last_boot_time END, rebooted_recently=CASE WHEN ?1 THEN 0 ELSE rebooted_recently END,
			name=?, group_name=?, host=?, port=?, username=?, auth_type=?,
			password_enc=?, key_path=?, ssh_key_id=?, key_content_enc=?, sudo_password_enc=?, use_ssh_pass_for_sudo=?,
			jump_host_id=?, via_proxy=?, host_key_fp=?, updated_at=?
		WHERE id=? AND updated_at=? AND (?='' OR jump_host_id=? OR EXISTS(SELECT 1 FROM hosts WHERE id=?))
	`, changed, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), hostKeyFP, now, id, existing.UpdatedAt, jumpHostID, jumpHostID, jumpHostID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errors.New("机器或跳板已不可用，请刷新后重新选择")
	}
	if in.AuthType == "key_file" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.recordSyncChange(SyncModHosts, "host", id, false)
	return s.hostForDisplay(id)
}

// UpdateHostProbe 接收 id、系统和启动信息（string）、资源读数（float64）、工具（InstalledTools）与状态说明（string）。
// 返回本机直接登记的结果或读写错误。远端巡检使用 RecordHostProbe 传入拨号时的原始快照。
func (s *Store) UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools InstalledTools, status, lastErr string) (*Host, error) {
	before, err := s.GetHost(id)
	if err != nil {
		return nil, err
	}
	return s.RecordHostProbe(*before, records.HostProbe{Started: time.Now().UTC(), OSInfo: osInfo, Arch: arch, BootTime: bootTime,
		Uptime: uptimeText, CPU: cpu, Memory: mem, Disk: disk, Tools: tools, Status: status, Message: lastErr})
}

// 组件参数固定为 ?1，完整标记为 ?2。外部能力不可用时只覆盖通用字段，保留并发写入的穿透状态。
// 空参数表示离线或仅更新资源，不用旧档案中的组件覆盖最新记录。
const probeComponentsSQL = `CASE WHEN ?1 IS NULL THEN components_json WHEN ?2 THEN ?1 ELSE json_set(
 CASE WHEN json_valid(components_json) THEN CASE WHEN json_type(components_json)='object' THEN components_json ELSE '{}' END ELSE '{}' END,
 '$.headscale',json_extract(?1,'$.headscale'),
 '$.tailscale',json_extract(?1,'$.tailscale'),
 '$.proxynode',json_extract(?1,'$.proxynode')) END`

// RecordHostProbe 接收 before（Host，拨号前档案）和 result（records.HostProbe，本次机器证据）。
// 返回当前主机或读取、编码、过期和条件写入错误。网络期间不持有事务，SQLite 单次更新原子写入整轮结果。
func (s *Store) RecordHostProbe(before Host, result records.HostProbe) (*Host, error) {
	existing, err := s.GetHost(before.ID)
	if err != nil {
		return nil, err
	}
	// 首次连接会登记主机指纹并改变 updated_at。先比对实际目标，再使用最新行版本约束写入。
	// 采样以发起顺序为准。不得将拨号前的旧地址、旧端口或旧跳板的成功和失败归给新档案。
	now := time.Now().UTC()
	if existing.Host != before.Host || existing.InspectionRoute() != before.InspectionRoute() ||
		before.HostKeyFP != "" && before.HostKeyFP != existing.HostKeyFP ||
		!delivery.RecentInspection(now, result.Started) || existing.LastCheckedAt != nil && !result.Started.After(*existing.LastCheckedAt) {
		return nil, ErrDeploymentChanged
	}
	// 连接或脚本失败没有带来新读数。保留数据库中较新的原始读数，界面仅在在线且未过期时展示。
	if result.Status != "online" {
		result.OSInfo, result.Arch, result.Uptime = existing.OSInfo, existing.Arch, existing.UptimeText
		result.CPU, result.Memory, result.Disk = existing.CPUUsage, existing.MemUsage, existing.DiskUsage
		result.Tools, result.Family, result.Components = existing.InstalledTools, "", nil
	}
	// 未取得启动时间时保留基线，避免断线或系统字段缺失使下一轮无法识别重启。
	if result.BootTime == "" {
		result.BootTime = existing.LastBootTime
	}
	restarted := existing.LastBootTime != "" && result.BootTime != existing.LastBootTime
	prevBoot := existing.PreviousBootTime
	if restarted {
		prevBoot = existing.LastBootTime
	} else if existing.LastBootTime == "" {
		prevBoot = result.BootTime
	}
	tools, err := json.Marshal(result.Tools)
	if err != nil {
		return nil, err
	}
	var components, ips any
	if result.Components != nil {
		raw, err := json.Marshal(result.Components)
		if err != nil {
			return nil, err
		}
		components, ips = string(raw), strings.Join(result.IPs, " ")
	}
	// 写入前先撤销断线或重启前的实例证明。存储失败时宁可等待新巡检，也不能用已失效的证明启动恢复。
	if result.Status != "online" || restarted {
		s.inspections.interruptHost(before.ID, now)
	}
	res, err := s.db.Exec(`UPDATE hosts SET components_json=`+probeComponentsSQL+`,
		tailscale_ips=COALESCE(?,tailscale_ips), os_family=COALESCE(NULLIF(?,''),os_family),
		os_info=?, arch=?, last_boot_time=?, previous_boot_time=?, rebooted_recently=?, uptime_text=?,
		cpu_usage=?, mem_usage=?, disk_usage=?, installed_tools_json=?, status=?, last_error=?,
		last_checked_at=?, updated_at=?
		WHERE id=? AND host=? AND updated_at=?`, components, boolToInt(result.Complete), ips, result.Family,
		result.OSInfo, result.Arch, result.BootTime, prevBoot, boolToInt(existing.RebootedRecently || restarted), result.Uptime,
		result.CPU, result.Memory, result.Disk, string(tools), result.Status, result.Message,
		result.Started.UTC(), now, before.ID, before.Host, existing.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrDeploymentChanged
	}
	return s.GetHost(before.ID)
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
	query := `UPDATE hosts SET components_json=` + probeComponentsSQL + ` WHERE id=?3 RETURNING components_json`
	var saved []byte
	if err := s.db.QueryRow(query, string(raw), boolToInt(complete), id).Scan(&saved); err != nil {
		return HostComponents{}, err
	}
	var result HostComponents
	if err := json.Unmarshal(saved, &result); err != nil {
		return HostComponents{}, err
	}
	return result, nil
}

// SetHostAddress 接收 id 和 addr（string，机器标识和新地址），返回本机限制或更新错误。
// 地址切换与撤销原巡检在同一条 SQL 中完成，无需额外事务。静态地址仍按原策略登记同步。
func (s *Store) SetHostAddress(id, addr string) error {
	if IsLocalHostID(id) {
		return errors.New("本机为内置部署目标，不可修改")
	}
	_, err := s.db.Exec(`UPDATE hosts SET host=?, updated_at=?,status='unknown',last_checked_at=NULL,
		last_boot_time='',rebooted_recently=0 WHERE id=?`, strings.TrimSpace(addr), time.Now().UTC(), id)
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

// HostSyncRow 仅包含可携带的静态配置，不保存本机跳板解析结果或探测状态。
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
	return s.upsertHost(s.db, r, includeSecrets)
}

// upsertHost 接收 dst（syncRecordWriter，数据库或恢复事务）、r（机器快照）、includeSecrets（凭据授权）。
// 返回校验、加密或写入错误。调用者先获取绑定锁；恢复期间只使用传入的事务，避免等待占用中的单连接。
func (s *Store) upsertHost(dst syncRecordWriter, r HostSyncRow, includeSecrets bool) error {
	if strings.TrimSpace(r.ID) == "" || IsLocalHostID(r.ID) {
		return errors.New("不能恢复空标识或虚拟本机档案")
	}
	// 关闭凭据合入时由下方单条 UPSERT 原样保留本机密文，避免先读取运行时已解析的密钥再写回主机。
	// 旧端即使随托管标识附带了内联私钥，也不能将它保存为独立凭据。
	var password, keyContent, sudoPassword string
	if includeSecrets {
		password, sudoPassword = r.Password, r.SudoPassword
		if r.AuthType != "managed_key" {
			keyContent = r.KeyContent
		}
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
	// 远端合入与模块恢复也可能切换巡检路径。用冲突行的旧值做同一条语句内的判断，不跨恢复事务读库。
	const changed = `hosts.host<>excluded.host OR hosts.port<>excluded.port OR hosts.username<>excluded.username
		OR hosts.jump_host_id<>excluded.jump_host_id OR hosts.via_proxy<>excluded.via_proxy`
	_, err = dst.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, host_key_fp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			status=CASE WHEN `+changed+` THEN 'unknown' ELSE hosts.status END,
			last_checked_at=CASE WHEN `+changed+` THEN NULL ELSE hosts.last_checked_at END,
			last_boot_time=CASE WHEN `+changed+` THEN '' ELSE hosts.last_boot_time END,
			rebooted_recently=CASE WHEN `+changed+` THEN 0 ELSE hosts.rebooted_recently END,
			name=excluded.name, group_name=excluded.group_name, host=excluded.host, port=excluded.port,
			username=excluded.username, auth_type=excluded.auth_type,
			password_enc=CASE WHEN ? THEN excluded.password_enc ELSE hosts.password_enc END,
			key_path=excluded.key_path, ssh_key_id=excluded.ssh_key_id,
			key_content_enc=CASE WHEN ? THEN excluded.key_content_enc
                WHEN hosts.auth_type='managed_key' AND excluded.auth_type<>'managed_key' THEN ''
                ELSE hosts.key_content_enc END,
            sudo_password_enc=CASE WHEN ? THEN excluded.sudo_password_enc ELSE hosts.sudo_password_enc END,
			use_ssh_pass_for_sudo=excluded.use_ssh_pass_for_sudo, jump_host_id=excluded.jump_host_id,
			via_proxy=excluded.via_proxy, host_key_fp=excluded.host_key_fp, updated_at=excluded.updated_at
	`, r.ID, r.Name, r.GroupName, r.Host, r.Port, r.Username, r.AuthType,
		passEnc, r.KeyPath, r.SSHKeyID, keyEnc, sudoEnc, boolToInt(r.UseSSHPassForSudo),
		r.JumpHostID, boolToInt(r.ViaProxy), r.HostKeyFP, r.CreatedAt.UTC(), now, includeSecrets, includeSecrets, includeSecrets)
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

// getHostShallow 接收 id（string，机器标识），返回单台机器的拨号资料或查询错误。
// 单行扫描完成后才查询密钥，避免在单连接数据库中嵌套读取。
func (s *Store) getHostShallow(id string) (*Host, error) {
	row := s.db.QueryRow(hostSelectSQL+` WHERE h.id=?`, id)
	h, err := s.scanHost(row)
	if err != nil {
		return nil, err
	}
	s.resolveManagedKey(h)
	return h, nil
}

// resolveJumpChain 接收 h（*Host，目标主机）和 lookup（按 string 标识读取单台主机的函数）。
// 无返回值。链路缺失、查询失败、存在循环或超过五级时只标记不可用，绝不留下可被误用的部分链路。
func resolveJumpChain(h *Host, lookup func(string) (*Host, error)) {
	h.JumpChain = nil
	h.JumpUnavailable = h.JumpHostID != ""
	if !h.JumpUnavailable {
		return
	}
	seen := map[string]bool{h.ID: true}
	var chain []*Host
	for next := h.JumpHostID; next != ""; {
		if seen[next] || len(chain) >= 5 {
			return
		}
		seen[next] = true
		hop, err := lookup(next)
		if err != nil || hop == nil {
			return
		}
		// 列表中的上一行可能已解析。只复制本跳，避免复制嵌套链或让另一个目标改写原条目。
		entry := *hop
		entry.JumpChain = nil
		chain = append(chain, &entry)
		next = hop.JumpHostID
	}
	// 引用从目标指向最近跳板，实际连接从最外层开始。仅在全部解析后交付完整快照。
	for i := len(chain) - 1; i >= 0; i-- {
		h.JumpChain = append(h.JumpChain, chain[i])
	}
	h.JumpUnavailable = false
}

// hostForDisplay 接收 id（string，主机标识），返回保存后的展示档案或目标读取错误。
// 允许修改仍在等待跳板同步的档案，防止保存成功却因链路缺失报告失败。
func (s *Store) hostForDisplay(id string) (*Host, error) {
	h, err := s.getHostShallow(id)
	if err != nil {
		return nil, err
	}
	resolveJumpChain(h, s.getHostShallow)
	return h, nil
}

// GetHost 接收 id（string，主机标识），返回完整连接目标或读取、链路错误。
// 跳板不可用与目标不存在含义不同，禁止把前者作为缺少配置而回退到直连。
func (s *Store) GetHost(id string) (*Host, error) {
	if IsLocalHostID(id) {
		return s.localHost(), nil
	}
	h, err := s.hostForDisplay(id)
	if err != nil {
		return nil, err
	}
	if h.JumpUnavailable {
		return nil, errors.New("跳板链不可用，请先恢复或修改跳板配置")
	}
	return h, nil
}

// ListHosts 无参数，返回展示及同步所需的完整档案列表，查询或解密失败时返回错误。
// 先释放行集再解析托管密钥。跳板只按同一批档案解析，失效引用不应阻断列表与备份。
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
	// lookup 接收 id（string，跳板标识），返回快照内主机或 nil 表示缺席，无外部查询错误。
	lookup := func(id string) (*Host, error) { return byID[id], nil }
	for i := range hosts {
		resolveJumpChain(&hosts[i], lookup)
	}
	return hosts, nil
}

// scanHost 接收 sc（单行或行集扫描器），返回主机自身资料或读取错误。调用方负责行集生命周期。
// 持有查询连接时不访问外部密钥库。连接使用的托管密钥由读取入口在释放连接后单独装配。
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
	// 接收 fp（首次确认的指纹），返回单行写入错误，绑定当前主机避免写错目标。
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
	// 旧数据可能遗留已解析的私钥副本。托管标识无法解析时必须保持不可用，不能回退到旧内联内容。
	if keyEnc != "" && h.AuthType != "managed_key" {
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
