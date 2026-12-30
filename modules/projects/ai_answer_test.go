// 助手的最终响应只交给发起本轮确认的身份。模拟模型按顺序产生增量，便于精确复现回答返回前切换会话。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/ai"
)

// answerFixture 复用项目的模拟配置和请求记录。after 回调在最后一段文字生成后、处理器取回结果前执行。
type answerFixture struct {
	captureAI
	after func()
}

// Stream 接收 ctx（可取消上下文）、req（最终发送的模型消息）与 delta（增量接收函数）。
// 返回固定模型结果或请求取消错误。刻意拆开资料序号与标题，确保完整回答才会进入过滤和分段。
func (f *answerFixture) Stream(ctx context.Context, req ai.Request, delta func(string)) (ai.Result, error) {
	f.calls++
	f.last = req
	for _, part := range []string{"需要确认[资", "料2]\n【证据", "缺口】\n交付日期缺失\n【建议】\n查看计划[资料99]"} {
		if err := ctx.Err(); err != nil {
			return ai.Result{}, err
		}
		delta(part)
	}
	if f.after != nil {
		f.after()
	}
	return ai.Result{Model: f.model}, nil
}

// TestAssistantAnswerEvidence 接收 t（*testing.T 测试上下文），无返回值。资料顺序、预览与发送的正文、身份复核出现偏差时失败。
func TestAssistantAnswerEvidence(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "回答范围"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: project.ID, Title: "待核实的任务"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &answerFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	owner := "first"
	// DraftOwner 接收模拟 HTTP 请求，返回本次测试的当前身份，无异常。回调与模型串行执行，无共享并发写入。
	m.DraftOwner = func(*http.Request) string { return owner }
	// preview 接收 route（当前项目相对地址）和 input（本轮选择），返回一次性确认和实际预览内容。缺失确认立即失败。
	preview := func(route string, input any) (string, string) {
		t.Helper()
		got := aiPost(t, m, route+"/preview", input)
		var view struct{ Confirmation, Content string }
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Confirmation == "" {
			t.Fatal(got.Code, got.Body)
		}
		return view.Confirmation, view.Content
	}
	route := project.ID + "/ai/ask"
	in := assistantInput{Project: true, Task: true, TaskID: task.ID, Question: "还需核实什么？"}
	token, content := preview(route, in)
	in.Confirmation = token
	got := aiPost(t, m, route, in)
	var answer struct {
		Inference, Gaps, Suggestion string
		Sources                     []assistantSource
	}
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || answer.Inference != "需要确认[资料2]" || answer.Gaps != "交付日期缺失" || answer.Suggestion != "查看计划[资料99]" {
		t.Fatal("回答分段错误", got.Code, got.Body)
	}
	if len(answer.Sources) != 2 || answer.Sources[0].ID != project.ID || answer.Sources[1].ID != task.ID ||
		len(client.last.Messages) != 1 || client.last.Messages[0].Content != content || !strings.Contains(content, "资料 2 · task") {
		t.Fatal("伪造编号新增来源或发送材料与预览不符")
	}
	// 在模拟模型已经收到请求并生成文字时更换身份。无法撤回外发请求，但不能向新身份展示原文或候选。
	client.after = func() { owner = "second" }
	in.Confirmation, _ = preview(route, in)
	got = aiPost(t, m, route, in)
	if got.Code != 409 || strings.Contains(got.Body.String(), task.Title) || strings.Contains(got.Body.String(), answer.Gaps) || client.calls != 2 {
		t.Fatal("身份变化后仍返回回答或来源", got.Code)
	}
	owner = "first"
	route = project.ID + "/ai/report-polish"
	polish := polishInput{Field: "next", Text: "重新核实交付计划"}
	polish.Confirmation, _ = preview(route, polish)
	got = aiPost(t, m, route, polish)
	if got.Code != 409 || strings.Contains(got.Body.String(), answer.Gaps) || client.calls != 3 {
		t.Fatal("旧身份的候选被交给新会话", got.Code)
	}
}

