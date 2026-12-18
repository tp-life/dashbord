// Package events is an in-process event bus that links modules without coupling them: a module
// publishes what happened (e.g. "Headscale installed"), other modules subscribe and react.
//
// Delivery is asynchronous, one goroutine per handler with a timeout; a failing or slow subscriber
// never affects the publisher or other subscribers. Every delivery is recorded in a bounded log so
// the UI can show why an integration changed something.
package events

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// Event types. Payload types are declared below so publishers and subscribers share one contract.
const (
	TypeHeadscaleInstalled = "headscale.installed"
	TypeNodeDeployed       = "node.deployed"
	TypeConnectorStatus    = "connector.status"
	// TypeConnectorDetail is published when an integration's state changes in a way its health
	// state does not show (e.g. Tailscale NeedsLogin → Running). Live-only: it refreshes the
	// workbench summary and to-dos but is not written to the activity feed. Source is the ID.
	TypeConnectorDetail = "connector.detail"

	// Background task lifecycle (deploy, init, build, install); see Task.
	TypeTaskStarted  = "task.started"
	TypeTaskProgress = "task.progress"
	TypeTaskFinished = "task.finished"
	// TypeServiceState is published when a managed local service changes state; see ServiceState.
	TypeServiceState = "local.service.state"

	// Schedule & notebook. *.changed are live-only (other tabs and the workbench refresh);
	// reminders and publish results go to the activity feed.
	TypeScheduleReminder = "schedule.reminder"
	TypeScheduleChanged  = "schedule.changed"
	TypeNotesChanged     = "notes.changed"
	// TypeTodosChanged accompanies schedule.changed for todo writes, so plugins holding only
	// todos:read can follow todos without schedule events (live-only, never in the activity feed).
	TypeTodosChanged  = "todos.changed"
	TypeNotePublished = "notes.published"
	// TypeRSSChanged is live-only: feeds were refreshed or articles changed state.
	// TypeProjectsChanged is a live-only notice that the 项目 list changed.
	TypeProjectsChanged = "projects.changed"
	TypeRSSChanged      = "rss.changed"
	// TypeMarketChanged is a live-only notice that the 行情 watchlist or settings changed.
	TypeMarketChanged = "market.changed"
	// TypeMarketAlert is a fired 行情 price alert (goes to the activity feed).
	TypeMarketAlert = "market.alert"
	// TypeHostsChanged is a live-only notice that hosts, SSH keys, init scripts, or host quick-action prefs changed.
	TypeHostsChanged = "hosts.changed"
	// TypePreferencesChanged is a live-only notice that global preferences or integration configs changed.
	TypePreferencesChanged = "preferences.changed"
	// TypeHolidaysChanged is a live-only notice that newer public holiday data was downloaded.
	TypeHolidaysChanged = "holidays.changed"
	// TypeFeaturesChanged is a live-only notice that per-device feature switches changed.
	TypeFeaturesChanged = "features.changed"
	// TypeWarningsChanged is a live-only notice that self-warnings or warning events changed.
	TypeWarningsChanged = "warnings.changed"
	// TypeHotChanged is a live-only notice that hot radar sources, keywords, or snapshots changed.
	TypeHotChanged = "hot.changed"
	// TypePracticeChanged is a live-only notice that practice attempts, cards, lists, or interviews changed.
	TypePracticeChanged = "practice.changed"
	TypeCodelabChanged  = "codelab.changed"
	TypeDevtoolsChanged = "devtools.changed"
	// TypeGitHubChanged is a live-only notice that stars, their tags or the GitHub inbox changed.
	TypeGitHubChanged = "github.changed"
	// TypeCollectChanged is a live-only notice that 收藏 items, tags or files changed.
	TypeCollectChanged = "collect.changed"
	// TypeAssetsChanged is a live-only notice that 素材中心 sources, items, tags, collections or markers changed.
	TypeAssetsChanged = "assets.changed"
	// TypeBooksChanged is a live-only notice that 书架 books, annotations, progress, stats or files changed.
	TypeBooksChanged = "books.changed"
	// TypeFrpChanged is a live-only notice that FRP servers, clients, or tunnels changed.
	TypeFrpChanged = "frp.changed"
	// TypeTailscaleChanged is a live-only notice that Tailscale/Headscale control profiles or state changed.
	TypeTailscaleChanged = "tailscale.changed"
	// TypeTailscaleAlert is a persisted activity notice (e.g. Tailscale dropped from Running).
	TypeTailscaleAlert = "tailscale.alert"

	// Frontend plugins. *.changed are live-only: the plugin list / a plugin's KV changed (locally,
	// from another tab or from sync). plugin.notify and plugin.activity go to the activity feed.
	TypePluginsChanged   = "plugins.changed"
	TypePluginsKVChanged = "plugins.kv_changed"
	// TypeModuleDataChanged is live-only: Tier 2 structured collections (`module_records`) changed
	// locally or from sync. Data is a PluginChange whose ID is the owning module/plugin ID ("" = all)
	// and Keys lists "<collection>" or "<collection>/<recordId>".
	TypeModuleDataChanged = "module_data.changed"
	TypePluginNotify      = "plugin.notify"
	TypePluginActivity    = "plugin.activity"

	// TypeConnectorsChanged is live-only: the dynamic external connector list, a connector's local
	// state or its cached manifest changed (locally or from sync). Data is a PluginChange whose ID is
	// the connector ID ("" = reload everything) and ReloadNonce its new UI nonce.
	TypeConnectorsChanged = "connectors.changed"

	// Multi-device sync & backup events.
	TypeSyncStatus        = "sync.status"
	TypeSyncConflict      = "sync.conflict"
	TypeSyncProxydPending = "sync.proxyd_pending"
)

