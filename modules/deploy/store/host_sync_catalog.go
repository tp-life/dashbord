// 部署模块独占机器通道。模块单独装配与宿主直接注册适配器时，共用同一份显示信息和刷新协议。
package deploystore

import "github.com/tp-life/workbench/syncer"

// HostSyncCatalog 不保存配置或凭据。通道标识由适配器提供，用户选择和显示顺序由宿主按原标识维护。
type HostSyncCatalog struct{}

// SyncMeta 无参数，返回机器通道的设置项，无错误。历史通道默认不勾选，不能因迁移注册位置扩大上传范围。
func (HostSyncCatalog) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "机器与脚本"}
}

// SyncRefreshEvents 无参数，返回远端合入后发布的事件，无错误。每次返回独立列表，避免不同宿主共享可变状态。
func (HostSyncCatalog) SyncRefreshEvents() []syncer.RefreshEvent {
	return []syncer.RefreshEvent{{Type: "hosts.changed", Summary: "同步更新机器与脚本"}}
}

// HostsSyncAdapter 无参数，返回持有当前仓储的机器适配器，无错误。
// 复用已注册仓储的主机授权、密钥操作及事件钩子，不能在同步阶段绕开模块另建仓储。
func (s *Store) HostsSyncAdapter() syncer.Adapter {
	return NewHostsAdapter(s)
}

// DeploymentPartitionV1 无参数，返回历史实例分区的版本化提供者，无错误。
// 仅向宿主组合根提供内核记录协议。实例沿用原有通道，绝不经机器通道重复导出或登记。
func (a *HostsAdapter) DeploymentPartitionV1() *DeploymentSyncV1 {
	return &DeploymentSyncV1{st: a.st}
}
