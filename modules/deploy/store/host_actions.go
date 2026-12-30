// 本模块通过内核密封设置接口持久化机器快捷偏好，按机器同步通道登记。
package deploystore

import (
	"encoding/json"
	"errors"
	"strings"

	deploymodel "dashbord/modules/deploy/model"
)

// HostActionsPrefsKey 是设备间共用的快捷操作设置键，协议实体标识固定为 default。
const HostActionsPrefsKey = "host_actions_prefs"

// GetHostActionsPrefs 无参数，返回本机快捷设置或读取、解密、格式错误。
// 单键读取无需事务。只对未设置的设备提供默认值，损坏数据不能进入安全副本。
func (s *Store) GetHostActionsPrefs() (deploymodel.HostActionsPrefs, error) {
	// 宿主打开数据库时已将旧密文转换为内核格式，业务层不直接读设置表。
	plain, found, err := s.wb.GetSealedSetting(HostActionsPrefsKey)
	if err != nil {
		return deploymodel.DefaultHostActionsPrefs(), err
	}
	if !found || strings.TrimSpace(plain) == "" {
		return deploymodel.DefaultHostActionsPrefs(), nil
	}
	var parsed *deploymodel.HostActionsPrefs
	if err := json.Unmarshal([]byte(plain), &parsed); err != nil {
		return deploymodel.HostActionsPrefs{}, err
	}
	if parsed == nil {
		return deploymodel.HostActionsPrefs{}, errors.New("机器快捷偏好不能为 null")
	}
	return deploymodel.NormalizeHostActionsPrefs(*parsed), nil
}

// SaveHostActionsPrefs 接收 in（deploymodel.HostActionsPrefs，用户设置），返回规范化设置与存储或登记错误。
// 单键保存由内核串行写入，登记失败时本机设置已经生效。
func (s *Store) SaveHostActionsPrefs(in deploymodel.HostActionsPrefs) (deploymodel.HostActionsPrefs, error) {
	norm, err := s.putHostActionsPrefs(in)
	if err != nil {
		return norm, err
	}
	return norm, s.wb.RecordSyncChange(SyncModHosts, "host_actions_prefs", "default", false)
}

// SyncSaveHostActionsPrefs 接收 in（deploymodel.HostActionsPrefs，远端偏好），返回写入错误，不登记出站。
func (s *Store) SyncSaveHostActionsPrefs(in deploymodel.HostActionsPrefs) error {
	_, err := s.putHostActionsPrefs(in)
	return err
}

// putHostActionsPrefs 接收 in（deploymodel.HostActionsPrefs，待保存偏好），返回规范化结果与编码或密封写入错误。
// 单键由内核独立提交，不在部署事务内借用第二个连接。
func (s *Store) putHostActionsPrefs(in deploymodel.HostActionsPrefs) (deploymodel.HostActionsPrefs, error) {
	norm := deploymodel.NormalizeHostActionsPrefs(in)
	raw, err := json.Marshal(norm)
	if err != nil {
		return norm, err
	}
	return norm, s.wb.SyncPutSealedSetting(HostActionsPrefsKey, string(raw))
}

// GetHostActionsSettings 无参数，返回用户偏好、当前设备开关与有效菜单，读取偏好失败时返回错误。
// 配置和开关只用于显示，不形成执行许可。先结束偏好读取，再查询连接器，避免嵌套占用宿主的单个连接。
// 不持有跨来源事务。开关随设备变化，不能写入偏好、出站或备份。
func (s *Store) GetHostActionsSettings() (*deploymodel.HostActionsSettings, error) {
	prefs, err := s.GetHostActionsPrefs()
	if err != nil {
		return nil, err
	}
	states := make(map[string]bool)
	for _, key := range deploymodel.HostExtensionKeys {
		id := deploymodel.HostExtensionConnectors[key]
		// 内置扩展不依赖连接器。共用连接器的多个入口在一次展示中使用同一份状态。
		if _, seen := states[id]; id == "" || seen {
			continue
		}
		states[id] = s.hooks.ConnectorEnabled != nil && s.hooks.ConnectorEnabled(id)
	}
	return &deploymodel.HostActionsSettings{
		Prefs: prefs, ConnectorStates: states,
		EffectiveExtensions: deploymodel.ResolveHostExtensionVisibility(prefs, states),
	}, nil
}