// TestAssistantTaskContextVersion 接收 t（*testing.T），无返回值。只选项目简介时，任务变动仍应撤销预览和未交付回答。
func TestAssistantTaskContextVersion(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "会话归属"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: project.ID, Title: "未选择的任务标题", Description: "不外发的任务详情"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &answerFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	route := project.ID + "/ai/ask"
	in := assistantInput{TaskID: task.ID, Project: true, Question: "请解释项目范围"}
	// 无参数、无返回值。只许可本次项目简介，不把用于会话校验的任务文字混入正文。
	preview := func() {
		t.Helper()
		in.Confirmation = ""
		got := aiPost(t, m, route+"/preview", in)
		var reply struct{ Confirmation, Content string }
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &reply) != nil || reply.Confirmation == "" ||
			strings.Contains(reply.Content, task.Title) || strings.Contains(reply.Content, task.Description) {
			t.Fatal("预览包含未选任务或缺少确认", got.Code)
		}
		in.Confirmation = reply.Confirmation
	}
	// 无参数、无返回值。在模拟模型回调中串行更新任务，不使用定时等待。任何写入失败都应终止用例。
	edit := func() {
		t.Helper()
		task.Description += "（调整）"
		task, err = st.UpdateTask(task.ID, *task)
		if err != nil {
			t.Fatal(err)
		}
	}
	preview()
	edit()
	if got := aiPost(t, m, route, in); got.Code != 409 || client.calls != 0 {
		t.Fatal("沿用旧任务会话发送了项目资料", got.Code)
	}
	preview()
	client.after = edit
	if got := aiPost(t, m, route, in); got.Code != 409 || client.calls != 1 || strings.Contains(got.Body.String(), "交付日期缺失") {
		t.Fatal("任务更新后仍返回上一版回答", got.Code)
	}
}

// deliveryFixture 在两段合法的任务数据之间执行身份或项目变更，模拟忽略取消信号的提供方。
type deliveryFixture struct {
	captureAI
	between func()
	stopped bool
}

// Stream 接收 ctx（context.Context，本次请求）、req（ai.Request，已确认内容）和 delta（字符串增量回调）。
// 同步返回成功结果和空错误，即使已被取消也继续回调，检查调用方能否自行阻止迟到内容。
func (f *deliveryFixture) Stream(ctx context.Context, req ai.Request, delta func(string)) (ai.Result, error) {
	f.calls++
	f.last = req
	delta(`[{"title":"前段`)
	f.between()
	f.stopped = ctx.Err() != nil
	delta(`迟到内容"}]`)
	return ai.Result{Model: f.model}, nil
}

// TestProjectAIDelivery 接收 t（*testing.T，测试上下文），无返回值。
// 不依赖计时或网络，按顺序模拟撤权、目标版本变化和回收。部分回答被标为完成或失效任务仍能交付时失败。
func TestProjectAIDelivery(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "交付边界"})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "一期"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &deliveryFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	owner := ""
	// DraftOwner 接收当前 HTTP 请求，返回串行模拟的身份，空串表示暂时无法识别用户，无错误。
	m.DraftOwner = func(*http.Request) string { return owner }
	base := p.ID + "/ai/"
	if got := aiPost(t, m, base+"policy", aiPolicySnapshot{Policy: "disabled", Updated: p.UpdatedAt}); got.Code != http.StatusForbidden {
		t.Fatal("身份缺失时未拒绝修改授权", got.Code)
	}
	owner = "first"
	if got := aiPost(t, m, base+"decompose-plan/preview", map[string]string{"prompt": "拆分需求", "milestone_id": "missing"}); got.Code != http.StatusConflict {
		t.Fatal("里程碑失效后仍返回预览", got.Code)
	}

	// send 接收 action（string，操作）、in（请求字段）及 between（无参模拟变更），返回状态码和响应正文。
	// 预览必须成功，且确认只调用一次模型，防止用取材阶段的失败冒充交付阶段的拦截。
	send := func(action string, in map[string]any, between func()) (int, string) {
		t.Helper()
		owner = "first"
		client.between = between
		before := client.calls
		got := aiPost(t, m, base+action+"/preview", in)
		var view struct{ Confirmation string }
		if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Confirmation == "" || client.calls != before {
			t.Fatal("预览不符合预期", got.Code, got.Body)
		}
		in["confirmation"] = view.Confirmation
		got = aiPost(t, m, base+action, in)
		if client.calls != before+1 {
			t.Fatal("模型调用次数异常", client.calls)
		}
		return got.Code, got.Body.String()
	}
	// switchOwner 无参数和返回值，在模型完成前更换身份，模拟同一请求失去原授权。
	switchOwner := func() { owner = "second" }
	// checkStream 接收 between（两段响应间的操作），无返回值。已发出的增量无法撤回，必须阻止后续增量并显式通知失败。
	checkStream := func(between func()) {
		t.Helper()
		code, body := send("summary", map[string]any{"days": 7}, between)
		if code != http.StatusOK || !strings.Contains(body, "前段") || !strings.Contains(body, `"error"`) ||
			strings.Contains(body, "迟到内容") || strings.Contains(body, `"done"`) {
			t.Fatal("撤权后的流仍可交付", code, body)
		}
	}
	checkStream(switchOwner)
	// changeTarget 无参数和返回值。仅修改里程碑说明，确保标题相同时也检查版本，写入失败立即终止测试。
	changeTarget := func() {
		ms.Description = "范围变更"
		if _, err := st.UpdateMilestone(ms.ID, *ms); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []func(){switchOwner, changeTarget} {
		code, body := send("decompose-plan", map[string]any{"prompt": "拆分需求", "milestone_id": ms.ID}, change)
		if code != http.StatusConflict || strings.Contains(body, "前段") || strings.Contains(body, "迟到内容") {
			t.Fatal("仍可取得失效候选", code, body)
		}
	}
	// 无参数及返回值。回收使用独立于模型的请求上下文，提交失败时立即停止，不能靠后续身份复核代替主动取消。
	checkStream(func() {
		impact, _, err := m.previewProject(t.Context(), p.ID, m.confirmationFor(&http.Request{}))
		if err != nil {
			t.Fatal(err)
		}
		if err := m.changeProject(t.Context(), p.ID, impact.Token, "", m.confirmationFor(&http.Request{})); err != nil {
			t.Fatal(err)
		}
	})
	if !client.stopped {
		t.Fatal("回收后在途模型仍未取消")
	}
}