// Severities of an event as shown in the activity feed.
const (
	SeverityInfo  = "info"
	SeverityOK    = "ok"
	SeverityWarn  = "warn"
	SeverityError = "error"
)

// Link points at a place in the web UI (#module/tab, optional entity reference).
type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// Task describes a background task for the task tray. It never carries logs or credentials.
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`   // deploy | init | build | install
	Module     string     `json:"module"` // module that owns the task
	Title      string     `json:"title"`
	Status     string     `json:"status"` // running | success | error | cancelled
	Stage      string     `json:"stage,omitempty"`
	Message    string     `json:"message,omitempty"`
	Link       *Link      `json:"link,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ServiceState is published by the local services module on a state change.
type ServiceState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	From    string `json:"from"`
	To      string `json:"to"`
	Message string `json:"message,omitempty"`
}

// TaskEvent builds the event for a task lifecycle step (type derived from status and started).
func TaskEvent(t Task, started bool) Event {
	ev := Event{Source: t.Module, Data: t, Link: t.Link}
	switch {
	case started:
		ev.Type, ev.Severity, ev.Summary = TypeTaskStarted, SeverityInfo, t.Title+" 已开始"
	case t.Status == "running":
		ev.Type, ev.Severity, ev.Summary = TypeTaskProgress, SeverityInfo, t.Title
	default:
		ev.Type = TypeTaskFinished
		switch t.Status {
		case "success":
			ev.Severity, ev.Summary = SeverityOK, t.Title+" 已完成"
		case "cancelled":
			ev.Severity, ev.Summary = SeverityWarn, t.Title+" 已中止"
		default:
			ev.Severity, ev.Summary = SeverityError, t.Title+" 失败"
		}
		ev.Detail = t.Message
	}
	return ev
}

// PluginChange is the payload of plugins.changed / plugins.kv_changed. An empty ID means "every
// plugin may have changed" (e.g. after a sync pull).
type PluginChange struct {
	ID          string   `json:"id,omitempty"`
	Keys        []string `json:"keys,omitempty"`
	Source      string   `json:"source,omitempty"` // local | sync
	Origin      string   `json:"origin,omitempty"` // browser tab that made the change
	ReloadNonce int64    `json:"reload_nonce,omitempty"`
	// Popup asks the browser to raise a toast (plugin.notify).
	Popup bool `json:"popup,omitempty"`
}

// HeadscaleInstalled is published by the deploy module after a successful Headscale install.
type HeadscaleInstalled struct {
	HostID         string `json:"host_id"`
	HostName       string `json:"host_name"`
	Domain         string `json:"domain"`
	ServerURL      string `json:"server_url"`
	MagicDNSSuffix string `json:"magic_dns_suffix,omitempty"`
	User           string `json:"user,omitempty"` // initial user created by the install, if any
}

// NodeDeployed is published after a self-hosted proxy node was installed on a host.
type NodeDeployed struct {
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	ShareLink string `json:"-"` // contains credentials; never logged or serialized
}

