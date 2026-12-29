package events

import (
	wbactivity "github.com/tp-life/workbench/activity"
)

// Persisted 接收 ev（Event），返回是否将消息写入活动流，无错误。
// 模块间的失效事件仅用于通知订阅者，宿主按公开名称排除，不依赖提供者的类型。
func Persisted(ev Event) bool {
	switch ev.Type {
	case TypeTaskStarted, TypeTaskProgress, TypeConnectorDetail, TypeScheduleChanged, TypeNotesChanged, TypeRSSChanged, TypeProjectsChanged, TypeMarketChanged, TypeHostsChanged, TypePreferencesChanged,
		TypeFeaturesChanged, TypeWarningsChanged, TypeHotChanged, TypePracticeChanged, TypeCodelabChanged, TypeDevtoolsChanged, TypeGitHubChanged, TypePluginsChanged, TypePluginsKVChanged, TypeModuleDataChanged, TypeTodosChanged, TypeHolidaysChanged, TypeConnectorsChanged, TypeBooksChanged, TypeFrpChanged, TypeTailscaleChanged, TypeCollectChanged, TypeAssetsChanged,
		"notes.purged", "notes.refs_changed", "projects.deleted", "deploy.host_deleted":
		return false
	case TypeSyncStatus:
		// Routine sync ticks are live-only; warnings (quota >= 80%) and errors go to the activity feed.
		return ev.Severity == SeverityWarn || ev.Severity == SeverityError
	case TypeConnectorStatus:
		cs, _ := ev.Payload.(ConnectorStatus)
		// Startup checks (unknown → ok) and "unknown" itself are noise, not activity.
		if cs.State != "ok" && cs.State != "error" {
			return false
		}
		if cs.State == "ok" && (cs.Prev == "" || cs.Prev == "unknown" || cs.Prev == "disabled") {
			return false
		}
	}
	return true
}

// DecorateActivity puts the flagship's typed payloads on SSE frames under the keys web/src reads
// ("connector", "plugin"); other payloads stay server-side (activity.Hub.Decorate).
func DecorateActivity(ev Event, m *wbactivity.Message) {
	switch d := ev.Payload.(type) {
	case ConnectorStatus:
		m.Extra = map[string]any{"connector": &d}
	case PluginChange:
		m.Extra = map[string]any{"plugin": &d}
	}
}
