package notes

import wbsyncer "github.com/tp-life/workbench/syncer"

var _ wbsyncer.MetaProvider = (*Module)(nil)

// SyncMeta 无参返回同步目录元信息，声明可选的加密附件通道，无读写错误。
func (m *Module) SyncMeta() wbsyncer.ModuleMeta {
	return wbsyncer.ModuleMeta{Title: "笔记", DefaultEnabled: true, BlobChannel: true}
}

// SyncRefreshEvents implements syncer.MetaProvider: published after remote changes were merged so
// open pages reload (AGENTS.md §1.2 #7).
func (m *Module) SyncRefreshEvents() []wbsyncer.RefreshEvent {
	return []wbsyncer.RefreshEvent{
		{Type: "notes.changed", Summary: "同步更新笔记"},
	}
}
