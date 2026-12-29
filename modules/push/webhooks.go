package push

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/push/webpush"
)

const pushLocalPrefsKey = "push_local_prefs"

// Additional actionable event types consumed by the Push Center (F3 Phase 1).
const (
	EventTypeLocalServiceState = "local.service.state"
	EventTypeGitHubAlert       = "github.alert"
	EventTypeRSSRuleMatched    = "rss.rule_matched"
	EventTypeHotKeywordMatched = "hot.keyword_matched"
	EventTypeDeployFailed      = "deploy.failed"
	EventTypeWeeklyGenerated   = "weekly.generated"
	EventTypePushDesktop       = "push.desktop"
)

// QuietHours defines local do-not-disturb hours (machine-local, never synced).
type QuietHours struct {
	Enabled       bool   `json:"enabled"`
	Start         string `json:"start"`          // "23:00"
	End           string `json:"end"`            // "08:00"
	AllowCritical bool   `json:"allow_critical"` // critical alerts bypass DND
}

// PushLocalPrefs holds per-device notification channel & source filters (never synced).
type PushLocalPrefs struct {
	WebPushEnabled bool            `json:"web_push_enabled"`
	DesktopEnabled bool            `json:"desktop_enabled"`
	WebhookEnabled bool            `json:"webhook_enabled"`
	Sources        map[string]bool `json:"sources"`
	QuietHours     QuietHours      `json:"quiet_hours"`
}

func defaultPushLocalPrefs() PushLocalPrefs {
	return PushLocalPrefs{
		WebPushEnabled: true,
		DesktopEnabled: true,
		WebhookEnabled: true,
		Sources: map[string]bool{
			EventTypeScheduleReminder:  true,
			EventTypeMarketAlert:       true,
			EventTypeLocalServiceState: true,
			EventTypeGitHubAlert:       true,
			EventTypeRSSRuleMatched:    true,
			EventTypeHotKeywordMatched: true,
			EventTypeDeployFailed:      true,
			EventTypeWeeklyGenerated:   true,
		},
		QuietHours: QuietHours{Enabled: false, Start: "23:00", End: "08:00", AllowCritical: true},
	}
}