// TestAssistantWindowBinding 接收 t（*testing.T），无返回值。模拟页面漏收通知，首次预览前切换任务、身份或撤销均须失败。
// 所有变更均在两个 HTTP 请求之间串行执行，不依赖定时器，失败时不应调用模拟模型。
func TestAssistantWindowBinding(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "窗口范围"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "其他项目"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "未选标题", Description: "未选详情"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &answerFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	owner := "first"
	// 接收当前 HTTP 请求，返回串行测试使用的身份字符串，无错误。不会把真实凭据交给模拟模型。
	m.DraftOwner = func(*http.Request) string { return owner }
	router := chi.NewRouter()
	m.Mount(router)
	// read 接收项目标识与预期 HTTP 状态码，返回任务窗口快照。拒绝时不能泄露任务标题，成功必须提供完整范围。
	read := func(project string, status int) assistantContext {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+project+"/ai/context?task_id="+task.ID, nil))
		var v assistantContext
		if w.Code != status || status != 200 && strings.Contains(w.Body.String(), task.Title) {
			t.Fatal("窗口可见性错误", w.Code)
		}
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Session.Project != project || v.Session.Task != task.ID || len(v.Session.Revision) != 64) {
			t.Fatal("未固定项目任务窗口")
		}
		return v
	}
	view := read(p.ID, 200)
	route := p.ID + "/ai/ask"
	in := assistantInput{Session: &view.Session, TaskID: task.ID, Project: true, Question: "项目范围是什么？"}
	// reject 无参数及返回值。必须在预览阶段拒绝旧窗口，即使只选择项目、未勾选任务。
	reject := func() {
		t.Helper()
		if got := aiPost(t, m, route+"/preview", in); got.Code != 409 || client.calls != 0 {
			t.Fatal("未拒绝过期窗口", got.Code)
		}
	}
	in.TaskID = ""
	reject()
	in.TaskID = task.ID
	owner = "second"
	reject()
	owner = "first"
	task.Description += "已修改"
	if _, err = st.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	reject()
	view = read(p.ID, 200)
	st.aiRuns.cancel(p.ID)
	reject()
	view = read(p.ID, 200)
	got := aiPost(t, m, route+"/preview", in)
	var preview struct {
		Confirmation, Content string
		Evidence              assistantEvidence
	}
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &preview) != nil || preview.Confirmation == "" ||
		preview.Evidence.Session != view.Session || len(preview.Evidence.Sources) != 1 || preview.Evidence.Sources[0].ID != p.ID ||
		strings.Contains(got.Body.String(), task.Title) || strings.Contains(got.Body.String(), task.Description) {
		t.Fatal("重新读取后的资料与选择不符", got.Code)
	}
	in.Confirmation = preview.Confirmation
	got = aiPost(t, m, route, in)
	var answer assistantEvidence
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || answer.Session != view.Session ||
		!slices.Equal(answer.Sources, preview.Evidence.Sources) || client.calls != 1 || len(client.last.Messages) != 1 ||
		client.last.Messages[0].Content != preview.Content || strings.Contains(preview.Content, view.Session.Revision) || strings.Contains(preview.Content, task.ID) {
		t.Fatal("交付资料与预览不一致或向模型泄露了会话范围", got.Code)
	}
	// 两个禁用项目应当采用相同的任务归属检查。允许打开规则入口，但不能借此恢复上次问答记录。
	for _, id := range []string{p.ID, other.ID} {
		policy, e := st.aiPolicy(t.Context(), id)
		if e != nil {
			t.Fatal(e)
		}
		policy.Policy = "disabled"
		if _, e = st.setAIPolicy(t.Context(), id, policy); e != nil {
			t.Fatal(e)
		}
	}
	read(other.ID, 404)
	disabled := read(p.ID, 200)
	if disabled.Policy != "disabled" || disabled.TaskTitle != "" || disabled.Configured || len(disabled.Recent) != 0 {
		t.Fatal("禁用项目返回了任务或调用详情")
	}
}
