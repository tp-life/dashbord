// Package events aliases the Workbench Kernel event bus (pkg/workbench/events) and defines
// flagship Dashbord's domain event types and payload structs.
//
// Because Bus, Event, Link, Task, Handler, and Delivery are Go type aliases for pkg/workbench/events,
// compiled modules (modules/*) and flagship internal packages share one single Bus instance with
// zero bridging or payload conversion.
package events

import (
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/localsvc"
	wbevents "github.com/tp-life/dashbord/pkg/workbench/events"
)

// Core event bus types and constructors (re-exported from pkg/workbench/events).
type (
	Bus      = wbevents.Bus
	Event    = wbevents.Event
	Link     = wbevents.Link
	Task     = wbevents.Task
	Handler  = wbevents.Handler
	Delivery = wbevents.Delivery
)

var (
	New       = wbevents.New
	TaskEvent = wbevents.TaskEvent
)

// Module event payloads owned by compiled modules (aliased here for existing flagship callers).
type (
	HeadscaleInstalled = hostmodel.HeadscaleInstalled
	NodeDeployed       = hostmodel.NodeDeployed
	ServiceState       = localsvc.ServiceState
)

// Core event type constants re-exported from pkg/workbench/events.
const (
	TypeTaskStarted       = wbevents.TypeTaskStarted
	TypeTaskProgress      = wbevents.TypeTaskProgress
	TypeTaskFinished      = wbevents.TypeTaskFinished
	TypePluginsChanged    = wbevents.TypePluginsChanged
	TypePluginsKVChanged  = wbevents.TypePluginsKVChanged
	TypeModuleDataChanged = wbevents.TypeModuleDataChanged
	TypeFeaturesChanged   = wbevents.TypeFeaturesChanged
	TypeSyncStatus        = wbevents.TypeSyncStatus
	TypeSyncConflict      = wbevents.TypeSyncConflict
	TypeSyncPending       = wbevents.TypeSyncPending
	TypeSyncModuleChanged = wbevents.TypeSyncModuleChanged
)

// Severities of an event as shown in the activity feed.
const (
	SeverityInfo  = wbevents.SeverityInfo
	SeverityOK    = wbevents.SeverityOK
	SeverityWarn  = wbevents.SeverityWarn
	SeverityError = wbevents.SeverityError
)

// Flagship domain event types.
const (
	TypeHeadscaleInstalled = hostmodel.TypeHeadscaleInstalled
	TypeNodeDeployed       = hostmodel.TypeNodeDeployed
	TypeConnectorStatus    = "connector.status"
	// TypeConnectorDetail is published when an integration's state changes in a way its health
	// state does not show (e.g. Tailscale NeedsLogin -> Running). Live-only. Source is the ID.
	TypeConnectorDetail = "connector.detail"
	TypeServiceState    = localsvc.TypeServiceState

	// Schedule & notebook. *.changed are live-only (other tabs and the workbench refresh);
	// reminders and publish results go to the activity feed.
	TypeScheduleReminder = "schedule.reminder"
	TypeScheduleChanged  = "schedule.changed"
	TypeNotesChanged     = "notes.changed"
	// TypeTodosChanged accompanies schedule.changed for todo writes, so plugins holding only
	// todos:read can follow todos without schedule events (live-only, never in the activity feed).
	TypeTodosChanged       = "todos.changed"
	TypeNotePublished      = "notes.published"
	TypeProjectsChanged    = "projects.changed"
	TypeRSSChanged         = "rss.changed"
	TypeMarketChanged      = "market.changed"
	TypeMarketAlert        = "market.alert"
	TypeHostsChanged       = "hosts.changed"
	TypePreferencesChanged = "preferences.changed"
	TypeHolidaysChanged    = "holidays.changed"
	TypeWarningsChanged    = "warnings.changed"
	TypeHotChanged         = "hot.changed"
	TypePracticeChanged    = "practice.changed"
	TypeCodelabChanged     = "codelab.changed"
	TypeDevtoolsChanged    = "devtools.changed"
	TypeGitHubChanged      = "github.changed"
	TypeCollectChanged     = "collect.changed"
	TypeAssetsChanged      = "assets.changed"
	TypeBooksChanged       = "books.changed"
	TypeFrpChanged         = "frp.changed"
	TypeTailscaleChanged   = "tailscale.changed"
	TypeTailscaleAlert     = "tailscale.alert"

	// Frontend plugins & dynamic external connectors.
	TypePluginNotify      = "plugin.notify"
	TypePluginActivity    = "plugin.activity"
	TypeConnectorsChanged = "connectors.changed"

	// Flagship sync preview event.
	TypeSyncProxydPending = "sync.proxyd_pending"
)

// PluginChange is the payload of plugins.changed / plugins.kv_changed / module_data.changed /
// connectors.changed. An empty ID means "every item may have changed" (e.g. after a sync pull).
type PluginChange struct {
	ID          string   `json:"id,omitempty"`
	Keys        []string `json:"keys,omitempty"`
	Source      string   `json:"source,omitempty"` // local | sync
	Origin      string   `json:"origin,omitempty"` // browser tab that made the change
	ReloadNonce int64    `json:"reload_nonce,omitempty"`
	// Popup asks the browser to raise a toast (plugin.notify).
	Popup bool `json:"popup,omitempty"`
}

// ConnectorStatus is published when a connector's health state changes.
type ConnectorStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Prev    string `json:"prev,omitempty"`
	Message string `json:"message,omitempty"`
}