// PushWebhook represents one machine-local external webhook channel (Bark or Generic JSON).
// Sync: explicitly excluded (AGENTS.md §1) to prevent duplicate notifications & keep secrets local.
type PushWebhook struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"` // "bark" | "generic_json"
	URL       string     `json:"url,omitempty"`
	URLMasked string     `json:"url_masked,omitempty"`
	HasSecret bool       `json:"has_secret"`
	Secret    string     `json:"-"`
	Enabled   bool       `json:"enabled"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// NotifyMessage is the normalized multi-channel notification payload.
type NotifyMessage struct {
	Source   string       `json:"source"`
	Priority string       `json:"priority"` // "low" | "normal" | "high" | "critical"
	Title    string       `json:"title"`
	Body     string       `json:"body"`
	URL      string       `json:"url,omitempty"`
	Tag      string       `json:"tag,omitempty"`
	Link     *events.Link `json:"link,omitempty"`
}

func (s *Store) GetLocalPrefs() (PushLocalPrefs, error) {
	def := defaultPushLocalPrefs()
	raw, ok, err := s.wb.GetSealedSetting(pushLocalPrefsKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return def, err
	}
	var out PushLocalPrefs
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return def, nil
	}
	if out.Sources == nil {
		out.Sources = def.Sources
	} else {
		for k, v := range def.Sources {
			if _, exists := out.Sources[k]; !exists {
				out.Sources[k] = v
			}
		}
	}
	return out, nil
}

func (s *Store) SaveLocalPrefs(p PushLocalPrefs) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.wb.SyncPutSealedSetting(pushLocalPrefsKey, string(raw))
}

func (s *Store) sealStr(plain string) (string, error) {
	if plain == "" || s.wb.Cipher() == nil {
		return plain, nil
	}
	return s.wb.Cipher().Encrypt(plain)
}

func (s *Store) unsealStr(enc string) string {
	if enc == "" || s.wb.Cipher() == nil {
		return enc
	}
	plain, err := s.wb.Cipher().Decrypt(enc)
	if err != nil {
		return enc
	}
	return plain
}

func (s *Store) ListWebhooks(includeSecrets bool) ([]PushWebhook, error) {
	rows, err := s.wb.DB().Query(`
		SELECT id, name, kind, url_sealed, secret_sealed, enabled, last_ok_at, last_error, created_at
		FROM push_webhooks ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushWebhook{}
	for rows.Next() {
		var w PushWebhook
		var urlEnc, secEnc string
		var enabled int
		if err := rows.Scan(&w.ID, &w.Name, &w.Kind, &urlEnc, &secEnc, &enabled, &w.LastOKAt, &w.LastError, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.Enabled = enabled != 0
		plainURL := s.unsealStr(urlEnc)
		plainSec := s.unsealStr(secEnc)
		w.HasSecret = strings.TrimSpace(plainSec) != ""
		w.URLMasked = maskWebhookURL(plainURL)
		if includeSecrets {
			w.URL = plainURL
			w.Secret = plainSec
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) UpsertWebhook(id, name, kind, rawURL, rawSecret string, enabled bool) (PushWebhook, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PushWebhook{}, errors.New("请填写 Webhook 名称")
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "bark" && kind != "generic_json" {
		kind = "generic_json"
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return PushWebhook{}, errors.New("Webhook URL 必须为有效的 http/https 地址")
		}
	}
	if id == "" {
		if rawURL == "" {
			return PushWebhook{}, errors.New("请填写 Webhook URL")
		}
		id = uuid.NewString()
		urlEnc, err := s.sealStr(rawURL)
		if err != nil {
			return PushWebhook{}, err
		}
		secEnc, err := s.sealStr(strings.TrimSpace(rawSecret))
		if err != nil {
			return PushWebhook{}, err
		}
		now := time.Now().UTC()
		_, err = s.wb.DB().Exec(`
			INSERT INTO push_webhooks (id, name, kind, url_sealed, secret_sealed, enabled, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, name, kind, urlEnc, secEnc, boolToInt(enabled), now)
		if err != nil {
			return PushWebhook{}, err
		}
		return PushWebhook{ID: id, Name: name, Kind: kind, URLMasked: maskWebhookURL(rawURL), HasSecret: strings.TrimSpace(rawSecret) != "", Enabled: enabled, CreatedAt: now}, nil
	}

	// Update existing webhook while preserving sealed URL/secret when left blank.
	var curURLEnc, curSecEnc string
	if err := s.wb.DB().QueryRow(`SELECT url_sealed, secret_sealed FROM push_webhooks WHERE id = ?`, id).Scan(&curURLEnc, &curSecEnc); err != nil {
		return PushWebhook{}, err
	}
	if rawURL != "" {
		var err error
		curURLEnc, err = s.sealStr(rawURL)
		if err != nil {
			return PushWebhook{}, err
		}
	}
	if strings.TrimSpace(rawSecret) != "" {
		var err error
		curSecEnc, err = s.sealStr(strings.TrimSpace(rawSecret))
		if err != nil {
			return PushWebhook{}, err
		}
	}
	if _, err := s.wb.DB().Exec(`
		UPDATE push_webhooks SET name=?, kind=?, url_sealed=?, secret_sealed=?, enabled=? WHERE id=?`,
		name, kind, curURLEnc, curSecEnc, boolToInt(enabled), id); err != nil {
		return PushWebhook{}, err
	}
	plainURL := s.unsealStr(curURLEnc)
	plainSec := s.unsealStr(curSecEnc)
	return PushWebhook{ID: id, Name: name, Kind: kind, URLMasked: maskWebhookURL(plainURL), HasSecret: strings.TrimSpace(plainSec) != "", Enabled: enabled}, nil
}

func (s *Store) DeleteWebhook(id string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM push_webhooks WHERE id = ?`, id)
	return err
}

func (s *Store) MarkWebhookResult(id string, sendErr error) {
	if sendErr == nil {
		_, _ = s.wb.DB().Exec(`UPDATE push_webhooks SET last_ok_at=?, last_error='' WHERE id=?`, time.Now().UTC(), id)
		return
	}
	_, _ = s.wb.DB().Exec(`UPDATE push_webhooks SET last_error=? WHERE id=?`, trimRunes(sendErr.Error(), 240), id)
}

func (m *Module) mountExtended(r chi.Router) {
	r.Get("/push/prefs", m.handleGetPrefs)
	r.Put("/push/prefs", m.handlePutPrefs)
	r.Get("/push/webhooks", m.handleListWebhooks)
	r.Post("/push/webhooks", m.handleCreateWebhook)
	r.Put("/push/webhooks/{id}", m.handleUpdateWebhook)
	r.Delete("/push/webhooks/{id}", m.handleDeleteWebhook)
	r.Post("/push/webhooks/{id}/test", m.handleTestWebhook)
}

func (m *Module) handleGetPrefs(w http.ResponseWriter, _ *http.Request) {
	p, err := m.st.GetLocalPrefs()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) handlePutPrefs(w http.ResponseWriter, r *http.Request) {
	var in PushLocalPrefs
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SaveLocalPrefs(in); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, in)
}

func (m *Module) handleListWebhooks(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListWebhooks(false)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"webhooks": list})
}

