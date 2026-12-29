// Package push delivers schedule reminders as Web Push notifications to subscribed browsers (the
// phone PWA), so a reminder shows up even when Dashbord is not open. Needs HTTPS in the browser.
//
// Multi-device sync policy: see store.go (explicitly excluded — per-instance subscriptions and a
// local signing key).
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/push/webpush"
)

// EventTypeScheduleReminder is the schedule module's reminder event (modules/schedule).
const EventTypeScheduleReminder = "schedule.reminder"

// EventTypeMarketAlert 是外部行情经宿主投递的价格预警事件。
const EventTypeMarketAlert = "market.alert"

// ReminderTTL: a reminder older than this is no longer useful, so the push service may drop it.
const ReminderTTL = time.Hour

var errPrivateEndpoint = errors.New("推送地址指向内网地址，已拦截")

type Module struct {
	// ReportV1 仅在组合根创建时注入。参数为事件标识和各脱敏动作终态，不转发地址、密钥、错误详情或工具输入。
	ReportV1   func(string, map[string]string)
	subscribed bool
	st         *Store
	bus        *events.Bus
	subject    string
	client     *http.Client

	mu   sync.Mutex
	keys *webpush.Keys
}

// New wires the module on the host kernel store; subject identifies this server to push services
// (an https URL or mailto:).
func New(wb *wbstore.Store, bus *events.Bus, subject string) *Module {
	return NewWithStore(NewStore(wb), bus, subject)
}

// NewWithStore wires the module on a pre-built *Store.
func NewWithStore(st *Store, bus *events.Bus, subject string) *Module {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: httpx.PublicOnlyControl(errPrivateEndpoint)}).DialContext
	tr.Proxy = nil // push services are reached directly; a proxy would bypass the address check
	m := &Module{st: st, subject: subject, client: &http.Client{Timeout: 15 * time.Second, Transport: tr}}
	m.subscribe(bus)
	return m
}

// Subject picks the VAPID subject from the public host names (first DASHBORD_ALLOWED_HOSTS entry).
func Subject(allowedHosts string) string {
	for _, h := range strings.Split(allowedHosts, ",") {
		h = strings.TrimSpace(h)
		if h != "" && h != "*" {
			return "https://" + h
		}
	}
	return "mailto:dashbord@localhost.localdomain"
}

func (m *Module) ID() string { return "push" }

// Store returns the push module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }
func (m *Module) Close() error                   { return nil }

func (m *Module) Mount(r chi.Router) {
	r.Get("/push/key", m.handleKey)
	r.Post("/push/subscriptions", m.handleSubscribe)
	r.Post("/push/subscriptions/remove", m.handleUnsubscribe)
	r.Post("/push/subscriptions/status", m.handleStatus)
	r.Post("/push/test", m.handleTest)
	m.mountExtended(r)
}

// vapid returns this instance's VAPID keys, creating them on first use.
func (m *Module) vapid() (webpush.Keys, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys != nil {
		return *m.keys, nil
	}
	k, err := m.st.GetPushKeys()
	if err != nil {
		return webpush.Keys{}, err
	}
	if k.Private == "" {
		gen, err := webpush.GenerateKeys()
		if err != nil {
			return webpush.Keys{}, err
		}
		k = PushKeys{Private: gen.Private, Public: gen.Public}
		if err := m.st.SavePushKeys(k); err != nil {
			return webpush.Keys{}, err
		}
	}
	keys := webpush.Keys{Private: k.Private, Public: k.Public}
	m.keys = &keys
	return keys, nil
}

func (m *Module) handleKey(w http.ResponseWriter, _ *http.Request) {
	k, err := m.vapid()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"public_key": k.Public})
}

type subscribeIn struct {
	webpush.Subscription
	Label string `json:"label"`
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v)
}

