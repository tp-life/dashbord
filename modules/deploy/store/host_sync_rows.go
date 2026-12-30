// 主机同步只读取机器自有的便携字段，不装配跳板、托管私钥、磁盘路径覆盖或探测缓存。
package deploystore

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// 主机档案导出不需要运行态数据。凭据权限关闭时由查询直接排除密文，托管认证始终只保留引用。
const portableHostSelect = `SELECT id,name,group_name,host,port,username,auth_type,key_path,ssh_key_id,
    use_ssh_pass_for_sudo,jump_host_id,via_proxy,host_key_fp,created_at,
    CASE WHEN ?1 THEN password_enc ELSE '' END,
    CASE WHEN ?1 AND auth_type='key_content' THEN key_content_enc ELSE '' END,
    CASE WHEN ?1 THEN sudo_password_enc ELSE '' END FROM hosts`

// scanPortableHost 接收 row（scanner，当前行），返回便携机器投影和扫描或凭据解密错误。
// 读取只依赖单条查询快照，不持有额外数据库连接。损坏凭据必须中断备份，不能按空密码传播。
func (s *Store) scanPortableHost(row scanner) (Host, error) {
	var h Host
	var password, key, sudo string
	err := row.Scan(&h.ID, &h.Name, &h.GroupName, &h.Host, &h.Port, &h.Username, &h.AuthType, &h.KeyPath, &h.SSHKeyID,
		&h.UseSSHPassForSudo, &h.JumpHostID, &h.ViaProxy, &h.HostKeyFP, &h.CreatedAt, &password, &key, &sudo)
	if err != nil {
		return Host{}, err
	}
	for _, field := range []struct {
		encrypted string
		dest      *string
	}{{password, &h.Password}, {key, &h.KeyContent}, {sudo, &h.SudoPassword}} {
		if field.encrypted == "" {
			continue
		}
		if *field.dest, err = s.cipher.Decrypt(field.encrypted); err != nil {
			return Host{}, errors.New("机器凭据无法解密，已停止同步或备份")
		}
	}
	return h, nil
}

// portableHosts 接收 include（bool，凭据权限），返回同一快照中的所有主机或查询、解密错误。
// 只读查询保持与管理列表一致的排序，无需写事务。先关闭游标，调用者再读取脚本与快捷设置。
func (s *Store) portableHosts(include bool) ([]Host, error) {
	rows, err := s.db.Query(portableHostSelect+" ORDER BY group_name,name,id", include)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hosts []Host
	for rows.Next() {
		h, err := s.scanPortableHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

// hostRecord 接收 h（Host，便携档案）和 include（bool，凭据权限），返回协议正文及规范化摘要，无外部错误。
// 与单条冲突裁决共用相同结构，防止设备的权限差异把运行时私钥或未授权密码带入冲突副本。
func hostRecord(h Host, include bool) syncer.ChangeRecord {
	p := hostPayload{Name: h.Name, GroupName: h.GroupName, Host: h.Host, Port: h.Port, Username: h.Username, AuthType: h.AuthType,
		KeyPath: normalizeKeyPath(h.KeyPath), SSHKeyID: h.SSHKeyID, UseSSHPassForSudo: h.UseSSHPassForSudo,
		JumpHostID: h.JumpHostID, ViaProxy: h.ViaProxy, HostKeyFP: h.HostKeyFP, CreatedAt: h.CreatedAt.UTC().Truncate(time.Second)}
	if include {
		p.HasSecrets = true
		p.Password, p.SudoPassword = h.Password, h.SudoPassword
		if h.AuthType == "key_content" {
			p.KeyContent = h.KeyContent
		}
	}
	raw, hash := syncer.MarshalAndHash(p)
	return syncer.ChangeRecord{EntityType: "host", EntityID: h.ID, Payload: raw, Hash: hash}
}

// decodeHostPayload 接收 raw（json.RawMessage，远端档案）和 allow（bool，本机凭据权限），返回授权后的载荷或解析错误。
// 在生成冲突正文、恢复或落库之前统一裁剪，旧设备附带的托管私钥也不能进入当前设备的冲突记录。
func decodeHostPayload(raw json.RawMessage, allow bool) (hostPayload, error) {
	var p hostPayload
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Host) == "" {
		return hostPayload{}, errors.New("机器同步记录缺少有效地址或格式损坏")
	}
	if !allow || !p.HasSecrets {
		p.HasSecrets = false
		p.Password, p.SudoPassword, p.KeyContent = "", "", ""
	}
	if p.AuthType != "key_content" {
		p.KeyContent = ""
	}
	return p, nil
}

// label 无参数，返回机器名称或地址作为冲突标题，不包含凭据，无错误。
func (p hostPayload) label() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Host
}

// row 接收 id（string，协议稳定标识），返回已裁剪的主机写入参数，无外部错误。
func (p hostPayload) row(id string) HostSyncRow {
	return HostSyncRow{ID: id, Name: p.Name, GroupName: p.GroupName, Host: p.Host, Port: p.Port, Username: p.Username, AuthType: p.AuthType,
		KeyPath: p.KeyPath, SSHKeyID: p.SSHKeyID, UseSSHPassForSudo: p.UseSSHPassForSudo, JumpHostID: p.JumpHostID, ViaProxy: p.ViaProxy,
		HostKeyFP: p.HostKeyFP, Password: p.Password, KeyContent: p.KeyContent, SudoPassword: p.SudoPassword, CreatedAt: p.CreatedAt}
}
