package remoteaccess

import wbsyncer "github.com/tp-life/workbench/syncer"

// TypeRemoteAccessChanged 在远端同步合入或本地档案配置变更时发布，触发工作区、首页与搜索刷新。
const TypeRemoteAccessChanged = "remote-access.changed"

// TypeSessionChanged 与 TypeTransferChanged 为仅本机生效的运行态事件。
const (
	TypeSessionChanged  = "remote-access.session_changed"
	TypeTransferChanged = "remote-access.transfer_changed"
)

var _ wbsyncer.MetaProvider = (*Module)(nil)

// SyncMeta 声明远程访问独立同步模块的设置目录元数据（默认不勾选、非本机专属、无 Blob 通道）。
func (m *Module) SyncMeta() wbsyncer.ModuleMeta {
	return wbsyncer.ModuleMeta{
		Title:          "远程访问",
		DefaultEnabled: false,
		PerMachine:     false,
		BlobChannel:    false,
	}
}

// SyncRefreshEvents 声明同步合入后的前端刷新事件。
func (m *Module) SyncRefreshEvents() []wbsyncer.RefreshEvent {
	return []wbsyncer.RefreshEvent{
		{Type: TypeRemoteAccessChanged, Summary: "同步更新远程访问设备与连接档案"},
	}
}