func (m *Module) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		URL     string `json:"url"`
		Secret  string `json:"secret"`
		Enabled *bool  `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	wh, err := m.st.UpsertWebhook("", in.Name, in.Kind, in.URL, in.Secret, enabled)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, wh)
}

func (m *Module) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		URL     string `json:"url"`
		Secret  string `json:"secret"`
		Enabled bool   `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	wh, err := m.st.UpsertWebhook(id, in.Name, in.Kind, in.URL, in.Secret, in.Enabled)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, wh)
}

func (m *Module) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteWebhook(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	list, err := m.st.ListWebhooks(true)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, wh := range list {
		if wh.ID == id {
			err := m.sendWebhook(r.Context(), wh, NotifyMessage{
				Source:   "push.test",
				Priority: "normal",
				Title:    "Dashbord Webhook 测试通知",
				Body:     "收到这条通知，说明该 Webhook 通道已连通。",
				URL:      "/#home",
			})
			m.st.MarkWebhookResult(wh.ID, err)
			if err != nil {
				httpx.WriteErr(w, http.StatusBadGateway, err)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	httpx.WriteErr(w, http.StatusNotFound, errors.New("Webhook 不存在"))
}

// Notify 输入取消上下文 ctx 和统一通知 msg，返回各通道回执。偏好读取失败时拒绝发送，防止绕过来源和免打扰。
func (m *Module) Notify(ctx context.Context, msg NotifyMessage) (string, error) {
	results := map[string]string{}
	if id, found := strings.CutPrefix(msg.Tag, "market:"); found && len(id) == 32 && msg.Source == EventTypeMarketAlert && m.ReportV1 != nil {
		// 延迟提交本轮结果，静音和提前返回也保留证据。单个通道失败不能让已执行的通道重发。
		defer m.ReportV1(id, results)
	}
	prefs, err := m.st.GetLocalPrefs()
	if err != nil {
		results["policy"] = "failed"
		return "", err
	}
	if msg.Source != "" && msg.Source != "push.test" {
		if allowed, ok := prefs.Sources[msg.Source]; ok && !allowed {
			results["policy"] = "disabled"
			return "已按本机源偏好静音", nil
		}
	}
	if inQuietHours(time.Now(), prefs.QuietHours) && !(prefs.QuietHours.AllowCritical && msg.Priority == "critical") {
		results["policy"] = "quiet"
		return "免打扰时段已静音", nil
	}

	var summary []string
	results["webpush"] = "disabled"
	results["desktop"] = "disabled"
	results["hook"] = "disabled"
	if prefs.WebPushEnabled {
		sent, errs := m.deliver(ctx, webpush.Message{
			Title: msg.Title,
			Body:  msg.Body,
			URL:   firstNonEmpty(msg.URL, "/#home"),
			Tag:   firstNonEmpty(msg.Tag, msg.Source),
		}, "", ReminderTTL)
		delete(results, "webpush")
		if len(errs) > 0 {
			results[fmt.Sprintf("webpush/fail/%d", len(errs))] = "failed"
		} else if sent == 0 {
			results["webpush"] = "unsubscribed"
		}
		if sent > 0 {
			results[fmt.Sprintf("webpush/sent/%d", sent)] = "accepted"
			summary = append(summary, fmt.Sprintf("WebPush(%d 台)", sent))
		}
	}
	if prefs.DesktopEnabled {
		results["desktop"] = "unknown"
	}
	if prefs.DesktopEnabled && m.bus != nil {
		m.bus.Publish(events.Event{
			// 行情桌面端只消费经过策略筛选的消息，原始事件仍供自动化和历史查询。
			Persist: msg.Source == EventTypeMarketAlert, Type: EventTypePushDesktop,
			Source:  firstNonEmpty(msg.Source, "push"),
			Summary: msg.Title,
			Detail:  msg.Body,
			Link:    msg.Link,
			Payload: msg,
		})
		results["desktop"] = "accepted"
		summary = append(summary, "Desktop")
	}
	if prefs.WebhookEnabled {
		results["hook"] = "failed"
		if hooks, err := m.st.ListWebhooks(true); err == nil {
			okCount := 0
			results["hook"] = "unsubscribed"
			for _, wh := range hooks {
				if !wh.Enabled || wh.URL == "" {
					continue
				}
				wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := m.sendWebhook(wctx, wh, msg)
				cancel()
				m.st.MarkWebhookResult(wh.ID, err)
				// 仅散列本地稳定标识，列表重排也能关联。HTTP 成功只代表对端受理，不能推断终端已读。
				delete(results, "hook")
				kind := "hook"
				if wh.Kind == "bark" {
					kind = "bark"
				}
				key := fmt.Sprintf("%s/%.8x", kind, sha256.Sum256([]byte(wh.ID)))
				results[key] = "failed"
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					results[key] = "unknown"
				}
				if err == nil {
					results[key] = "accepted"
					okCount++
				}
			}
			if okCount > 0 {
				summary = append(summary, fmt.Sprintf("Webhook(%d)", okCount))
			}
		}
	}
	return strings.Join(summary, ", "), nil
}

func (m *Module) sendWebhook(ctx context.Context, wh PushWebhook, msg NotifyMessage) error {
	var body []byte
	if wh.Kind == "bark" {
		payload := map[string]any{
			"title": trimRunes(msg.Title, 180),
			"body":  trimRunes(msg.Body, 900),
			"group": "Dashbord",
		}
		if msg.URL != "" {
			payload["url"] = msg.URL
		}
		body, _ = json.Marshal(payload)
	} else {
		body, _ = json.Marshal(map[string]any{
			"source":    msg.Source,
			"priority":  msg.Priority,
			"title":     trimRunes(msg.Title, 180),
			"body":      trimRunes(msg.Body, 900),
			"url":       msg.URL,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if wh.Secret != "" {
		mac := hmac.New(sha256.New, []byte(wh.Secret))
		mac.Write(body)
		req.Header.Set("X-Signature-HMAC-SHA256", hex.EncodeToString(mac.Sum(nil)))
	}
	// Reuse m.client which enforces httpx.PublicOnlyControl SSRF protection and disables proxy bypass.
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (m *Module) onGenericAlert(priority, defaultURL string) func(context.Context, events.Event) (string, error) {
	return func(ctx context.Context, ev events.Event) (string, error) {
		return m.Notify(ctx, NotifyMessage{
			Source:   ev.Type,
			Priority: priority,
			Title:    firstNonEmpty(ev.Summary, ev.Type),
			Body:     ev.Detail,
			URL:      defaultURL,
			Tag:      ev.Type,
			Link:     ev.Link,
		})
	}
}

func inQuietHours(now time.Time, q QuietHours) bool {
	if !q.Enabled || q.Start == "" || q.End == "" {
		return false
	}
	cur := now.Format("15:04")
	if q.Start <= q.End {
		return cur >= q.Start && cur < q.End
	}
	return cur >= q.Start || cur < q.End
}

func maskWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "***"
	}
	return fmt.Sprintf("%s://%s/…", u.Scheme, u.Host)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
