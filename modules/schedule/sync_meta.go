package schedule

import wbsyncer "github.com/tp-life/workbench/syncer"

var _ wbsyncer.MetaProvider = (*Module)(nil)

// SyncMeta implements syncer.MetaProvider: the sync settings catalog entry (the host sets ID and
// display order).
func (m *Module) SyncMeta() wbsyncer.ModuleMeta {
	return wbsyncer.ModuleMeta{Title: "日程与待办", DefaultEnabled: true}
}

// SyncRefreshEvents implements syncer.MetaProvider: published after remote changes were merged so
// open pages reload (AGENTS.md §1.2 #7).
func (m *Module) SyncRefreshEvents() []wbsyncer.RefreshEvent {
	return []wbsyncer.RefreshEvent{
		{Type: "schedule.changed", Summary: "同步更新日程"},
		{Type: "todos.changed", Summary: "同步更新待办"},
	}
}
