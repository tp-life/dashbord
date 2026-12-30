// 项目助手协议用例只使用项目自己的存储、模拟模型和原生 JSON 消息，不访问笔记私有数据或网络。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestAssistantSelectedPages 接收 t（隔离测试上下文），无返回值。范围、版本、发送前撤销和消息脱敏任一失效时失败。
func TestAssistantSelectedPages(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "资料授权", Description: "未选项目说明"})
	if err != nil {
		t.Fatal(err)
	}
	root := "main"
	p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.changeKnowledge(t.Context(), p.ID, knowledgeCommand{Expected: p.UpdatedAt, Add: "shared"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &answerFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	// 两个开关分别允许内置提供者和关闭受限模式，测试不依赖外部宿主配置。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	var reads atomic.Int32
	var withdraw atomic.Int32
	at := time.Date(2026, 12, 30, 12, 0, 0, 37, time.UTC)
	// 接收宿主上下文、调用身份及版本请求，返回两篇本地协议消息。按调用次数模拟确认完成后、模型外发前的撤权。
	err = m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeSelection, Visibility: "compiled_only", Effect: "read"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			raw, ok := arg.(json.RawMessage)
			var choices []struct {
				ID, Root string
				At       time.Time
			}
			if !ok || caller.ID != "projects" || json.Unmarshal(raw, &choices) != nil || len(choices) != 2 ||
				choices[0].ID != "child" || choices[0].Root != "main" || choices[1].ID != "shared" || choices[1].Root != "shared" ||
				!choices[0].At.Equal(at) || !choices[1].At.Equal(at) || reads.Add(1) == withdraw.Load() {
				return nil, broker.ErrCapabilityDenied
			}
			return json.Marshal([]map[string]any{
				{"id": "child", "title": "第一篇", "at": at, "content": "核对日期\nTOKEN=private-example"},
				{"id": "shared", "title": "第二篇", "at": at, "content": "确认交付"},
			})
		})
	if err != nil {
		t.Fatal(err)
	}
	route := p.ID + "/ai/ask"
	in := assistantInput{Question: "哪些结论需要确认？", Pages: []assistantChoice{{ID: "child", At: at}, {ID: "shared", At: at}}}
	// approve 无参数，返回当前版本的短期确认。预览包含未选资料或泄露敏感字段时终止测试。
	approve := func() string {
		t.Helper()
		got := aiPost(t, m, route+"/preview", in)
		var answer struct{ Confirmation, Content string }
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || answer.Confirmation == "" ||
			!strings.Contains(answer.Content, "确认交付") || strings.Contains(answer.Content, "private-example") || strings.Contains(answer.Content, p.Description) {
			t.Fatal("选中资料的预览范围错误", got.Code)
		}
		return answer.Confirmation
	}
	in.Confirmation = approve()
	withdraw.Store(reads.Load() + 2)
	if w := aiPost(t, m, route, in); w.Code == http.StatusOK || client.calls != 0 {
		t.Fatal("撤权后仍向模型发送")
	}
	withdraw.Store(0)
	in.Confirmation = approve()
	if w := aiPost(t, m, route, in); w.Code != 200 || client.calls != 1 || !strings.Contains(client.last.Messages[0].Content, "第一篇") || strings.Contains(client.last.Messages[0].Content, "private-example") {
		t.Fatal("实际模型请求与预览不符", w.Code)
	}
	// 模型已拿到正文，随后笔记上锁。只在最终复核时拒绝能力，确保已生成的文字和旧摘录都不会交付。
	// after 无参数、返回值或错误，顺序执行，不使用休眠来猜测处理器的进度。
	client.after = func() { withdraw.Store(reads.Load() + 1) }
	in.Confirmation = approve()
	if w := aiPost(t, m, route, in); w.Code != http.StatusConflict || client.calls != 2 ||
		strings.Contains(w.Body.String(), "第一篇") || strings.Contains(w.Body.String(), "交付日期缺失") {
		t.Fatal("模型完成后未重新核对资料权限", w.Code)
	}
	withdraw.Store(0)

	// stop 在最后一个模型增量之后同步送达，模拟提供方无视取消并返回成功。停止后禁止再次调取笔记。
	// after 无参数、无返回值，停止接口失败时直接终止测试。
	var stoppedAt int32
	client.after = func() {
		stoppedAt = reads.Load()
		if reply := aiPost(t, m, p.ID+"/ai/stop", struct{}{}); reply.Code != http.StatusOK {
			t.Fatal("未确认停止", reply.Code)
		}
	}
	in.Confirmation = approve()
	if w := aiPost(t, m, route, in); w.Code == http.StatusOK || client.calls != 3 || stoppedAt == 0 || reads.Load() != stoppedAt ||
		strings.Contains(w.Body.String(), "第一篇") || strings.Contains(w.Body.String(), "交付日期缺失") {
		t.Fatal("停止后仍有资料读取或向窗口交付了迟到回答", w.Code)
	}
	if w := aiPost(t, m, route, in); w.Code != http.StatusConflict || reads.Load() != stoppedAt || client.calls != 3 {
		t.Fatal("停止后重放了旧确认", w.Code)
	}
	in.Pages[1] = in.Pages[0]
	if w := aiPost(t, m, route+"/preview", in); w.Code != 409 {
		t.Fatal("允许重复资料")
	}
}

