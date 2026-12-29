package automation

import (
	"context"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
)

// TestAutomationRuleTriggerDedupRecursionAndLocalPause 输入测试上下文，无返回值。使用本地工具替身检查去重、递归、暂停与动作身份，异常报告失败。
func TestAutomationRuleTriggerDedupRecursionAndLocalPause(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatalf("wb: %v", err)
	}

	b := broker.New(func(string) bool { return true }, func() bool { return false }, nil)
	// 输入模块标识，测试目录只暴露本地显式注册的动作，无外部权限查询。
	reg := toolregistry.New(st, b, func(string) bool { return true })
	var calls int
	var afterWrite func()
	// 输入执行上下文、调用身份和版本化 JSON 请求，检查幂等键并统计调用次数，返回空结果，不访问真实笔记。
	invoke := func(_ context.Context, call toolregistry.CallContext, raw json.RawMessage) (any, error) {
		var args struct{ ID string }
		if err := json.Unmarshal(raw, &args); err != nil || args.ID == "" || call.IdemKey == "" {
			t.Errorf("缺少写入身份 %v", err)
		}
		calls++
		if afterWrite != nil {
			afterWrite()
		}
		return nil, nil
	}
	if err := reg.Register(toolregistry.ToolSpec{Name: "notes_create", Risk: toolregistry.RiskWrite, AutoAction: true, Invoke: invoke}); err != nil {
		t.Fatal(err)
	}

	eng := New(st, wb, reg, nil, events.New())

	// 1. Disallowed action (read-only / non-AutoAction) is rejected.
	if _, err := eng.SaveRule(Rule{
		Name:    "bad",
		Enabled: true,
		Trigger: TriggerSpec{EventType: "github.alert"},
		Actions: []ActionSpec{{Tool: "notes_read", ArgsTemplate: map[string]any{"id": "x"}}},
	}); err == nil {
		t.Fatalf("expected non-AutoAction tool to be rejected")
	}

	// 2. Valid rule creating a note on github release event.
	rule, err := eng.SaveRule(Rule{
		Name:    "Release -> Note",
		Enabled: true,
		Trigger: TriggerSpec{
			EventType: "github.alert",
			Filters:   []FilterRule{{Field: "kind", Op: "eq", Value: "release"}},
		},
		Actions: []ActionSpec{{
			Tool: "notes_create",
			ArgsTemplate: map[string]any{
				"title":    "升级评估：{{.repo}}",
				"markdown": "版本：{{.title}}",
			},
		}},
	})
	if err != nil {
		t.Fatalf("SaveRule: %v", err)
	}

	ev := events.Event{
		Type:    "github.alert",
		Summary: "v2.0.0",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.0", "dedup_key": "gh:rel:2.0.0"},
	}
	eng.HandleEvent(context.Background(), ev)
	// Duplicate event on same device is deduplicated.
	eng.HandleEvent(context.Background(), ev)

	runs, err := eng.ListRuns(20)
	if err != nil || calls != 1 || len(runs) != 1 || runs[0].Status != "ok" {
		t.Fatalf("expected 1 ok run after dedup, got %+v (err=%v)", runs, err)
	}

	// Verify deterministic ID is stable across devices.
	if id1, id2 := DeterministicID(rule.ID, "gh:rel:2.0.0"), DeterministicID(rule.ID, "gh:rel:2.0.0"); id1 != id2 || id1 == "" {
		t.Fatalf("expected stable deterministic ID, got %q vs %q", id1, id2)
	}

	// 3. Recursion depth >= MaxRecursionDepth is blocked.
	evDeep := events.Event{
		Type:    "github.alert",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.1", "dedup_key": "gh:rel:2.0.1", "automation_depth": MaxRecursionDepth},
	}
	eng.HandleEvent(context.Background(), evDeep)
	runs, _ = eng.ListRuns(20)
	if len(runs) != 2 || runs[0].Status != "blocked_recursion" {
		t.Fatalf("expected blocked_recursion run, got %+v", runs)
	}

	// 4. Local pause stops execution without modifying synced rule.
	if err := eng.SaveLocalSettings(LocalSettings{EngineEnabled: true, PausedRuleIDs: []string{rule.ID}}); err != nil {
		t.Fatal(err)
	}
	evPaused := events.Event{
		Type:    "github.alert",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.2", "dedup_key": "gh:rel:2.0.2"},
	}
	eng.HandleEvent(context.Background(), evPaused)
	runs, _ = eng.ListRuns(20)
	if len(runs) != 2 {
		t.Fatalf("paused rule should not have executed, got %d runs", len(runs))
	}
	// 输入本地通知消息，若此端口被调用则说明重复通知，无返回错误。
	eng.notify = func(context.Context, NotificationV1) (string, error) { t.Error("重复投递行情"); return "", nil }
	_, err = eng.SaveRule(Rule{Name: "行情动作", Enabled: true, Trigger: TriggerSpec{EventType: "market.alert"}, Actions: []ActionSpec{{Tool: "push_notify"}, {Tool: "notes_create"}}})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	// 输入事件和动作终态，无返回值。只计入有实际终态的动作，重复事件不能产生未匹配回执。
	eng.ReportV1 = func(id string, actions map[string]string) {
		for _, state := range actions {
			counts[state]++
		}
	}
	for _, id := range []string{strings.Repeat("a", 32), strings.Repeat("a", 32), strings.Repeat("b", 32)} {
		eng.HandleEvent(t.Context(), events.Event{Type: "market.alert", Payload: map[string]any{"event_id": id, "dedup_key": id}})
	}
	if counts["shared"] != 2 || counts["ok"] != 2 || len(counts) != 2 {
		t.Fatal(counts)
	}
	// 预览输入包含完整草稿。调用真实路由检查参数渲染、共享投递和无副作用，不提交规则或调用工具。
	router := chi.NewRouter()
	eng.Mount(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("POST", "/automation/preview", strings.NewReader(`{"rule":{"trigger":{"event_type":"market.alert"},"actions":[{"tool":"push_notify"},{"tool":"notes_create","args_template":{"title":"标的 {{.ref}}"}}]},"sample":{"ref":"us:TEST"}}`)))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "标的 us:TEST") || !strings.Contains(response.Body.String(), "复用行情通知") {
		t.Fatal(response.Body.String())
	}
	// 以错误模板模拟第一个动作失败。第二个动作必须跳过，重启后同一流程仍遵守每小时一次上限。
	bad, err := eng.SaveRule(Rule{Name: "失败停止", Enabled: true, StopOnFailure: true, MaxRunsPerHour: 1, Trigger: TriggerSpec{EventType: "market.source.v1"}, Actions: []ActionSpec{{Tool: "notes_create", ArgsTemplate: map[string]any{"title": "{{"}}, {Tool: "notes_create"}}})
	if err != nil {
		t.Fatal(err)
	}
	eng.HandleEvent(t.Context(), events.Event{Type: bad.Trigger.EventType, Payload: map[string]any{"event_id": strings.Repeat("c", 32), "dedup_key": "source-one"}})
	restarted := New(st, wb, reg, nil, events.New())
	restarted.ReportV1 = eng.ReportV1
	restarted.HandleEvent(t.Context(), events.Event{Type: bad.Trigger.EventType, Payload: map[string]any{"event_id": strings.Repeat("d", 32), "dedup_key": "source-two"}})
	if counts["failed"] != 1 || counts["skipped"] != 1 || counts["limited"] != 1 {
		t.Fatal(counts)
	}
	if calls != 3 {
		t.Fatalf("两个独立行情事件应各执行一次写入，合计 %d", calls)
	}
	// 首步执行中暂停引擎。后续步骤即使配置了失败继续，也不可使用队列入列时的旧授权。
	_, err = eng.SaveRule(Rule{Name: "中途撤权", Enabled: true, Trigger: TriggerSpec{EventType: "fixture.revoke"}, Actions: []ActionSpec{{Tool: "notes_create"}, {Tool: "notes_create"}}})
	if err != nil {
		t.Fatal(err)
	}
	// 无参数、无返回值，在首次写入完成时持久化停用设置，存储错误使测试失败。
	afterWrite = func() {
		if err := eng.SaveLocalSettings(LocalSettings{}); err != nil {
			t.Fatal(err)
		}
	}
	eng.HandleEvent(t.Context(), events.Event{Type: "fixture.revoke"})
	if calls != 4 {
		t.Fatalf("撤销后仍有副作用，调用数 %d", calls)
	}
}
