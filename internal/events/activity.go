package events

import (
	wbactivity "github.com/tp-life/workbench/activity"

	deploycontract "dashbord/modules/deploy/contract"
	notescontract "dashbord/modules/notes/contract"
	projectscontract "dashbord/modules/projects/contract"
)

// Persisted is the flagship activity-feed policy for the kernel hub (activity.Hub.Persist):
// *.changed refreshes and task start/progress are live-only, routine sync ticks too; connector
// health flips are recorded only when they are real transitions.
func Persisted(ev Event) bool {
	switch ev.Type {
	case TypeTaskStarted, TypeTaskProgress, TypeConnectorDetail, TypeScheduleChanged, TypeNotesChanged, TypeRSSChanged, TypeProjectsChanged, TypeMarketChanged, TypeHostsChanged, TypePreferencesChanged,
		TypeFeaturesChanged, TypeWarningsChanged, TypeHotChanged, TypePracticeChanged, TypeCodelabChanged, TypeDevtoolsChanged, TypeGitHubChanged, TypePluginsChanged, TypePluginsKVChanged, TypeModuleDataChanged, TypeTodosChanged, TypeHolidaysChanged, TypeConnectorsChanged, TypeBooksChanged, TypeFrpChanged, TypeTailscaleChanged, TypeCollectChanged, TypeAssetsChanged,
		notescontract.EventPurged, notescontract.EventRefsChanged, projectscontract.EventDeleted, deploycontract.EventHostDeleted: // module-to-module notices, not user activity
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