func (m *Module) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	var in subscribeIn
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := in.Validate(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	label := strings.TrimSpace(in.Label)
	if len([]rune(label)) > 60 {
		label = string([]rune(label)[:60])
	}
	if err := m.st.UpsertPushSubscription(PushSubscription{Endpoint: in.Endpoint, P256dh: in.Keys.P256dh, Auth: in.Keys.Auth, Label: label}); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.DeletePushSubscription(in.Endpoint); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleStatus tells a browser whether the server knows its subscription (it may have been
// dropped after the push service reported it gone).
func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	subs, err := m.st.ListPushSubscriptions()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"subscribed": false, "devices": len(subs)}
	for _, s := range subs {
		if s.Endpoint == in.Endpoint {
			out["subscribed"] = true
			out["last_ok_at"] = s.LastOKAt
			out["last_error"] = s.LastError
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	msg := webpush.Message{Title: "Dashbord 测试通知", Body: "收到这条通知，说明日程提醒推送已经可用。", URL: "/#schedule", Tag: "dashbord-test"}
	sent, errs := m.deliver(r.Context(), msg, in.Endpoint, 5*time.Minute)
	if sent == 0 {
		err := errors.New("没有可用的推送订阅")
		if len(errs) > 0 {
			err = errs[0]
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"sent": sent})
}

// deliver sends msg to every subscription (or only the one at onlyEndpoint) concurrently with
// per-device timeouts so an unreachable subscription never starves healthy devices, and forgets
// subscriptions the push service reports as gone.
func (m *Module) deliver(ctx context.Context, msg webpush.Message, onlyEndpoint string, ttl time.Duration) (int, []error) {
	keys, err := m.vapid()
	if err != nil {
		return 0, []error{err}
	}
	subs, err := m.st.ListPushSubscriptions()
	if err != nil {
		return 0, []error{err}
	}
	msg.Title = trimRunes(msg.Title, 180)
	msg.Body = trimRunes(msg.Body, 900)
	if msg.Snooze != nil {
		msg.Snooze.Title = trimRunes(msg.Snooze.Title, 180)
	}

	var targets []PushSubscription
	for _, s := range subs {
		if onlyEndpoint != "" && s.Endpoint != onlyEndpoint {
			continue
		}
		targets = append(targets, s)
	}
	if len(targets) == 0 {
		return 0, nil
	}

	sender := &webpush.Sender{Keys: keys, Subject: m.subject, Client: m.client}
	type resItem struct {
		sent bool
		err  error
	}
	results := make([]resItem, len(targets))
	var wg sync.WaitGroup
	for i, s := range targets {
		wg.Add(1)
		go func(idx int, s PushSubscription) {
			defer wg.Done()
			var sub webpush.Subscription
			sub.Endpoint, sub.Keys.P256dh, sub.Keys.Auth = s.Endpoint, s.P256dh, s.Auth
			dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := sender.Send(dctx, sub, msg, ttl)
			cancel()
			if errors.Is(err, webpush.ErrGone) {
				_ = m.st.DeletePushSubscription(s.Endpoint)
				results[idx] = resItem{err: err}
				return
			}
			_ = m.st.MarkPushResult(s.Endpoint, err)
			if err != nil {
				results[idx] = resItem{err: fmt.Errorf("%s: %w", firstNonEmpty(s.Label, "设备"), err)}
				return
			}
			results[idx] = resItem{sent: true}
		}(i, s)
	}
	wg.Wait()

	sent := 0
	var errs []error
	for _, r := range results {
		if r.sent {
			sent++
		} else if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	return sent, errs
}

func trimRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// OnReminder pushes a schedule reminder; the notification opens the schedule view. New subscribes
// it on the bus it is given; a host with its own bus (and delivery log) may subscribe it directly.
func (m *Module) OnReminder(ctx context.Context, ev events.Event) (string, error) {
	subs, err := m.st.ListPushSubscriptions()
	if err != nil || len(subs) == 0 {
		return "", err
	}
	msg := webpush.Message{Title: ev.Summary, Body: ev.Detail, URL: "/#schedule", Tag: "schedule"}
	if ev.Link != nil && ev.Link.Ref != "" {
		msg.Tag = "schedule:" + ev.Link.Ref
		msg.Snooze = &webpush.SnoozeRef{Link: ev.Link, Title: ev.Summary}
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sent, errs := m.deliver(cctx, msg, "", ReminderTTL)
	if len(errs) > 0 {
		log.Printf("[push] 部分推送失败: %v", errs[0])
		if sent == 0 {
			return "", errs[0]
		}
	}
	return fmt.Sprintf("已推送到 %d 台设备", sent), nil
}

// OnMarketAlert 接受投递上下文 ctx 与行情事实 ev，返回统一通道路由回执或错误。
// 不提前检查浏览器订阅，避免仅启用桌面或 Webhook 的设备漏报。使用事件身份区分同一标的多次穿越。
func (m *Module) OnMarketAlert(ctx context.Context, ev events.Event) (string, error) {
	dest, tag := "/#market-v2/alerts", "market"
	if ev.Link != nil && ev.Link.Ref != "" {
		dest = "/#market-v2/detail-" + url.PathEscape(ev.Link.Ref)
		tag += ":" + ev.Link.Ref
	}
	if data, ok := ev.Payload.(map[string]any); ok {
		if id, ok := data["event_id"].(string); ok && len(id) == 32 {
			tag = "market:" + id
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return m.Notify(cctx, NotifyMessage{Source: EventTypeMarketAlert, Title: ev.Summary, Body: ev.Detail, URL: dest, Tag: tag, Link: ev.Link, Priority: "normal"})
}

// subscribe delivers actionable alerts published on bus (once).
func (m *Module) subscribe(bus *events.Bus) {
	if bus == nil || m.subscribed {
		return
	}
	m.subscribed = true
	m.bus = bus
	bus.Subscribe(EventTypeScheduleReminder, "webpush", m.OnReminder)
	bus.Subscribe(EventTypeMarketAlert, "webpush", m.OnMarketAlert)
	// 来源事件复用行情来源开关与免打扰，避免原有监控在网络抖动时绕过用户偏好。
	bus.Subscribe("market.source.v1", "webpush", m.OnMarketAlert)
	bus.Subscribe(EventTypeLocalServiceState, "push", m.onGenericAlert("critical", "/#local"))
	bus.Subscribe(EventTypeGitHubAlert, "push", m.onGenericAlert("normal", "/#github"))
	bus.Subscribe(EventTypeRSSRuleMatched, "push", m.onGenericAlert("normal", "/#rss"))
	bus.Subscribe(EventTypeHotKeywordMatched, "push", m.onGenericAlert("normal", "/#hot"))
	bus.Subscribe(EventTypeDeployFailed, "push", m.onGenericAlert("critical", "/#deploy"))
	bus.Subscribe(EventTypeWeeklyGenerated, "push", m.onGenericAlert("low", "/#home"))
}
