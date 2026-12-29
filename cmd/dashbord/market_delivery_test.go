// 通过本机传输替身验证后台投递，无真实提醒、推送或远端同步。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
)

// TestMarketDelivery 输入测试上下文 t，无返回值。首次确认失败后再次投递同一事件时不得重复通知。
func TestMarketDelivery(t *testing.T) {
	attempts, notifications, changes := 0, 0, 0
	bus := events.New()
	// 输入宿主事件，断言类型与链接固定；无返回值，协议漂移时报错。
	bus.Tap(func(ev events.Event) {
		if ev.Type == "market.changed" {
			return
		}
		if ev.Type != "market.alert" || ev.Link == nil || ev.Link.Module != "market" || !ev.Persist {
			t.Error(ev)
		}
		notifications++
	})
	// 输入 HTTP 请求和响应，首次确认故意失败，模拟进程间传输中断，无返回值。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /x/market-v2/delivery/v1":
			fmt.Fprint(w, `{"alerts":[{"id":"0123456789abcdef0123456789abcdef","ref":"us:AAPL","title":"测试"}],"pending":{"watch/us:AAPL":{"version":"x"}}}`)
		case "POST /x/market-v2/delivery/v1":
			attempts++
			if attempts == 1 {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"ok":true}`)
		case "POST /connectors/dynamic/market-v2/sync-notify":
			changes++
			fmt.Fprint(w, `{"recorded":1}`)
		default:
			t.Errorf("意外路径 %s", r.URL.Path)
		}
	})
	a := externalReads{bus: bus, proxy: proxy, spec: module.Manifest{ID: "market-v2"}}
	sent := map[string]bool{}
	for range 2 {
		a.deliver(context.Background(), sent)
	}
	if attempts != 2 || notifications != 1 || changes != 2 {
		t.Fatalf("确认 %d 通知 %d 登记 %d", attempts, notifications, changes)
	}
}

// TestReservedMarketDelivery 输入测试上下文，核对同一批次只有连接器允许的事件才能进入宿主通知。无返回值，错误时测试失败。
func TestReservedMarketDelivery(t *testing.T) {
	const allowed = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const denied = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	bus := events.New()
	notifications, receipts := 0, 0
	// 输入事件，核验授权事件的版本化负载和目标。无返回值，意外广播按错误记录。
	bus.Tap(func(ev events.Event) {
		payload, ok := ev.Payload.(map[string]any)
		if ev.Type != "market.alert" || !ok || payload["event_id"] != allowed || payload["rule_id"] != "rule-1" || ev.Link == nil || ev.Link.Ref != "us:AAPL" {
			t.Error(ev)
		}
		notifications++
	})
	// 输入响应与请求，模拟只取得首条事件发布权。再次获取授权时返回空列表，不重放旧通知。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /x/market-v2/delivery/v1":
			fmt.Fprintf(w, `{"reserve":true,"alerts":[{"id":"%s","ref":"us:AAPL","rule_id":"rule-1"},{"id":"%s","ref":"us:MSFT"}]}`, allowed, denied)
		case "POST /x/market-v2/delivery/v1/reserve":
			if receipts == 0 {
				fmt.Fprintf(w, `{"ids":["%s"]}`, allowed)
			} else {
				fmt.Fprint(w, `{"ids":[]}`)
			}
		case "POST /x/market-v2/delivery/v1":
			var a struct{ Alerts []string }
			if json.NewDecoder(r.Body).Decode(&a) != nil || len(a.Alerts) != 1 || a.Alerts[0] != allowed {
				t.Error(a)
			}
			receipts++
			fmt.Fprint(w, `{"ok":true}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	a := externalReads{bus: bus, proxy: proxy, spec: module.Manifest{ID: "market-v2"}}
	// 使用两次独立的进程内去重集合，确认已领取的事件在宿主重启后也不会再次发出。
	for range 2 {
		a.deliver(t.Context(), map[string]bool{})
	}
	if notifications != 1 || receipts != 1 {
		t.Fatalf("通知 %d，确认 %d", notifications, receipts)
	}
}

// TestMarketResultRetry 输入测试上下文，无返回值。确认只重试原始回执，协议失败不触发事件重播，停用后不再发送。
func TestMarketResultRetry(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	enabled, attempts, first := true, 0, ""
	// 输入代理响应与请求，无返回值。模拟一次暂时不可用和随后成功，未授权路径直接使测试失败。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /connectors/dynamic":
			if enabled {
				fmt.Fprint(w, `{"connectors":[{"id":"market-v2","expected_manifest_id":"market-v2","local_state":"enabled","manifest":{"id":"market-v2"}}]}`)
			} else {
				fmt.Fprint(w, `{"connectors":[]}`)
			}
		case "POST /x/market-v2/delivery/v1/results":
			var items []map[string]string
			if err := json.NewDecoder(r.Body).Decode(&items); err != nil || len(items) != 1 || items[0]["event_id"] != id || items[0]["action"] != "policy" || items[0]["status"] != "quiet" {
				t.Fatal(items, err)
			}
			attempts++
			at := items[0]["at"]
			if attempts == 1 {
				first = at
				w.WriteHeader(503)
				return
			}
			if at == "" || at != first {
				t.Fatal("回执重试改变了时间")
			}
			fmt.Fprint(w, `{"ok":true}`)
		default:
			t.Fatal(r.URL.Path)
		}
	})
	a := externalReads{spec: module.Manifest{ID: "market-v2"}, proxy: proxy}
	a.reportV1(id, map[string]string{"policy": "quiet"})
	enabled = false
	a.reportV1(id, map[string]string{"policy": "quiet"})
	if attempts != 2 {
		t.Fatal(attempts)
	}
}
