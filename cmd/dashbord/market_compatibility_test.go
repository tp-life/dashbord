// 协议兼容回归不依赖连接器的实现或私有存储，只使用静态版本化消息。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	"net/http"
	"testing"
)

// TestMarketLegacyAliases 输入测试上下文，无返回值。旧读能力必须转向已声明的固定提供者，不能借用迁移接口取得旧库记录。
func TestMarketLegacyAliases(t *testing.T) {
	for _, name := range []string{"note_snapshot.v1", "watchlist.v1"} {
		id := "market-v2." + name
		// 输入代理请求和响应，提供单个已声明的只读能力，其他路径直接失败。
		proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /x/market-v2/capabilities":
				fmt.Fprintf(w, `{"id":"market-v2","provides":{"capabilities":[{"id":%q,"effect":"read","visibility":"public"}]}}`, id)
			case "POST /x/market-v2/capabilities/" + id:
				fmt.Fprint(w, `{"ok":true}`)
			default:
				t.Error("意外路由", r.URL.Path)
				http.NotFound(w, r)
			}
		})
		a := externalReads{proxy: proxy, spec: module.Manifest{ID: "market-v2"}}
		b := broker.New(nil, nil)
		// 输入请求上下文，旧读协议应始终绕开存档导出。误入此端口直接报错。
		if err := a.registerArchiveExport(b, func(context.Context) (json.RawMessage, error) { t.Error("读能力越界"); return nil, nil }); err != nil {
			t.Fatal(err)
		}
		v, err := b.Call(t.Context(), broker.BuiltinCaller("fixture"), "market."+name, json.RawMessage("{}"))
		if err != nil || string(v.(json.RawMessage)) != `{"ok":true}` {
			t.Fatal(v, err)
		}
	}
}

// TestMarketSourceIsolation 输入测试上下文，无返回值。来源失效只能发布独立状态事件，不允许触发既有价格工作流。
func TestMarketSourceIsolation(t *testing.T) {
	bus := events.New()
	count := 0
	// 输入事件，检查告警身份以及失效事件的价格字段。无返回值，意外事件直接报告。
	bus.Tap(func(e events.Event) {
		count++
		fields, ok := e.Payload.(map[string]any)
		if e.Type != "market.source.v1" || !ok || fields["quality"] != "interrupted" || fields["value"] != nil || fields["quote_at"] != nil {
			t.Error(e)
		}
	})
	// 输入本机请求和响应，仅回传一次中断通知与确认，不使用真实代理或推送。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"alerts":[{"id":"12345678901234567890123456789012","kind":"interrupted","ref":"us:TEST"}]}`)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	})
	a := externalReads{bus: bus, proxy: proxy, spec: module.Manifest{ID: "market-v2"}}
	a.deliver(t.Context(), map[string]bool{})
	if count != 1 {
		t.Fatal(count)
	}
}
