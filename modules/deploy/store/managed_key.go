// 主机只持有托管密钥的稳定标识。部署负责检查绑定，密钥内容和账号解绑由宿主密钥库独立管理。
package deploystore

import (
	"errors"
	"fmt"
	"strings"
)

// checkManagedBinding 接收 old（原主机，创建时为空）与 in（拟写入的主机参数），返回引用无效或密钥库不可用错误。
// 调用者持有本机绑定锁。只校验新增或变更的目标，保留离线设备带来的悬空标识，允许编辑其他字段。
func (s *Store) checkManagedBinding(old *Host, in HostInput) error {
	if in.AuthType != "managed_key" {
		return nil
	}
	id := strings.TrimSpace(in.SSHKeyID)
	if old != nil && old.AuthType == "managed_key" && old.SSHKeyID == id {
		return nil
	}
	if id == "" {
		return errors.New("请选择托管密钥")
	}
	if s.hooks.ManagedKeyExists == nil {
		return errors.New("密钥库不可用，无法验证新的托管密钥")
	}
	// 只查询标识是否存在。关闭凭据同步后，本机可能只有密钥元信息，不能用能否读取明文判断引用有效性。
	present, err := s.hooks.ManagedKeyExists(id)
	if err != nil {
		return errors.New("无法核对托管密钥，请稍后重试")
	}
	if !present {
		return errors.New("所选托管密钥不存在，请重新选择")
	}
	return nil
}

// DeleteSSHKey 接收 id（string，托管密钥标识），返回使用中、引用查询或密钥库删除错误。
// 只在本地用户明确操作时执行。跨设备合入按弱引用处理，不能替其他设备删除主机或登记出站。
func (s *Store) DeleteSSHKey(id string) error {
	if strings.TrimSpace(id) == "" || s.hooks.DeleteManagedKey == nil {
		return errors.New("无法删除托管密钥，请检查密钥库")
	}
	// 同一宿主的所有部署仓储共用绑定锁，覆盖查询与密钥库提交。对象所有者各自执行 SQL，
	// 不能持有主机查询的行集再调用单连接密钥库。其他进程或离线设备仍可能带来悬空引用。
	s.hooks.ManagedKeyMu.Lock()
	defer s.hooks.ManagedKeyMu.Unlock()
	var usedBy string
	var count int
	err := s.db.QueryRow(`SELECT count(*),coalesce(group_concat(name,'、'),'') FROM
        (SELECT name FROM hosts WHERE ssh_key_id=? AND auth_type='managed_key' ORDER BY name,id)`, id).Scan(&count, &usedBy)
	if err != nil {
		return errors.New("无法核对主机对托管密钥的引用，已停止删除")
	}
	if count > 0 {
		return fmt.Errorf("无法删除，以下机器正在使用该托管密钥（%s），请先更改它们的认证方式", usedBy)
	}
	return s.hooks.DeleteManagedKey(id)
}
