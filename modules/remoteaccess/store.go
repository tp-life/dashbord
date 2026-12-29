package remoteaccess

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/hostkit/sealjson"
	"dashbord/modules/remoteaccess/domain"
)

// SyncModRemoteAccess 是远程访问模块的独立同步与模块 ID。
const SyncModRemoteAccess = "remote_access"

// 同步实体类型常量，与适配器 ExportAll/ExportEntity/ApplyRemote/RestoreSnapshot 及 outbox 完全一致。
const (
	EntityDevice  = "device"
	EntityProfile = "profile"
	EntityDefault = "default"
	EntityGroup   = "group"
	EntityMember  = "member"
	EntityCommand = "command"
)

type syncIntent struct {
	entityType string
	entityID   string
	deleted    bool
}

// Store 封装远程访问模块的 SQLite 持久化与事务外发补偿。
//
// 多端同步策略（AGENTS.md §1）：
//   - 同步表：remote_access_devices、remote_access_profiles（含条件导出 remote_access_profile_secrets）、remote_access_defaults、remote_access_groups、remote_access_members、remote_access_commands。
//   - 明确排除表：remote_access_policy_local（本机中转/配额策略）、remote_access_trust_local（主机指纹与本机密钥路径覆盖）、
//     remote_access_gateway_local（本机网关运维）、remote_access_history_local（本机连接流水）、remote_access_sync_pending（外发补偿队列）。
type Store struct {
	wb      *wbstore.Store
	db      *sql.DB
	cipher  *crypto.Cipher
	flushMu sync.Mutex
}

// NewStore 基于内核存储创建远程访问仓储。
func NewStore(wb *wbstore.Store) *Store {
	return &Store{
		wb:     wb,
		db:     wb.DB(),
		cipher: wb.Cipher(),
	}
}

// WB 返回底层内核存储（供同步适配器使用）。
func (s *Store) WB() *wbstore.Store { return s.wb }

