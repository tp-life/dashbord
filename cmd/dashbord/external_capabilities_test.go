// 组合根边界测试只使用版本化消息样本，避免依赖独立行情程序或真实安装目录。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestExternalReadTrust 输入测试上下文 t，无返回值。未信任、同名别名、声明变更和未授权调用必须在泄露输入前失败。
func TestExternalReadTrust(t *testing.T) {
	const id = "market-v2.note_snapshot.v1"
	state, expected, effect := "disabled", "market-v2", "read"
	calls := 0
	// 接收代理请求 r 和响应 w，按固定路由返回本机状态或提供者声明，无外部 I/O。意外路径返回 404。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /connectors/dynamic":
			fmt.Fprintf(w, `{"connectors":[{"id":"market-v2","expected_manifest_id":%q,"local_state":%q,"manifest":{"id":"market-v2"}}]}`, expected, state)
		case "GET /x/market-v2/capabilities":
			fmt.Fprintf(w, `{"id":"market-v2","provides":{"capabilities":[{"id":%q,"effect":%q,"visibility":"public"}]}}`, id, effect)
		case "POST /x/market-v2/capabilities/" + id:
			calls++
			fmt.Fprint(w, `{"price":"42"}`)
		default:
			http.NotFound(w, r)
		}
	})
	spec := module.CapabilitySpec{ID: id, Effect: "read", Visibility: "public"}
	adapter := externalReads{proxy: proxy, spec: module.Manifest{ID: "market-v2"}}
	// 输入模块名 name，返回测试时的实际可用状态，无错误，调用方不受提供者开关控制。
	b := broker.New(func(name string) bool { return name != adapter.ID() || adapter.enabled() }, nil)
	if err := b.Provide(adapter.ID(), spec, adapter.handler(id)); err != nil {
		t.Fatal(err)
	}
	if b.Available(id) {
		t.Fatal("停用后仍可用")
	}
	state, expected = "enabled", "other"
	if b.Available(id) {
		t.Fatal("错误别名被接受")
	}
	expected = "market-v2"
	if !b.Available(id) {
		t.Fatal("可信实例不可用")
	}
	input := json.RawMessage(`{"ref":"us:AAPL"}`)
	if _, err := b.Call(context.Background(), broker.Caller{Kind: module.KindPlugin, ID: "plugin"}, id, input); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal(err)
	}
	effect = "write"
	if _, err := b.Call(context.Background(), broker.BuiltinCaller("notes"), id, input); !errors.Is(err, broker.ErrCapabilityUnavailable) || calls != 0 {
		t.Fatal(err, calls)
	}
	effect = "read"
	v, err := b.Call(context.Background(), broker.BuiltinCaller("notes"), id, input)
	if err != nil || calls != 1 || string(v.(json.RawMessage)) != `{"price":"42"}` {
		t.Fatal(v, err, calls)
	}
}

// TestArchiveExportScope 输入隔离测试上下文 t，无返回值。验证公开导出同时要求连接器身份与显式授权，越权触及数据即失败。
func TestArchiveExportScope(t *testing.T) {
	const capability = "market.migration_export.v1"
	adapter := externalReads{spec: module.Manifest{ID: "market-v2"}}
	b := broker.New(nil, nil)
	calls := 0
	// 输入调用上下文，返回空的版本化测试存档和空错误。记录访问次数，用于证明拒绝发生在读取之前。
	if err := adapter.registerArchiveExport(b, func(context.Context) (json.RawMessage, error) {
		calls++
		return json.RawMessage(`{"version":1}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	grants := []string{"cap:" + capability}
	for _, caller := range []broker.Caller{
		broker.BuiltinCaller("market-v2"),
		{ID: "market-v2", Kind: module.KindConnector},
		{ID: "market-v2", Kind: module.KindPlugin, Grants: grants},
		{ID: "other", Kind: module.KindConnector, Grants: grants},
	} {
		if _, err := b.Call(t.Context(), caller, capability, nil); !errors.Is(err, broker.ErrCapabilityDenied) || calls != 0 {
			t.Fatalf("未拦截 %v, %v", caller, err)
		}
	}
	if _, err := b.Call(t.Context(), broker.Caller{ID: "market-v2", Kind: module.KindConnector, Grants: grants}, capability, nil); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}

// TestExternalCalendarFields 输入测试上下文 t，无返回值。可选日历响应不得跨模块导航、关联项目或创建提醒，否则失败。
func TestExternalCalendarFields(t *testing.T) {
	// 输入请求 r 与响应写入器 w。模拟声明及附有越权字段的公开消息，不访问网络，无返回值或外部错误。
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"id":"market-v2","provides":{"capabilities":[{"id":"market-v2.calendar.v1","effect":"read","visibility":"public"}]}}`)
			return
		}
		fmt.Fprint(w, `{"items":[{},{"id":"e1","ref":"us:AAPL","title":"测试","start_at":"2026-01-01T00:00:00Z","end_at":"2026-01-02T00:00:00Z","source":"task","remind_minutes":5,"project_id":"p1","link":{"module":"notes"}}]}`)
	})
	adapter := externalReads{spec: module.Manifest{ID: "market-v2"}, proxy: proxy}
	out, err := adapter.calendarItems(t.Context(), broker.BuiltinCaller("schedule"), nil)
	if err != nil {
		t.Fatal(err)
	}
	items := out.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["source"] != "market" || items[0]["remind_minutes"] != -1 || items[0]["project_id"] != nil || items[0]["link"].(map[string]string)["module"] != "market-v2" {
		t.Fatal(items)
	}
}

// TestBriefRecipient 输入测试上下文，无返回值。用空代理验证其他主体在读取清单前即被拒绝，错误由断言报告。
func TestBriefRecipient(t *testing.T) {
	a := &externalReads{}
	call := a.handler("market-v2.briefing.v1")
	for _, caller := range []broker.Caller{broker.BuiltinCaller("other"), {ID: "briefing", Kind: module.KindPlugin}, {ID: "briefing", Kind: module.KindConnector}} {
		if _, err := call(t.Context(), caller, nil); !errors.Is(err, broker.ErrCapabilityDenied) {
			t.Fatal(caller, err)
		}
	}
}
