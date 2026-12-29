// 行情仅通过事件协议进入本模块。测试使用临时库关闭外部通道，避免产生真实通知。
package push

import (
	"github.com/tp-life/workbench/events"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestMarketPolicy 输入测试上下文，无返回值。来源关闭、免打扰及通道关闭时都不能产生桌面提示，恢复后保留跳转目标。
func TestMarketPolicy(t *testing.T) {
	m, store, _ := setup(t)
	m.bus = events.New()
	count := 0
	var report map[string]string
	// 输入脱敏事件与动作结果，无返回值。确保早退策略也有独立回执，且不产生对外副作用。
	m.ReportV1 = func(id string, items map[string]string) {
		if id != strings.Repeat("a", 32) {
			t.Fatal(id)
		}
		report = items
	}
	// 输入发布事件，无返回值。只允许经过策略的带链接桌面消息，其他类型直接失败。
	m.bus.Tap(func(ev events.Event) {
		if ev.Type != EventTypePushDesktop || ev.Link == nil || ev.Link.Ref != "us:TEST" || !ev.Persist {
			t.Error(ev)
		}
		count++
	})
	now := time.Now()
	quiet := QuietHours{Enabled: true, Start: now.Add(-time.Hour).Format("15:04"), End: now.Add(time.Hour).Format("15:04")}
	for i, p := range []PushLocalPrefs{
		{DesktopEnabled: true, Sources: map[string]bool{EventTypeMarketAlert: false}},
		{DesktopEnabled: true, QuietHours: quiet},
		{DesktopEnabled: false},
		{DesktopEnabled: true},
	} {
		if err := store.SaveLocalPrefs(p); err != nil {
			t.Fatal(err)
		}
		msg, err := m.OnMarketAlert(t.Context(), events.Event{Type: EventTypeMarketAlert, Summary: "模拟提醒", Payload: map[string]any{"event_id": strings.Repeat("a", 32)}, Link: &events.Link{Module: "market", Ref: "us:TEST"}})
		key := "policy"
		if i >= 2 {
			key = "desktop"
		}
		if report[key] != []string{"disabled", "quiet", "disabled", "accepted"}[i] {
			t.Fatal(i, report)
		}
		if err != nil || i < 2 && !strings.Contains(msg, "静音") || i < 3 && count != 0 || i == 3 && count != 1 {
			t.Fatalf("策略 %d，消息 %s，通知 %d，错误 %v", i, msg, count, err)
		}
	}
}

// TestMarketChannelResults 输入测试上下文，无返回值。仅用回环服务模拟通用通道受理和 Bark 失败，回执禁止携带原始地址。
func TestMarketChannelResults(t *testing.T) {
	m, st, _ := setup(t)
	// 输入本机测试响应与请求，按路径返回两种受理结果，没有外部网络副作用。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bark" {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(202)
	}))
	defer server.Close()
	m.client = server.Client()
	for _, kind := range []string{"bark", "generic_json"} {
		if _, err := st.UpsertWebhook("", kind, kind, server.URL+"/"+kind, "", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveLocalPrefs(PushLocalPrefs{WebhookEnabled: true}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	// 输入事件标识与动作集合，检查回执只能含脱敏目标和固定结果。意外字段立即失败。
	m.ReportV1 = func(id string, actions map[string]string) {
		for k, v := range actions {
			name, key, has := strings.Cut(k, "/")
			if has && len(key) != 16 {
				t.Error("目标未脱敏", name)
			}
			got[name] = v
		}
	}
	_, err := m.OnMarketAlert(t.Context(), events.Event{Type: EventTypeMarketAlert, Summary: "验收", Payload: map[string]any{"event_id": strings.Repeat("b", 32)}})
	if err != nil || got["bark"] != "failed" || got["hook"] != "accepted" || got["desktop"] != "disabled" || got["webpush"] != "disabled" {
		t.Fatal(err, got)
	}
}