// FlushPendingSync 将 remote_access_sync_pending 中已提交事务但尚未登记到宿主 sync_outbox 的变更意图补发完成。
// 仅在 RecordSyncChange 返回成功后才删除待发记录，并循环刷完所有积压批次，防止异常退出或瞬时锁冲突导致静默漏记。
func (s *Store) FlushPendingSync() {
	if s == nil || s.wb == nil || s.db == nil {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	type pendingRow struct {
		id         int64
		entityType string
		entityID   string
		deleted    bool
	}
	for {
		rows, err := s.db.Query(`SELECT id, entity_type, entity_id, deleted FROM remote_access_sync_pending ORDER BY id ASC LIMIT 256`)
		if err != nil {
			return
		}
		var batch []pendingRow
		for rows.Next() {
			var r pendingRow
			var del int
			if rows.Scan(&r.id, &r.entityType, &r.entityID, &del) == nil {
				r.deleted = del != 0
				batch = append(batch, r)
			}
		}
		_ = rows.Close()
		if len(batch) == 0 {
			return
		}
		progressed := 0
		for _, r := range batch {
			if err := s.wb.RecordSyncChange(SyncModRemoteAccess, r.entityType, r.entityID, r.deleted); err != nil {
				// 写入宿主管线失败时保留 pending 行等待下次重试或启动补偿，不静默丢弃。
				return
			}
			if _, delErr := s.db.Exec(`DELETE FROM remote_access_sync_pending WHERE id = ?`, r.id); delErr == nil {
				progressed++
			}
		}
		if len(batch) < 256 || progressed == 0 {
			return
		}
	}
}

// HasUnresolvedSyncConflict 检查指定设备或连接档案是否存在尚未解决的多端同步冲突。
// 方案 §5.2 #6：冲突未解不得自动登录。
func (s *Store) HasUnresolvedSyncConflict(deviceID, profileID string) bool {
	if s == nil || s.wb == nil {
		return false
	}
	conflicts, err := s.wb.ListSyncConflictsFiltered(true, SyncModRemoteAccess)
	if err != nil || len(conflicts) == 0 {
		return false
	}
	for _, c := range conflicts {
		if deviceID != "" && c.EntityType == EntityDevice && c.EntityID == deviceID {
			return true
		}
		if profileID != "" && c.EntityType == EntityProfile && c.EntityID == profileID {
			return true
		}
	}
	return false
}

func recordPendingTx(tx *sql.Tx, intents ...syncIntent) error {
	now := time.Now().UTC()
	for _, it := range intents {
		if it.entityType == "" || it.entityID == "" {
			continue
		}
		if _, err := tx.Exec(
			`INSERT INTO remote_access_sync_pending (entity_type, entity_id, deleted, created_at) VALUES (?, ?, ?, ?)`,
			it.entityType, it.entityID, boolInt(it.deleted), now,
		); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Devices ----------

// ListDevices 返回所有已持久化的远程设备（按排序与更新时间升序）。
func (s *Store) ListDevices() ([]*domain.RemoteDevice, error) {
	rows, err := s.db.Query(`
SELECT id, control_url, network_id, account_scope, target_kind, target_key,
       alias, favorite, sort_order, notes, subnet_cidr, os_hint, version, created_at, updated_at
FROM remote_access_devices
ORDER BY favorite DESC, sort_order ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.RemoteDevice
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDevice 按 ID 读取单个设备。
func (s *Store) GetDevice(id string) (*domain.RemoteDevice, error) {
	row := s.db.QueryRow(`
SELECT id, control_url, network_id, account_scope, target_kind, target_key,
       alias, favorite, sort_order, notes, subnet_cidr, os_hint, version, created_at, updated_at
FROM remote_access_devices WHERE id = ?`, strings.TrimSpace(id))
	return scanDevice(row)
}

// SaveDevice 创建或更新设备（带可选乐观锁版本校验），并事务登记同步意图。
func (s *Store) SaveDevice(d *domain.RemoteDevice, expectedVersion int) (*domain.RemoteDevice, error) {
	if d == nil {
		return nil, domain.ErrInvalidInput
	}
	d.Identity = d.Identity.Normalize()
	if !d.Identity.Valid() {
		return nil, fmt.Errorf("%w: 设备缺少稳定的控制面/网络与节点标识", domain.ErrInvalidInput)
	}
	syncID := d.Identity.SyncEntityID()
	now := time.Now().UTC()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var curVer int
	var createdAt time.Time
	err = tx.QueryRow(`SELECT version, created_at FROM remote_access_devices WHERE id = ?`, syncID).Scan(&curVer, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		curVer = 1
		createdAt = now
		_, err = tx.Exec(`
INSERT INTO remote_access_devices (
	id, control_url, network_id, account_scope, target_kind, target_key,
	alias, favorite, sort_order, notes, subnet_cidr, os_hint, version, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			syncID, d.Identity.ControlURL, d.Identity.NetworkID, d.Identity.AccountScope,
			d.Identity.TargetKind, d.Identity.TargetKey,
			strings.TrimSpace(d.Alias), boolInt(d.Favorite), d.SortOrder, strings.TrimSpace(d.Notes),
			strings.TrimSpace(d.SubnetCIDR), strings.TrimSpace(d.OSHint), curVer, createdAt, now,
		)
	} else if err == nil {
		if expectedVersion > 0 && curVer != expectedVersion {
			return nil, &domain.VersionConflictError{CurrentVersion: curVer}
		}
		curVer++
		_, err = tx.Exec(`
UPDATE remote_access_devices SET
	alias = ?, favorite = ?, sort_order = ?, notes = ?, subnet_cidr = ?, os_hint = ?,
	version = ?, updated_at = ?
WHERE id = ?`,
			strings.TrimSpace(d.Alias), boolInt(d.Favorite), d.SortOrder, strings.TrimSpace(d.Notes),
			strings.TrimSpace(d.SubnetCIDR), strings.TrimSpace(d.OSHint), curVer, now, syncID,
		)
	}
	if err != nil {
		return nil, err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityDevice, entityID: syncID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return s.GetDevice(syncID)
}

// DeleteDevice 删除远程访问设备配置及其关联档案、默认引用、分组成员和本机信任，
// 绝不级联删除宿主机器或连接历史，并为所有同步子实体分别登记墓碑。
func (s *Store) DeleteDevice(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var intents []syncIntent
	// 收集关联档案、默认引用、分组成员 ID 以便分别生成墓碑；任一查询失败均回滚事务避免漏发墓碑。
	rows, qErr := tx.Query(`SELECT id FROM remote_access_profiles WHERE device_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var pid string
		if sErr := rows.Scan(&pid); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityProfile, entityID: pid, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, qErr = tx.Query(`SELECT id FROM remote_access_defaults WHERE device_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var did string
		if sErr := rows.Scan(&did); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityDefault, entityID: did, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, qErr = tx.Query(`SELECT id FROM remote_access_members WHERE item_type = 'device' AND item_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var mid string
		if sErr := rows.Scan(&mid); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityMember, entityID: mid, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	intents = append(intents, syncIntent{entityType: EntityDevice, entityID: id, deleted: true})

	for _, it := range intents {
		if it.entityType == EntityProfile {
			_, _ = tx.Exec(`DELETE FROM remote_access_profile_secrets WHERE profile_id = ?`, it.entityID)
		}
	}
	_, _ = tx.Exec(`DELETE FROM remote_access_profiles WHERE device_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM remote_access_defaults WHERE device_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM remote_access_members WHERE item_type = 'device' AND item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM remote_access_trust_local WHERE device_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM remote_access_devices WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordPendingTx(tx, intents...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SyncUpsertDevice 供同步引擎/恢复写入设备，严禁触发 RecordSyncChange。
func (s *Store) SyncUpsertDevice(d *domain.RemoteDevice) error {
	return s.syncUpsertDeviceExec(s.db, d)
}

func (s *Store) syncUpsertDeviceExec(ex sqlExecer, d *domain.RemoteDevice) error {
	d.Identity = d.Identity.Normalize()
	if !d.Identity.Valid() {
		return domain.ErrInvalidInput
	}
	syncID := d.Identity.SyncEntityID()
	now := time.Now().UTC()
	createdAt := d.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := d.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	ver := d.Version
	if ver <= 0 {
		ver = 1
	}
	_, err := ex.Exec(`
INSERT INTO remote_access_devices (
	id, control_url, network_id, account_scope, target_kind, target_key,
	alias, favorite, sort_order, notes, subnet_cidr, os_hint, version, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	control_url = excluded.control_url,
	network_id = excluded.network_id,
	account_scope = excluded.account_scope,
	target_kind = excluded.target_kind,
	target_key = excluded.target_key,
	alias = excluded.alias,
	favorite = excluded.favorite,
	sort_order = excluded.sort_order,
	notes = excluded.notes,
	subnet_cidr = excluded.subnet_cidr,
	os_hint = excluded.os_hint,
	version = remote_access_devices.version + 1,
	updated_at = excluded.updated_at`,
		syncID, d.Identity.ControlURL, d.Identity.NetworkID, d.Identity.AccountScope,
		d.Identity.TargetKind, d.Identity.TargetKey,
		strings.TrimSpace(d.Alias), boolInt(d.Favorite), d.SortOrder, strings.TrimSpace(d.Notes),
		strings.TrimSpace(d.SubnetCIDR), strings.TrimSpace(d.OSHint), ver, createdAt, updatedAt,
	)
	return err
}

// SyncDeleteDevice 供同步引擎删除远端已删设备及孤儿本机信任记录，严禁触发 RecordSyncChange。
func (s *Store) SyncDeleteDevice(id string) error {
	_, _ = s.db.Exec(`DELETE FROM remote_access_trust_local WHERE device_id = ?`, id)
	_, err := s.db.Exec(`DELETE FROM remote_access_devices WHERE id = ?`, id)
	return err
}

// ---------- Profiles & Secrets ----------

// ListProfiles 返回所有连接档案（可选按 deviceID 过滤）。
func (s *Store) ListProfiles(deviceID string) ([]*domain.ConnectionProfile, error) {
	var (
		rows *sql.Rows
		err  error
	)
	baseSQL := `
SELECT p.id, p.device_id, p.name, p.purpose, p.protocol, p.username, p.domain, p.port,
       p.auth_type, p.host_ref_id, p.ssh_key_ref_id, p.open_mode, p.use_tmux, p.tmux_session_name,
       p.read_only, p.save_credential, p.credential_sealed, p.preferences_json, p.version,
       p.created_at, p.updated_at, COALESCE(sec.secret_enc, '')
FROM remote_access_profiles p
LEFT JOIN remote_access_profile_secrets sec ON sec.profile_id = p.id`
	if strings.TrimSpace(deviceID) != "" {
		rows, err = s.db.Query(baseSQL+` WHERE p.device_id = ? ORDER BY p.purpose ASC, p.name ASC, p.id ASC`, strings.TrimSpace(deviceID))
	} else {
		rows, err = s.db.Query(baseSQL + ` ORDER BY p.device_id ASC, p.purpose ASC, p.name ASC, p.id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.ConnectionProfile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProfile 按 ID 读取单个连接档案。
func (s *Store) GetProfile(id string) (*domain.ConnectionProfile, error) {
	row := s.db.QueryRow(`
SELECT p.id, p.device_id, p.name, p.purpose, p.protocol, p.username, p.domain, p.port,
       p.auth_type, p.host_ref_id, p.ssh_key_ref_id, p.open_mode, p.use_tmux, p.tmux_session_name,
       p.read_only, p.save_credential, p.credential_sealed, p.preferences_json, p.version,
       p.created_at, p.updated_at, COALESCE(sec.secret_enc, '')
FROM remote_access_profiles p
LEFT JOIN remote_access_profile_secrets sec ON sec.profile_id = p.id
WHERE p.id = ?`, strings.TrimSpace(id))
	return scanProfile(row)
}

// GetProfileSecret 解密读取档案对应的本机加密凭据（若未保存或已清除返回 nil）。
func (s *Store) GetProfileSecret(profileID string) (*domain.ProfileSecret, bool, error) {
	var credType, enc string
	var explicitCleared int
	err := s.db.QueryRow(`SELECT credential_type, secret_enc, explicit_cleared FROM remote_access_profile_secrets WHERE profile_id = ?`, strings.TrimSpace(profileID)).
		Scan(&credType, &enc, &explicitCleared)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if explicitCleared != 0 || strings.TrimSpace(enc) == "" {
		return &domain.ProfileSecret{ProfileID: profileID, Cleared: explicitCleared != 0}, explicitCleared != 0, nil
	}
	var sec domain.ProfileSecret
	if !sealjson.UnmarshalChecked(s.cipher, enc, &sec) {
		return nil, false, errors.New("无法解密连接档案凭据")
	}
	sec.ProfileID = profileID
	if sec.CredentialType == "" {
		sec.CredentialType = credType
	}
	return &sec, false, nil
}

// SaveProfile 创建或更新连接档案；若提供 secret 且允许保存，则同事务加密写入 remote_access_profile_secrets。
func (s *Store) SaveProfile(p *domain.ConnectionProfile, secret *domain.ProfileSecret, expectedVersion int, allowSaveSecret bool) (*domain.ConnectionProfile, error) {
	if p == nil {
		return nil, domain.ErrInvalidInput
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		p.ID = uuid.NewString()
	}
	prefRaw := "{}"
	if len(p.Preferences) > 0 {
		if b, err := json.Marshal(p.Preferences); err == nil {
			prefRaw = string(b)
		}
	}
	now := time.Now().UTC()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var curVer int
	var createdAt time.Time
	err = tx.QueryRow(`SELECT version, created_at FROM remote_access_profiles WHERE id = ?`, p.ID).Scan(&curVer, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		curVer = 1
		createdAt = now
		_, err = tx.Exec(`
INSERT INTO remote_access_profiles (
	id, device_id, name, purpose, protocol, username, domain, port, auth_type,
	host_ref_id, ssh_key_ref_id, open_mode, use_tmux, tmux_session_name,
	read_only, save_credential, credential_sealed, preferences_json, version, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.DeviceID, strings.TrimSpace(p.Name), p.Purpose, p.Protocol,
			strings.TrimSpace(p.Username), strings.TrimSpace(p.Domain), p.Port, p.AuthType,
			strings.TrimSpace(p.HostRefID), strings.TrimSpace(p.SSHKeyRefID), p.OpenMode,
			boolInt(p.UseTmux), strings.TrimSpace(p.TmuxSessionName),
			boolInt(p.ReadOnly), boolInt(p.SaveCredential), boolInt(p.CredentialSealed),
			prefRaw, curVer, createdAt, now,
		)
	} else if err == nil {
		if expectedVersion > 0 && curVer != expectedVersion {
			return nil, &domain.VersionConflictError{CurrentVersion: curVer}
		}
		curVer++
		_, err = tx.Exec(`
UPDATE remote_access_profiles SET
	device_id = ?, name = ?, purpose = ?, protocol = ?, username = ?, domain = ?, port = ?, auth_type = ?,
	host_ref_id = ?, ssh_key_ref_id = ?, open_mode = ?, use_tmux = ?, tmux_session_name = ?,
	read_only = ?, save_credential = ?, credential_sealed = ?, preferences_json = ?, version = ?, updated_at = ?
WHERE id = ?`,
			p.DeviceID, strings.TrimSpace(p.Name), p.Purpose, p.Protocol,
			strings.TrimSpace(p.Username), strings.TrimSpace(p.Domain), p.Port, p.AuthType,
			strings.TrimSpace(p.HostRefID), strings.TrimSpace(p.SSHKeyRefID), p.OpenMode,
			boolInt(p.UseTmux), strings.TrimSpace(p.TmuxSessionName),
			boolInt(p.ReadOnly), boolInt(p.SaveCredential), boolInt(p.CredentialSealed),
			prefRaw, curVer, now, p.ID,
		)
	}
	if err != nil {
		return nil, err
	}

	// 凭据必须同时满足“本机策略允许保存”和“用户勾选保存”两项才允许本机加密持久化。
	if secret != nil {
		if secret.Cleared {
			if _, err := tx.Exec(`
INSERT INTO remote_access_profile_secrets (profile_id, credential_type, secret_enc, explicit_cleared, updated_at)
VALUES (?, '', '', 1, ?)
ON CONFLICT(profile_id) DO UPDATE SET credential_type='', secret_enc='', explicit_cleared=1, updated_at=excluded.updated_at`,
				p.ID, now,
			); err != nil {
				return nil, err
			}
		} else if allowSaveSecret && p.SaveCredential && (secret.Password != "" || secret.KeyContent != "" || secret.KeyPassphrase != "") {
			// 引用主机凭据时不重复保存源凭据密文。
			if p.AuthType != domain.AuthHostRef {
				enc, encErr := sealjson.Marshal(s.cipher, secret)
				if encErr != nil {
					return nil, encErr
				}
				if _, err := tx.Exec(`
INSERT INTO remote_access_profile_secrets (profile_id, credential_type, secret_enc, explicit_cleared, updated_at)
VALUES (?, ?, ?, 0, ?)
ON CONFLICT(profile_id) DO UPDATE SET credential_type=excluded.credential_type, secret_enc=excluded.secret_enc, explicit_cleared=0, updated_at=excluded.updated_at`,
					p.ID, secret.CredentialType, enc, now,
				); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityProfile, entityID: p.ID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return s.GetProfile(p.ID)
}

// ClearProfileCredential 单独清除档案的已存登录凭据而保留档案本体，并标记 explicit_cleared 以便在凭据同步开启时传播清除意图。
func (s *Store) ClearProfileCredential(profileID string) error {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return domain.ErrInvalidInput
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE remote_access_profiles SET save_credential = 0, credential_sealed = 0, version = version + 1, updated_at = ? WHERE id = ?`, now, profileID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`
INSERT INTO remote_access_profile_secrets (profile_id, credential_type, secret_enc, explicit_cleared, updated_at)
VALUES (?, '', '', 1, ?)
ON CONFLICT(profile_id) DO UPDATE SET credential_type='', secret_enc='', explicit_cleared=1, updated_at=excluded.updated_at`,
		profileID, now,
	); err != nil {
		return err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityProfile, entityID: profileID}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SealDeviceCredentials 在设备身份、地址或关联关系变化时封存该设备下所有档案的凭据，阻止自动登录直到重新核实。
func (s *Store) SealDeviceCredentials(deviceID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil
	}
	now := time.Now().UTC()
	_, err := s.db.Exec(`UPDATE remote_access_profiles SET credential_sealed = 1, updated_at = ? WHERE device_id = ?`, now, deviceID)
	return err
}

// SealProfileCredential 在单个连接档案发生同步凭据/身份冲突时仅封存该档案凭据，避免影响同设备其他协议档案。
func (s *Store) SealProfileCredential(profileID string) error {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE remote_access_profiles SET credential_sealed = 1, updated_at = ? WHERE id = ?`, time.Now().UTC(), profileID)
	return err
}

// UnsealProfileCredential 在用户完成重新核验后解除档案凭据封存。
func (s *Store) UnsealProfileCredential(profileID string) error {
	_, err := s.db.Exec(`UPDATE remote_access_profiles SET credential_sealed = 0, updated_at = ? WHERE id = ?`, time.Now().UTC(), strings.TrimSpace(profileID))
	return err
}

// DeleteProfile 删除档案本体、对应密文及指向该档案的默认引用（分别生成墓碑），不删除宿主机器或历史。
func (s *Store) DeleteProfile(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var intents []syncIntent
	rows, qErr := tx.Query(`SELECT id FROM remote_access_defaults WHERE profile_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var did string
		if sErr := rows.Scan(&did); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityDefault, entityID: did, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	intents = append(intents, syncIntent{entityType: EntityProfile, entityID: id, deleted: true})

	_, _ = tx.Exec(`DELETE FROM remote_access_defaults WHERE profile_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM remote_access_profile_secrets WHERE profile_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM remote_access_profiles WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordPendingTx(tx, intents...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SyncUpsertProfile 供同步引擎/恢复写入档案及可选密文，严禁触发 RecordSyncChange。
func (s *Store) SyncUpsertProfile(p *domain.ConnectionProfile, secret *domain.ProfileSecret, includeCreds bool, explicitClear bool) error {
	return s.syncUpsertProfileExec(s.db, p, secret, includeCreds, explicitClear)
}

func (s *Store) syncUpsertProfileExec(ex sqlExecer, p *domain.ConnectionProfile, secret *domain.ProfileSecret, includeCreds bool, explicitClear bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	prefRaw := "{}"
	if len(p.Preferences) > 0 {
		if b, err := json.Marshal(p.Preferences); err == nil {
			prefRaw = string(b)
		}
	}
	now := time.Now().UTC()
	createdAt := p.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := p.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	ver := p.Version
	if ver <= 0 {
		ver = 1
	}
	if _, err := ex.Exec(`
INSERT INTO remote_access_profiles (
	id, device_id, name, purpose, protocol, username, domain, port, auth_type,
	host_ref_id, ssh_key_ref_id, open_mode, use_tmux, tmux_session_name,
	read_only, save_credential, credential_sealed, preferences_json, version, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	device_id = excluded.device_id,
	name = excluded.name,
	purpose = excluded.purpose,
	protocol = excluded.protocol,
	username = excluded.username,
	domain = excluded.domain,
	port = excluded.port,
	auth_type = excluded.auth_type,
	host_ref_id = excluded.host_ref_id,
	ssh_key_ref_id = excluded.ssh_key_ref_id,
	open_mode = excluded.open_mode,
	use_tmux = excluded.use_tmux,
	tmux_session_name = excluded.tmux_session_name,
	read_only = excluded.read_only,
	save_credential = excluded.save_credential,
	credential_sealed = excluded.credential_sealed,
	preferences_json = excluded.preferences_json,
	version = remote_access_profiles.version + 1,
	updated_at = excluded.updated_at`,
		p.ID, p.DeviceID, strings.TrimSpace(p.Name), p.Purpose, p.Protocol,
		strings.TrimSpace(p.Username), strings.TrimSpace(p.Domain), p.Port, p.AuthType,
		strings.TrimSpace(p.HostRefID), strings.TrimSpace(p.SSHKeyRefID), p.OpenMode,
		boolInt(p.UseTmux), strings.TrimSpace(p.TmuxSessionName),
		boolInt(p.ReadOnly), boolInt(p.SaveCredential), boolInt(p.CredentialSealed),
		prefRaw, ver, createdAt, updatedAt,
	); err != nil {
		return err
	}

	// 凭据同步关闭时保留本机已有密文；仅在凭据同步开启时应用远端凭据或明确清除。
	if includeCreds {
		if explicitClear {
			_, err := ex.Exec(`
INSERT INTO remote_access_profile_secrets (profile_id, credential_type, secret_enc, explicit_cleared, updated_at)
VALUES (?, '', '', 1, ?)
ON CONFLICT(profile_id) DO UPDATE SET credential_type='', secret_enc='', explicit_cleared=1, updated_at=excluded.updated_at`,
				p.ID, updatedAt,
			)
			return err
		}
		if secret != nil && (secret.Password != "" || secret.KeyContent != "" || secret.KeyPassphrase != "") {
			enc, err := sealjson.Marshal(s.cipher, secret)
			if err != nil {
				return err
			}
			_, err = ex.Exec(`
INSERT INTO remote_access_profile_secrets (profile_id, credential_type, secret_enc, explicit_cleared, updated_at)
VALUES (?, ?, ?, 0, ?)
ON CONFLICT(profile_id) DO UPDATE SET credential_type=excluded.credential_type, secret_enc=excluded.secret_enc, explicit_cleared=0, updated_at=excluded.updated_at`,
				p.ID, secret.CredentialType, enc, updatedAt,
			)
			return err
		}
	}
	return nil
}

// SyncDeleteProfile 供同步引擎删除档案及密文，严禁触发 RecordSyncChange。
func (s *Store) SyncDeleteProfile(id string) error {
	_, _ = s.db.Exec(`DELETE FROM remote_access_profile_secrets WHERE profile_id = ?`, id)
	_, err := s.db.Exec(`DELETE FROM remote_access_profiles WHERE id = ?`, id)
	return err
}

// ---------- Default Bindings ----------

// ListDefaults 返回全部设备用途默认档案引用。
func (s *Store) ListDefaults() ([]*domain.DefaultProfileBinding, error) {
	rows, err := s.db.Query(`SELECT id, device_id, purpose, profile_id, updated_at FROM remote_access_defaults ORDER BY device_id ASC, purpose ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.DefaultProfileBinding
	for rows.Next() {
		var b domain.DefaultProfileBinding
		if err := rows.Scan(&b.ID, &b.DeviceID, &b.Purpose, &b.ProfileID, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

// GetDefaultByID 按确定性实体 ID 读取默认绑定。
func (s *Store) GetDefaultByID(id string) (*domain.DefaultProfileBinding, error) {
	var b domain.DefaultProfileBinding
	err := s.db.QueryRow(`SELECT id, device_id, purpose, profile_id, updated_at FROM remote_access_defaults WHERE id = ?`, id).
		Scan(&b.ID, &b.DeviceID, &b.Purpose, &b.ProfileID, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// SetDefaultProfile 设置设备在某用途上的默认档案（profileID 为空则清除该默认绑定）。
func (s *Store) SetDefaultProfile(deviceID, purpose, profileID string) (*domain.DefaultProfileBinding, error) {
	deviceID = strings.TrimSpace(deviceID)
	purpose = strings.TrimSpace(purpose)
	profileID = strings.TrimSpace(profileID)
	if deviceID == "" || purpose == "" {
		return nil, domain.ErrInvalidInput
	}
	syncID := domain.DefaultBindingSyncID(deviceID, purpose)
	now := time.Now().UTC()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if profileID == "" {
		_, err = tx.Exec(`DELETE FROM remote_access_defaults WHERE id = ?`, syncID)
		if err != nil {
			return nil, err
		}
		if err := recordPendingTx(tx, syncIntent{entityType: EntityDefault, entityID: syncID, deleted: true}); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		s.FlushPendingSync()
		return nil, nil
	}

	// 与默认引用写入共用短事务，防止并发修改时绑定到其他设备或用途；同步导入仍允许暂时悬空。
	var matches int
	if err := tx.QueryRow("SELECT count(*) FROM remote_access_profiles WHERE id=? AND device_id=? AND purpose=?", profileID, deviceID, purpose).Scan(&matches); err != nil {
		return nil, err
	}
	if matches != 1 {
		return nil, domain.ErrInvalidInput
	}
	_, err = tx.Exec(`
INSERT INTO remote_access_defaults (id, device_id, purpose, profile_id, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(device_id, purpose) DO UPDATE SET id=excluded.id, profile_id=excluded.profile_id, updated_at=excluded.updated_at`,
		syncID, deviceID, purpose, profileID, now,
	)
	if err != nil {
		return nil, err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityDefault, entityID: syncID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return &domain.DefaultProfileBinding{ID: syncID, DeviceID: deviceID, Purpose: purpose, ProfileID: profileID, UpdatedAt: now}, nil
}

// SyncUpsertDefault 供同步引擎写入默认引用，不触发 outbox。
func (s *Store) SyncUpsertDefault(b *domain.DefaultProfileBinding) error {
	return s.syncUpsertDefaultExec(s.db, b)
}

func (s *Store) syncUpsertDefaultExec(ex sqlExecer, b *domain.DefaultProfileBinding) error {
	syncID := domain.DefaultBindingSyncID(b.DeviceID, b.Purpose)
	updatedAt := b.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err := ex.Exec(`
INSERT INTO remote_access_defaults (id, device_id, purpose, profile_id, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(device_id, purpose) DO UPDATE SET id=excluded.id, profile_id=excluded.profile_id, updated_at=excluded.updated_at`,
		syncID, b.DeviceID, b.Purpose, b.ProfileID, updatedAt,
	)
	return err
}

// SyncDeleteDefault 供同步引擎删除默认引用，不触发 outbox。
func (s *Store) SyncDeleteDefault(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_defaults WHERE id = ?`, id)
	return err
}

// ---------- Groups & Members ----------

// ListGroups 返回分组列表。
func (s *Store) ListGroups(kind string) ([]*domain.DeviceGroup, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(kind) != "" {
		rows, err = s.db.Query(`SELECT id, kind, name, sort_order, version, updated_at FROM remote_access_groups WHERE kind = ? ORDER BY sort_order ASC, id ASC`, kind)
	} else {
		rows, err = s.db.Query(`SELECT id, kind, name, sort_order, version, updated_at FROM remote_access_groups ORDER BY kind ASC, sort_order ASC, id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.DeviceGroup
	for rows.Next() {
		var g domain.DeviceGroup
		if err := rows.Scan(&g.ID, &g.Kind, &g.Name, &g.SortOrder, &g.Version, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &g)
	}
	return out, rows.Err()
}

// GetGroup 按 ID 获取分组。
func (s *Store) GetGroup(id string) (*domain.DeviceGroup, error) {
	var g domain.DeviceGroup
	err := s.db.QueryRow(`SELECT id, kind, name, sort_order, version, updated_at FROM remote_access_groups WHERE id = ?`, id).
		Scan(&g.ID, &g.Kind, &g.Name, &g.SortOrder, &g.Version, &g.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// SaveGroup 创建或更新分组。
func (s *Store) SaveGroup(g *domain.DeviceGroup, expectedVersion int) (*domain.DeviceGroup, error) {
	if g == nil || strings.TrimSpace(g.Name) == "" {
		return nil, fmt.Errorf("%w: 分组名称不能为空", domain.ErrInvalidInput)
	}
	if g.Kind == "" {
		g.Kind = "device"
	}
	if strings.TrimSpace(g.ID) == "" {
		g.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var curVer int
	err = tx.QueryRow(`SELECT version FROM remote_access_groups WHERE id = ?`, g.ID).Scan(&curVer)
	if errors.Is(err, sql.ErrNoRows) {
		curVer = 1
		_, err = tx.Exec(`INSERT INTO remote_access_groups (id, kind, name, sort_order, version, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			g.ID, g.Kind, strings.TrimSpace(g.Name), g.SortOrder, curVer, now)
	} else if err == nil {
		if expectedVersion > 0 && curVer != expectedVersion {
			return nil, &domain.VersionConflictError{CurrentVersion: curVer}
		}
		curVer++
		_, err = tx.Exec(`UPDATE remote_access_groups SET kind = ?, name = ?, sort_order = ?, version = ?, updated_at = ? WHERE id = ?`,
			g.Kind, strings.TrimSpace(g.Name), g.SortOrder, curVer, now, g.ID)
	}
	if err != nil {
		return nil, err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityGroup, entityID: g.ID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return s.GetGroup(g.ID)
}

// DeleteGroup 删除分组及其成员关系（仅删除成员关系，绝不删除设备或命令本体）。
func (s *Store) DeleteGroup(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var intents []syncIntent
	rows, qErr := tx.Query(`SELECT id FROM remote_access_members WHERE group_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var mid string
		if sErr := rows.Scan(&mid); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityMember, entityID: mid, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	intents = append(intents, syncIntent{entityType: EntityGroup, entityID: id, deleted: true})
	_, _ = tx.Exec(`DELETE FROM remote_access_members WHERE group_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM remote_access_groups WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordPendingTx(tx, intents...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SyncUpsertGroup 供同步引擎写入分组。
func (s *Store) SyncUpsertGroup(g *domain.DeviceGroup) error {
	return s.syncUpsertGroupExec(s.db, g)
}

func (s *Store) syncUpsertGroupExec(ex sqlExecer, g *domain.DeviceGroup) error {
	updatedAt := g.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	ver := g.Version
	if ver <= 0 {
		ver = 1
	}
	_, err := ex.Exec(`
INSERT INTO remote_access_groups (id, kind, name, sort_order, version, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, name=excluded.name, sort_order=excluded.sort_order, version=remote_access_groups.version+1, updated_at=excluded.updated_at`,
		g.ID, g.Kind, strings.TrimSpace(g.Name), g.SortOrder, ver, updatedAt,
	)
	return err
}

// SyncDeleteGroup 供同步引擎删除分组。
func (s *Store) SyncDeleteGroup(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_groups WHERE id = ?`, id)
	return err
}

// ListMembers 返回分组成员关系（可选按 groupID 过滤）。
func (s *Store) ListMembers(groupID string) ([]*domain.GroupMember, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(groupID) != "" {
		rows, err = s.db.Query(`SELECT id, group_id, item_type, item_id, sort_order, updated_at FROM remote_access_members WHERE group_id = ? ORDER BY sort_order ASC, id ASC`, groupID)
	} else {
		rows, err = s.db.Query(`SELECT id, group_id, item_type, item_id, sort_order, updated_at FROM remote_access_members ORDER BY group_id ASC, sort_order ASC, id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.GroupMember
	for rows.Next() {
		var m domain.GroupMember
		if err := rows.Scan(&m.ID, &m.GroupID, &m.ItemType, &m.ItemID, &m.SortOrder, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// GetMember 按实体 ID 读取分组成员关系。
func (s *Store) GetMember(id string) (*domain.GroupMember, error) {
	var m domain.GroupMember
	err := s.db.QueryRow(`SELECT id, group_id, item_type, item_id, sort_order, updated_at FROM remote_access_members WHERE id = ?`, id).
		Scan(&m.ID, &m.GroupID, &m.ItemType, &m.ItemID, &m.SortOrder, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// UpsertMember 添加或更新单个分组成员关系（支持多组归属与组内排序）。
func (s *Store) UpsertMember(m *domain.GroupMember) (*domain.GroupMember, error) {
	if m == nil || strings.TrimSpace(m.GroupID) == "" || strings.TrimSpace(m.ItemID) == "" {
		return nil, domain.ErrInvalidInput
	}
	if m.ItemType == "" {
		m.ItemType = "device"
	}
	syncID := domain.MemberSyncID(m.GroupID, m.ItemType, m.ItemID)
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
INSERT INTO remote_access_members (id, group_id, item_type, item_id, sort_order, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(group_id, item_type, item_id) DO UPDATE SET id=excluded.id, sort_order=excluded.sort_order, updated_at=excluded.updated_at`,
		syncID, m.GroupID, m.ItemType, m.ItemID, m.SortOrder, now,
	)
	if err != nil {
		return nil, err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityMember, entityID: syncID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return s.GetMember(syncID)
}

// DeleteMember 移除单个分组成员关系。
func (s *Store) DeleteMember(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM remote_access_members WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityMember, entityID: id, deleted: true}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SyncUpsertMember 供同步引擎写入分组成员关系。
func (s *Store) SyncUpsertMember(m *domain.GroupMember) error {
	return s.syncUpsertMemberExec(s.db, m)
}

func (s *Store) syncUpsertMemberExec(ex sqlExecer, m *domain.GroupMember) error {
	syncID := domain.MemberSyncID(m.GroupID, m.ItemType, m.ItemID)
	updatedAt := m.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err := ex.Exec(`
INSERT INTO remote_access_members (id, group_id, item_type, item_id, sort_order, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(group_id, item_type, item_id) DO UPDATE SET id=excluded.id, sort_order=excluded.sort_order, updated_at=excluded.updated_at`,
		syncID, m.GroupID, m.ItemType, m.ItemID, m.SortOrder, updatedAt,
	)
	return err
}

// SyncDeleteMember 供同步引擎删除分组成员关系。
func (s *Store) SyncDeleteMember(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_members WHERE id = ?`, id)
	return err
}

// ---------- Quick Commands ----------

// ListStoredCommands 返回用户持久化（含对内置命令的自定义覆盖）的快捷命令。
func (s *Store) ListStoredCommands() ([]*domain.QuickCommand, error) {
	rows, err := s.db.Query(`
SELECT id, builtin_key, name, group_name, template, description, os_filter,
       favorite, sort_order, read_only, sensitive, placeholders_json, version, updated_at
FROM remote_access_commands
ORDER BY favorite DESC, sort_order ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.QuickCommand
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListEffectiveCommands 合并内置只读命令与用户保存的自定义/覆盖项。
func (s *Store) ListEffectiveCommands() ([]*domain.QuickCommand, error) {
	stored, err := s.ListStoredCommands()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*domain.QuickCommand, len(stored))
	for _, c := range stored {
		byID[c.ID] = c
	}
	builtins := domain.BuiltinQuickCommands()
	out := make([]*domain.QuickCommand, 0, len(builtins)+len(stored))
	seen := make(map[string]bool, len(builtins)+len(stored))
	for i := range builtins {
		b := builtins[i]
		if ov, ok := byID[b.ID]; ok {
			out = append(out, ov)
		} else {
			cp := b
			out = append(out, &cp)
		}
		seen[b.ID] = true
	}
	for _, c := range stored {
		if !seen[c.ID] {
			out = append(out, c)
		}
	}
	return out, nil
}

// GetStoredCommand 按 ID 读取存储的命令。
func (s *Store) GetStoredCommand(id string) (*domain.QuickCommand, error) {
	row := s.db.QueryRow(`
SELECT id, builtin_key, name, group_name, template, description, os_filter,
       favorite, sort_order, read_only, sensitive, placeholders_json, version, updated_at
FROM remote_access_commands WHERE id = ?`, id)
	return scanCommand(row)
}

// SaveCommand 保存自定义快捷命令或对内置命令的用户改动。
func (s *Store) SaveCommand(c *domain.QuickCommand, expectedVersion int) (*domain.QuickCommand, error) {
	if c == nil || strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Template) == "" {
		return nil, fmt.Errorf("%w: 命令名称和模板不能为空", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(c.BuiltinKey) != "" {
		c.ID = domain.BuiltinCommandSyncID(c.BuiltinKey)
	} else if strings.TrimSpace(c.ID) == "" {
		c.ID = uuid.NewString()
	}
	if strings.TrimSpace(c.GroupName) == "" {
		c.GroupName = "自定义"
	}
	if strings.TrimSpace(c.OSFilter) == "" {
		c.OSFilter = "all"
	}
	phRaw := "[]"
	if len(c.Placeholders) > 0 {
		if b, err := json.Marshal(c.Placeholders); err == nil {
			phRaw = string(b)
		}
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var curVer int
	err = tx.QueryRow(`SELECT version FROM remote_access_commands WHERE id = ?`, c.ID).Scan(&curVer)
	if errors.Is(err, sql.ErrNoRows) {
		curVer = 1
		_, err = tx.Exec(`
INSERT INTO remote_access_commands (
	id, builtin_key, name, group_name, template, description, os_filter,
	favorite, sort_order, read_only, sensitive, placeholders_json, version, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, strings.TrimSpace(c.BuiltinKey), strings.TrimSpace(c.Name), strings.TrimSpace(c.GroupName),
			c.Template, strings.TrimSpace(c.Description), strings.TrimSpace(c.OSFilter),
			boolInt(c.Favorite), c.SortOrder, boolInt(c.ReadOnly), boolInt(c.Sensitive),
			phRaw, curVer, now,
		)
	} else if err == nil {
		if expectedVersion > 0 && curVer != expectedVersion {
			return nil, &domain.VersionConflictError{CurrentVersion: curVer}
		}
		curVer++
		_, err = tx.Exec(`
UPDATE remote_access_commands SET
	builtin_key = ?, name = ?, group_name = ?, template = ?, description = ?, os_filter = ?,
	favorite = ?, sort_order = ?, read_only = ?, sensitive = ?, placeholders_json = ?, version = ?, updated_at = ?
WHERE id = ?`,
			strings.TrimSpace(c.BuiltinKey), strings.TrimSpace(c.Name), strings.TrimSpace(c.GroupName),
			c.Template, strings.TrimSpace(c.Description), strings.TrimSpace(c.OSFilter),
			boolInt(c.Favorite), c.SortOrder, boolInt(c.ReadOnly), boolInt(c.Sensitive),
			phRaw, curVer, now, c.ID,
		)
	}
	if err != nil {
		return nil, err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: EntityCommand, entityID: c.ID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.FlushPendingSync()
	return s.GetStoredCommand(c.ID)
}

// DeleteCommand 删除自定义命令（或重置内置命令的用户覆盖），并清理分组成员关系。
func (s *Store) DeleteCommand(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var intents []syncIntent
	rows, qErr := tx.Query(`SELECT id FROM remote_access_members WHERE item_type = 'command' AND item_id = ?`, id)
	if qErr != nil {
		return qErr
	}
	for rows.Next() {
		var mid string
		if sErr := rows.Scan(&mid); sErr != nil {
			_ = rows.Close()
			return sErr
		}
		intents = append(intents, syncIntent{entityType: EntityMember, entityID: mid, deleted: true})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	intents = append(intents, syncIntent{entityType: EntityCommand, entityID: id, deleted: true})
	_, _ = tx.Exec(`DELETE FROM remote_access_members WHERE item_type = 'command' AND item_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM remote_access_commands WHERE id = ?`, id); err != nil {
		return err
	}
	if err := recordPendingTx(tx, intents...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// ReorderItem 表示批量排序请求中的单条目标与顺序值。
type ReorderItem struct {
	ID        string `json:"id"`
	SortOrder int    `json:"sort_order"`
}

// BatchReorder 在单一短写事务中批量更新设备、分组、成员或命令的排序权重，并按受影响实体分别登记同步意图。
func (s *Store) BatchReorder(entityType string, items []ReorderItem) error {
	if len(items) == 0 {
		return nil
	}
	var table string
	hasVersion := true
	switch entityType {
	case EntityDevice:
		table = "remote_access_devices"
	case EntityGroup:
		table = "remote_access_groups"
	case EntityMember:
		table = "remote_access_members"
		hasVersion = false
	case EntityCommand:
		table = "remote_access_commands"
	default:
		return fmt.Errorf("%w: 不支持的批量排序实体类型 %s", domain.ErrInvalidInput, entityType)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	var intents []syncIntent
	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			continue
		}
		var res sql.Result
		if hasVersion {
			res, err = tx.Exec("UPDATE "+table+" SET sort_order = ?, version = version + 1, updated_at = ? WHERE id = ?", it.SortOrder, now, id)
		} else {
			res, err = tx.Exec("UPDATE "+table+" SET sort_order = ?, updated_at = ? WHERE id = ?", it.SortOrder, now, id)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			intents = append(intents, syncIntent{entityType: entityType, entityID: id})
		}
	}
	if len(intents) > 0 {
		if err := recordPendingTx(tx, intents...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.FlushPendingSync()
	return nil
}

// SyncUpsertCommand 供同步引擎写入命令，不触发 outbox。
func (s *Store) SyncUpsertCommand(c *domain.QuickCommand) error {
	return s.syncUpsertCommandExec(s.db, c)
}

func (s *Store) syncUpsertCommandExec(ex sqlExecer, c *domain.QuickCommand) error {
	phRaw := "[]"
	if len(c.Placeholders) > 0 {
		if b, err := json.Marshal(c.Placeholders); err == nil {
			phRaw = string(b)
		}
	}
	updatedAt := c.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	ver := c.Version
	if ver <= 0 {
		ver = 1
	}
	_, err := ex.Exec(`
INSERT INTO remote_access_commands (
	id, builtin_key, name, group_name, template, description, os_filter,
	favorite, sort_order, read_only, sensitive, placeholders_json, version, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	builtin_key = excluded.builtin_key,
	name = excluded.name,
	group_name = excluded.group_name,
	template = excluded.template,
	description = excluded.description,
	os_filter = excluded.os_filter,
	favorite = excluded.favorite,
	sort_order = excluded.sort_order,
	read_only = excluded.read_only,
	sensitive = excluded.sensitive,
	placeholders_json = excluded.placeholders_json,
	version = remote_access_commands.version + 1,
	updated_at = excluded.updated_at`,
		c.ID, strings.TrimSpace(c.BuiltinKey), strings.TrimSpace(c.Name), strings.TrimSpace(c.GroupName),
		c.Template, strings.TrimSpace(c.Description), strings.TrimSpace(c.OSFilter),
		boolInt(c.Favorite), c.SortOrder, boolInt(c.ReadOnly), boolInt(c.Sensitive),
		phRaw, ver, updatedAt,
	)
	return err
}

// SyncDeleteCommand 供同步引擎删除命令，不触发 outbox。
func (s *Store) SyncDeleteCommand(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_commands WHERE id = ?`, id)
	return err
}

// ---------- Local-only Policy, Trust, Gateways & History ----------

// GetPolicy 读取仅本机生效的安全策略（未配置时返回严格默认策略）。
func (s *Store) GetPolicy() (domain.AccessPolicy, error) {
	def := domain.DefaultAccessPolicy()
	var raw string
	var updatedAt time.Time
	err := s.db.QueryRow(`SELECT policy_json, updated_at FROM remote_access_policy_local WHERE id = 1`).Scan(&raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var p domain.AccessPolicy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return def, err
	}
	p.Quotas = p.Quotas.Normalized()
	if p.RelayGrants == nil {
		p.RelayGrants = []domain.RelayGrant{}
	}
	if p.PolicyVersion <= 0 {
		p.PolicyVersion = 1
	}
	p.UpdatedAt = updatedAt
	return p, nil
}

// SavePolicy 更新本机安全策略并递增 PolicyVersion（用于即时撤销受影响连接与缓存）。
func (s *Store) SavePolicy(in domain.AccessPolicy) (domain.AccessPolicy, error) {
	cur, _ := s.GetPolicy()
	in.Quotas = in.Quotas.Normalized()
	if in.RelayGrants == nil {
		in.RelayGrants = []domain.RelayGrant{}
	}
	in.PolicyVersion = cur.PolicyVersion + 1
	now := time.Now().UTC()
	in.UpdatedAt = now
	raw, err := json.Marshal(in)
	if err != nil {
		return in, err
	}
	_, err = s.db.Exec(`
INSERT INTO remote_access_policy_local (id, policy_json, updated_at) VALUES (1, ?, ?)
ON CONFLICT(id) DO UPDATE SET policy_json = excluded.policy_json, updated_at = excluded.updated_at`,
		string(raw), now,
	)
	return in, err
}

// ListTrustRecords 返回本机全部主机/证书指纹及本机密钥路径覆盖记录。
func (s *Store) ListTrustRecords() ([]*domain.TrustRecord, error) {
	rows, err := s.db.Query(`
SELECT id, device_id, scope_key, protocol, endpoint, fingerprint, local_key_path_override, verified_at, updated_at
FROM remote_access_trust_local ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.TrustRecord
	for rows.Next() {
		var t domain.TrustRecord
		if err := rows.Scan(&t.ID, &t.DeviceID, &t.ScopeKey, &t.Protocol, &t.Endpoint, &t.Fingerprint, &t.LocalKeyPathOverride, &t.VerifiedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// GetTrustRecord 查找指定设备/协议/端点的本机信任记录。
func (s *Store) GetTrustRecord(deviceID, scopeKey, protocol, endpoint string) (*domain.TrustRecord, error) {
	var t domain.TrustRecord
	err := s.db.QueryRow(`
SELECT id, device_id, scope_key, protocol, endpoint, fingerprint, local_key_path_override, verified_at, updated_at
FROM remote_access_trust_local
WHERE device_id = ? AND scope_key = ? AND protocol = ? AND endpoint = ?`,
		deviceID, scopeKey, protocol, endpoint,
	).Scan(&t.ID, &t.DeviceID, &t.ScopeKey, &t.Protocol, &t.Endpoint, &t.Fingerprint, &t.LocalKeyPathOverride, &t.VerifiedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// UpsertTrustRecord 保存或更新本机主机指纹与本机密钥路径覆盖。
func (s *Store) UpsertTrustRecord(t *domain.TrustRecord) (*domain.TrustRecord, error) {
	if t == nil || strings.TrimSpace(t.DeviceID) == "" || strings.TrimSpace(t.Protocol) == "" || strings.TrimSpace(t.Endpoint) == "" {
		return nil, domain.ErrInvalidInput
	}
	if strings.TrimSpace(t.ID) == "" {
		t.ID = domain.DeterministicUUID5("trust", t.DeviceID, t.ScopeKey, t.Protocol, t.Endpoint)
	}
	now := time.Now().UTC()
	if t.VerifiedAt.IsZero() {
		t.VerifiedAt = now
	}
	t.UpdatedAt = now
	_, err := s.db.Exec(`
INSERT INTO remote_access_trust_local (id, device_id, scope_key, protocol, endpoint, fingerprint, local_key_path_override, verified_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(device_id, scope_key, protocol, endpoint) DO UPDATE SET
	fingerprint = CASE WHEN excluded.fingerprint != '' THEN excluded.fingerprint ELSE remote_access_trust_local.fingerprint END,
	local_key_path_override = CASE WHEN excluded.local_key_path_override != '' THEN excluded.local_key_path_override ELSE remote_access_trust_local.local_key_path_override END,
	verified_at = excluded.verified_at,
	updated_at = excluded.updated_at`,
		t.ID, t.DeviceID, t.ScopeKey, t.Protocol, t.Endpoint,
		strings.TrimSpace(t.Fingerprint), strings.TrimSpace(t.LocalKeyPathOverride), t.VerifiedAt, t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return s.GetTrustRecord(t.DeviceID, t.ScopeKey, t.Protocol, t.Endpoint)
}

// DeleteTrustRecord 删除指定本机信任记录（重置指纹）。
func (s *Store) DeleteTrustRecord(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_trust_local WHERE id = ?`, strings.TrimSpace(id))
	return err
}

// ListGateways 返回本机配置的 RDP 网关（guacd）列表。
func (s *Store) ListGateways() ([]*domain.GatewayConfig, error) {
	rows, err := s.db.Query(`
SELECT id, name, kind, addr, host_id, managed, version, container_name,
       idle_stop_minutes, allow_virtual_drive, tls_pin, enabled, updated_at
FROM remote_access_gateway_local ORDER BY enabled DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.GatewayConfig
	for rows.Next() {
		var g domain.GatewayConfig
		var managed, allowVD, enabled int
		if err := rows.Scan(&g.ID, &g.Name, &g.Kind, &g.Addr, &g.HostID, &managed, &g.Version,
			&g.ContainerName, &g.IdleStopMinutes, &allowVD, &g.TLSPin, &enabled, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.Managed = managed != 0
		g.AllowVirtualDrive = allowVD != 0
		g.Enabled = enabled != 0
		out = append(out, &g)
	}
	return out, rows.Err()
}

// GetGateway 读取单个网关配置。
func (s *Store) GetGateway(id string) (*domain.GatewayConfig, error) {
	var g domain.GatewayConfig
	var managed, allowVD, enabled int
	err := s.db.QueryRow(`
SELECT id, name, kind, addr, host_id, managed, version, container_name,
       idle_stop_minutes, allow_virtual_drive, tls_pin, enabled, updated_at
FROM remote_access_gateway_local WHERE id = ?`, strings.TrimSpace(id)).Scan(
		&g.ID, &g.Name, &g.Kind, &g.Addr, &g.HostID, &managed, &g.Version,
		&g.ContainerName, &g.IdleStopMinutes, &allowVD, &g.TLSPin, &enabled, &g.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	g.Managed = managed != 0
	g.AllowVirtualDrive = allowVD != 0
	g.Enabled = enabled != 0
	return &g, nil
}

// SaveGateway 创建或更新仅本机生效的网关配置。
func (s *Store) SaveGateway(g *domain.GatewayConfig) (*domain.GatewayConfig, error) {
	if g == nil || strings.TrimSpace(g.Name) == "" || strings.TrimSpace(g.Addr) == "" {
		return nil, fmt.Errorf("%w: 网关名称和地址不能为空", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(g.ID) == "" {
		g.ID = uuid.NewString()
	}
	if g.Kind == "" {
		g.Kind = "existing"
	}
	now := time.Now().UTC()
	g.UpdatedAt = now
	_, err := s.db.Exec(`
INSERT INTO remote_access_gateway_local (
	id, name, kind, addr, host_id, managed, version, container_name,
	idle_stop_minutes, allow_virtual_drive, tls_pin, enabled, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name=excluded.name, kind=excluded.kind, addr=excluded.addr, host_id=excluded.host_id,
	managed=excluded.managed, version=excluded.version, container_name=excluded.container_name,
	idle_stop_minutes=excluded.idle_stop_minutes, allow_virtual_drive=excluded.allow_virtual_drive,
	tls_pin=excluded.tls_pin, enabled=excluded.enabled, updated_at=excluded.updated_at`,
		g.ID, strings.TrimSpace(g.Name), g.Kind, strings.TrimSpace(g.Addr), strings.TrimSpace(g.HostID),
		boolInt(g.Managed), strings.TrimSpace(g.Version), strings.TrimSpace(g.ContainerName),
		g.IdleStopMinutes, boolInt(g.AllowVirtualDrive), strings.TrimSpace(g.TLSPin), boolInt(g.Enabled), now,
	)
	if err != nil {
		return nil, err
	}
	return s.GetGateway(g.ID)
}

// DeleteGateway 删除本机网关记录。
func (s *Store) DeleteGateway(id string) error {
	_, err := s.db.Exec(`DELETE FROM remote_access_gateway_local WHERE id = ?`, strings.TrimSpace(id))
	return err
}

// InsertHistoryStart 记录会话开始的脱敏审计条目（不记录命令、画面、内容与凭据）。
func (s *Store) InsertHistoryStart(h domain.HistoryEntry) error {
	if h.StartedAt.IsZero() {
		h.StartedAt = time.Now().UTC()
	}
	if h.Result == "" {
		h.Result = "running"
	}
	_, err := s.db.Exec(`
INSERT INTO remote_access_history_local (
	session_id, device_id, device_name, protocol, purpose, username, source_path,
	started_at, ended_at, duration_sec, result, error_category
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(session_id) DO UPDATE SET
	device_name=excluded.device_name, source_path=excluded.source_path,
	result=excluded.result, error_category=excluded.error_category`,
		h.SessionID, h.DeviceID, h.DeviceName, h.Protocol, h.Purpose, h.Username, h.SourcePath,
		h.StartedAt, h.EndedAt, h.DurationSec, h.Result, h.ErrorCategory,
	)
	return err
}

// FinishHistory 更新会话结束时间、持续秒数与结果。
func (s *Store) FinishHistory(sessionID, result, errorCategory string) error {
	now := time.Now().UTC()
	var started time.Time
	err := s.db.QueryRow(`SELECT started_at FROM remote_access_history_local WHERE session_id = ?`, sessionID).Scan(&started)
	if err != nil {
		return err
	}
	dur := int64(now.Sub(started).Seconds())
	if dur < 0 {
		dur = 0
	}
	_, err = s.db.Exec(`
UPDATE remote_access_history_local SET ended_at = ?, duration_sec = ?, result = ?, error_category = ?
WHERE session_id = ?`, now, dur, result, errorCategory, sessionID)
	return err
}

// MarkUnclosedHistoryInterrupted 在服务重启时把未闭合的历史记录标为异常中断。
func (s *Store) MarkUnclosedHistoryInterrupted() error {
	now := time.Now().UTC()
	_, err := s.db.Exec(`
UPDATE remote_access_history_local SET ended_at = ?, result = 'interrupted', error_category = 'server_restart'
WHERE ended_at IS NULL`, now)
	return err
}

// PurgeExpiredHistory 按结束时间清理超过保留天数的历史记录。
func (s *Store) PurgeExpiredHistory(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	res, err := s.db.Exec(`DELETE FROM remote_access_history_local WHERE ended_at IS NOT NULL AND ended_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListHistory 分页和过滤读取脱敏连接记录。
func (s *Store) ListHistory(deviceID, protocol, result string, limit, offset int) ([]domain.HistoryEntry, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var conds []string
	var args []any
	if d := strings.TrimSpace(deviceID); d != "" {
		conds = append(conds, "device_id = ?")
		args = append(args, d)
	}
	if p := strings.TrimSpace(protocol); p != "" {
		conds = append(conds, "protocol = ?")
		args = append(args, p)
	}
	if r := strings.TrimSpace(result); r != "" {
		conds = append(conds, "result = ?")
		args = append(args, r)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM remote_access_history_local`+where, args...).Scan(&total)

	qArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.Query(`
SELECT session_id, device_id, device_name, protocol, purpose, username, source_path,
       started_at, ended_at, duration_sec, result, error_category
FROM remote_access_history_local`+where+` ORDER BY started_at DESC LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]domain.HistoryEntry, 0, limit)
	for rows.Next() {
		var h domain.HistoryEntry
		var ended sql.NullTime
		if err := rows.Scan(&h.SessionID, &h.DeviceID, &h.DeviceName, &h.Protocol, &h.Purpose, &h.Username,
			&h.SourcePath, &h.StartedAt, &ended, &h.DurationSec, &h.Result, &h.ErrorCategory); err != nil {
			return nil, 0, err
		}
		if ended.Valid {
			t := ended.Time
			h.EndedAt = &t
		}
		out = append(out, h)
	}
	return out, total, rows.Err()
}

// ClearHistory 按可选范围（指定设备、指定天数之前、或全部已结束记录）手动清除连接记录。
func (s *Store) ClearHistory(deviceID string, olderThanDays int) (int64, error) {
	if d := strings.TrimSpace(deviceID); d != "" {
		res, err := s.db.Exec(`DELETE FROM remote_access_history_local WHERE device_id = ? AND ended_at IS NOT NULL`, d)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	if olderThanDays > 0 {
		return s.PurgeExpiredHistory(olderThanDays)
	}
	res, err := s.db.Exec(`DELETE FROM remote_access_history_local WHERE ended_at IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RecentDeviceIDs 从本机连接记录派生最近连接的设备 ID 列表。
func (s *Store) RecentDeviceIDs(limit int) []string {
	if limit <= 0 {
		limit = 12
	}
	rows, err := s.db.Query(`
SELECT device_id FROM remote_access_history_local
WHERE device_id != ''
GROUP BY device_id
ORDER BY MAX(started_at) DESC
LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ---------- helpers ----------

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDevice(r rowScanner) (*domain.RemoteDevice, error) {
	var d domain.RemoteDevice
	var fav int
	err := r.Scan(
		&d.ID, &d.Identity.ControlURL, &d.Identity.NetworkID, &d.Identity.AccountScope,
		&d.Identity.TargetKind, &d.Identity.TargetKey,
		&d.Alias, &fav, &d.SortOrder, &d.Notes, &d.SubnetCIDR, &d.OSHint,
		&d.Version, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	d.Favorite = fav != 0
	return &d, nil
}

func scanProfile(r rowScanner) (*domain.ConnectionProfile, error) {
	var p domain.ConnectionProfile
	var useTmux, readOnly, saveCred, sealed int
	var prefRaw, secretEnc string
	err := r.Scan(
		&p.ID, &p.DeviceID, &p.Name, &p.Purpose, &p.Protocol, &p.Username, &p.Domain, &p.Port,
		&p.AuthType, &p.HostRefID, &p.SSHKeyRefID, &p.OpenMode, &useTmux, &p.TmuxSessionName,
		&readOnly, &saveCred, &sealed, &prefRaw, &p.Version, &p.CreatedAt, &p.UpdatedAt, &secretEnc,
	)
	if err != nil {
		return nil, err
	}
	p.UseTmux = useTmux != 0
	p.ReadOnly = readOnly != 0
	p.SaveCredential = saveCred != 0
	p.CredentialSealed = sealed != 0
	p.HasSavedSecret = strings.TrimSpace(secretEnc) != ""
	if strings.TrimSpace(prefRaw) != "" && prefRaw != "{}" {
		var m map[string]any
		if json.Unmarshal([]byte(prefRaw), &m) == nil {
			p.Preferences = m
		}
	}
	return &p, nil
}

func scanCommand(r rowScanner) (*domain.QuickCommand, error) {
	var c domain.QuickCommand
	var fav, ro, sens int
	var phRaw string
	err := r.Scan(
		&c.ID, &c.BuiltinKey, &c.Name, &c.GroupName, &c.Template, &c.Description, &c.OSFilter,
		&fav, &c.SortOrder, &ro, &sens, &phRaw, &c.Version, &c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	c.Favorite = fav != 0
	c.ReadOnly = ro != 0
	c.Sensitive = sens != 0
	if strings.TrimSpace(phRaw) != "" && phRaw != "[]" {
		_ = json.Unmarshal([]byte(phRaw), &c.Placeholders)
	}
	return &c, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