// ConnectorStatus is published when a connector's health state changes.
type ConnectorStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Prev    string `json:"prev,omitempty"`
	Message string `json:"message,omitempty"`
}

// Event is one published occurrence. Summary/Detail are user-facing text and must never contain
// credentials; Data is the typed payload for subscribers and is never serialized generically.
type Event struct {
	Type     string    `json:"type"`
	Source   string    `json:"source"`
	Summary  string    `json:"summary"`
	Detail   string    `json:"detail,omitempty"`
	Severity string    `json:"severity,omitempty"`
	Link     *Link     `json:"link,omitempty"`
	Data     any       `json:"-"`
	At       time.Time `json:"at"`
}

// Handler reacts to an event. The returned message (or error) is recorded in the delivery log.
type Handler func(ctx context.Context, ev Event) (string, error)

// Delivery is one handler invocation recorded in the log.
type Delivery struct {
	At         time.Time `json:"at"`
	Type       string    `json:"type"`
	Source     string    `json:"source"`
	Summary    string    `json:"summary"`
	Subscriber string    `json:"subscriber"`
	OK         bool      `json:"ok"`
	Message    string    `json:"message"`
	Duration   string    `json:"duration"`
}

type subscription struct {
	name    string
	handler Handler
}

const (
	maxLog         = 200
	handlerTimeout = 2 * time.Minute
)

// Bus is safe for concurrent use. The zero value is not usable; call New.
type Bus struct {
	mu         sync.RWMutex
	subs       map[string][]subscription
	taps       []func(Event)
	deliveryFn []func(Delivery)
	log        []Delivery
	wg         sync.WaitGroup
}

// Tap registers fn to observe every published event, synchronously and in publish order.
// fn must not block (hand off to a buffered channel); it is how the activity feed sees events.
func (b *Bus) Tap(fn func(Event)) {
	b.mu.Lock()
	b.taps = append(b.taps, fn)
	b.mu.Unlock()
}

// OnDelivery registers fn to observe every recorded subscriber delivery (link results).
// It is called from the delivering goroutine and must not block.
func (b *Bus) OnDelivery(fn func(Delivery)) {
	b.mu.Lock()
	b.deliveryFn = append(b.deliveryFn, fn)
	b.mu.Unlock()
}

// New returns an empty bus.
func New() *Bus { return &Bus{subs: map[string][]subscription{}} }

// Subscribe registers handler for eventType under a human-readable subscriber name.
func (b *Bus) Subscribe(eventType, subscriber string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[eventType] = append(b.subs[eventType], subscription{name: subscriber, handler: h})
}

// Publish delivers ev to every subscriber of ev.Type asynchronously and returns immediately.
func (b *Bus) Publish(ev Event) {
	if b == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	b.mu.RLock()
	subs := append([]subscription(nil), b.subs[ev.Type]...)
	taps := append([]func(Event){}, b.taps...)
	b.mu.RUnlock()
	for _, tap := range taps {
		tap(ev)
	}
	for _, s := range subs {
		b.wg.Add(1)
		go b.deliver(ev, s)
	}
}

func (b *Bus) deliver(ev Event, s subscription) {
	defer b.wg.Done()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()

	var msg string
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("订阅方异常: %v", r)
			}
		}()
		msg, err = s.handler(ctx, ev)
	}()

	d := Delivery{At: start, Type: ev.Type, Source: ev.Source, Summary: ev.Summary, Subscriber: s.name, OK: err == nil, Message: msg, Duration: time.Since(start).Round(time.Millisecond).String()}
	if err != nil {
		d.Message = err.Error()
		log.Printf("[events] %s -> %s 失败: %v", ev.Type, s.name, err)
	}
	b.mu.Lock()
	b.log = append(b.log, d)
	if len(b.log) > maxLog {
		b.log = append([]Delivery(nil), b.log[len(b.log)-maxLog:]...)
	}
	fns := append([]func(Delivery){}, b.deliveryFn...)
	b.mu.Unlock()
	for _, fn := range fns {
		fn(d)
	}
}

// Log returns recorded deliveries, newest first.
func (b *Bus) Log() []Delivery {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Delivery, len(b.log))
	for i, d := range b.log {
		out[len(b.log)-1-i] = d
	}
	return out
}

// Wait blocks until all in-flight deliveries finish (used by tests and shutdown).
func (b *Bus) Wait() { b.wg.Wait() }