// TestAssistantDisabledTools 接收 t（隔离测试上下文），无返回值。禁用项目外发后，规则报告和普通资料检索应独立可用。
// 模拟模型刻意保持已配置，确保界面确实根据项目规则隐藏润色，而非因为缺少模型而降级。
func TestAssistantDisabledTools(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "手动复盘"})
	if err != nil {
		t.Fatal(err)
	}
	root := "main"
	p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &root})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "核实交付", Status: TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	// 只注册普通目录查询，故意不提供任何模型取材能力。两个开关分别允许内置提供者并关闭受限模式。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	// query 接收上下文、调用方和本地协议参数，返回已授权资料的标题投影。请求扩大范围时拒绝服务。
	query := func(_ context.Context, caller broker.Caller, arg any) (any, error) {
		raw, ok := arg.(json.RawMessage)
		var scope activityNotes
		if !ok || caller.ID != "projects" || json.Unmarshal(raw, &scope) != nil || scope.Query != "交付" ||
			len(scope.Roots) != 1 || scope.Roots[0] != root || len(scope.Pages) != 0 {
			return nil, broker.ErrCapabilityDenied
		}
		return json.Marshal([]map[string]any{{"id": "child", "title": "交付清单", "at": task.CreatedAt}})
	}
	if err := m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeQuery, Visibility: "compiled_only", Effect: "read"}, nil, query); err != nil {
		t.Fatal(err)
	}
	if w := aiPost(t, m, p.ID+"/ai/policy", aiPolicySnapshot{Policy: "disabled", Updated: p.UpdatedAt}); w.Code != http.StatusOK {
		t.Fatal("禁止外发失败", w.Code)
	}
	day := task.CreatedAt.UTC().Format(time.DateOnly)
	var report reportPreview
	w := aiPost(t, m, p.ID+"/reports/preview", reportRequest{Kind: "day", Day: day, End: day, Zone: "UTC"})
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.CanPolish || !strings.Contains(report.Body, task.Title) {
		t.Fatal("禁用后无法独立生成规则报告或仍显示润色", w.Code)
	}
	var hits activityPage
	w = aiPost(t, m, p.ID+"/activity/query", activityRequest{Scope: "project", Source: "note", Query: "交付"})
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &hits) != nil || len(hits.Items) != 1 || hits.Items[0].ID != "child" || client.calls != 0 {
		t.Fatal("禁用后普通资料范围错误或意外调用模型", w.Code)
	}
}

// TestReportPolishScope 接收 t（隔离测试上下文），无返回值。模型收到项目事实、敏感段落、错栏或重放请求时失败。
func TestReportPolishScope(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "不得自动发送的项目名", Description: "未选项目说明"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	route := p.ID + "/ai/report-polish"
	in := polishInput{Field: "reflection", Text: "还需核对三处差异"}
	for _, invalid := range []polishInput{{Field: "body", Text: in.Text}, {Field: "reflection", Text: "TOKEN=fixture-private"}} {
		if got := aiPost(t, m, route+"/preview", invalid); got.Code != 400 {
			t.Fatal("无效段落获得确认", got.Code)
		}
	}
	// preview 无参数，返回单栏确认。预览只能包含人工段落，不能带入生成的报告或本机证据。
	preview := func() string {
		t.Helper()
		var result struct{ Content, Confirmation string }
		got := aiPost(t, m, route+"/preview", in)
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &result) != nil || result.Content != in.Text || result.Confirmation == "" {
			t.Fatal("润色预览范围有误")
		}
		return result.Confirmation
	}
	in.Confirmation = preview()
	other := in
	other.Field = "next"
	if got := aiPost(t, m, route, other); got.Code != 409 || client.calls != 0 {
		t.Fatal("跨栏目复用确认")
	}
	in.Confirmation = preview()
	if got := aiPost(t, m, route, in); got.Code != 200 || client.calls != 1 || len(client.last.Messages) != 1 || client.last.Messages[0].Content != in.Text {
		t.Fatal("润色外发内容不符合选择", got.Code)
	}
	if got := aiPost(t, m, route, in); got.Code != 409 || client.calls != 1 {
		t.Fatal("重复使用已消费确认")
	}
}
