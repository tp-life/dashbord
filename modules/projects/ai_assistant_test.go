// 项目助手用例使用隔离的工作台数据库和模拟模型，覆盖单轮范围、授权版本及跨端恢复，不访问网络。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// TestAssistantIsolation 接收 t（*testing.T），无返回值。跨项目、跨身份、过期或重复确认有任一触发模型即失败。
func TestAssistantIsolation(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	owner := "owner"
	// 输入已认证的 HTTP 请求指针，返回本次模拟的所有者，无异常。用例顺序切换身份，不并发共享。
	m.DraftOwner = func(*http.Request) string { return owner }
	p, err := st.CreateProject(Project{Name: "工作区", Description: "未选择项目说明"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "另一项目"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "准备交付", Status: "todo", Description: "核对版本\nTOKEN=fixture-private\n/Users/private/example"})
	if err != nil {
		t.Fatal(err)
	}
	in := assistantInput{TaskID: task.ID, Task: true, Question: "还缺少什么？"}
	if got := aiPost(t, m, other.ID+"/ai/ask/preview", in); got.Code != 409 || strings.Contains(got.Body.String(), task.Title) {
		t.Fatal("跨项目任务通过校验")
	}
	// preview 无参数，返回一次性确认字符串。来源缺失、泄露未选择资料或预览触发模型时失败。
	preview := func() string {
		t.Helper()
		got := aiPost(t, m, p.ID+"/ai/ask/preview", in)
		var reply struct {
			Confirmation string
			Content      string
		}
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &reply) != nil || reply.Confirmation == "" || !strings.Contains(reply.Content, task.Title) {
			t.Fatalf("预览失败 %s", got.Body)
		}
		for _, hidden := range []string{p.Description, "fixture-private", "/Users/private"} {
			if strings.Contains(reply.Content, hidden) {
				t.Fatal("预览越界")
			}
		}
		return reply.Confirmation
	}
	in.Confirmation = preview()
	owner = "other"
	if got := aiPost(t, m, p.ID+"/ai/ask", in); got.Code != 409 {
		t.Fatal("确认跨身份使用")
	}
	owner = "owner"
	in.Confirmation = preview()
	if stopped := aiPost(t, m, p.ID+"/ai/stop", struct{}{}); stopped.Code != 200 {
		t.Fatal("未收到停止回执", stopped.Body)
	}
	if got := aiPost(t, m, p.ID+"/ai/ask", in); got.Code != 409 || !st.allowsAI(t.Context(), p.ID) {
		t.Fatal("本机停止未作废待发送确认，或误改了项目规则")
	}
	in.Confirmation = preview()
	task.Description = "新的资料"
	if _, err = st.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	if got := aiPost(t, m, p.ID+"/ai/ask", in); got.Code != 409 {
		t.Fatal("来源变化未失效")
	}
	in.Confirmation = preview()
	if client.calls != 0 {
		t.Fatal("预览时调用模型")
	}
	got := aiPost(t, m, p.ID+"/ai/ask", in)
	var answer struct{ Sources []assistantSource }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || len(answer.Sources) != 1 || answer.Sources[0].ID != task.ID || answer.Sources[0].Updated.IsZero() {
		t.Fatalf("引用错误 %s", got.Body)
	}
	if replay := aiPost(t, m, p.ID+"/ai/ask", in); replay.Code != 409 || client.calls != 1 {
		t.Fatal("重复发送了请求")
	}
	if records := st.aiRuns.history(p.ID, owner, ""); len(records) != 1 || records[0].Action != "stop" || len(st.aiRuns.history(p.ID, owner, task.ID)) != 1 {
		t.Fatal("调用记录跨会话")
	}
	in.Confirmation = preview()
	if got := aiPost(t, m, p.ID+"/ai/policy", aiPolicySnapshot{Policy: "disabled", Updated: p.UpdatedAt}); got.Code != 200 {
		t.Fatal(got.Body)
	}
	for _, action := range []string{"ask", "summary", "commit-message", "diagnose", "decompose-plan", "report-polish"} {
		if got := aiPost(t, m, p.ID+"/ai/"+action+"/preview", in); got.Code != 403 {
			t.Fatal("未拦截禁用项目", action, got.Code)
		}
	}
	version, err := st.aiPolicy(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟同一账号重新读到禁用后的项目窗口。恢复许可不能沿用最初的任务会话。
	access := assistantAccess{project: p.ID, owner: owner, generation: st.aiRuns.generation(p.ID)}
	window := access.session(version, time.Time{})
	version.Policy = "review"
	if _, err = st.setAIPolicy(t.Context(), p.ID, version, owner, &window); err != nil {
		t.Fatal(err)
	}
	if got := aiPost(t, m, p.ID+"/ai/ask", in); got.Code != 409 || client.calls != 1 {
		t.Fatal("恢复使用后旧票据重新生效")
	}
}

// TestProjectAIPolicyTransfer 接收 t（*testing.T）并建立两个独立项目库，无返回值。
// 规则未进入项目载荷、旧版本恢复放宽限制、合入产生回环或同一份内容不能收敛时失败。
func TestProjectAIPolicyTransfer(t *testing.T) {
	ctx := t.Context()
	_, left := openTestProjectsStore(t)
	wb, right := openTestProjectsStore(t)
	p, err := left.CreateProject(Project{Name: "独立授权"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := NewProjectsAdapter(left), NewProjectsAdapter(right)
	old, err := a.ExportEntity(ctx, "project", p.ID, syncer.ExportOpts{})
	if err != nil || old == nil {
		t.Fatal(err)
	}
	if _, err = left.setAIPolicy(ctx, p.ID, aiPolicySnapshot{Policy: "disabled", Updated: p.UpdatedAt}, "", nil); err != nil {
		t.Fatal(err)
	}
	rec, err := a.ExportEntity(ctx, "project", p.ID, syncer.ExportOpts{})
	if err != nil || rec == nil || !bytes.Contains(rec.Payload, []byte(`"ai_policy":"disabled"`)) {
		t.Fatal("项目未携带禁用规则", err)
	}
	rec.HLC = "1800000000000-00001-first"
	if res, err := b.ApplyRemote(ctx, *rec, nil, syncer.ApplyOpts{LocalDeviceID: "second"}); err != nil || !res.Applied || res.NeedsPush {
		t.Fatal(res, err)
	}
	if got, err := b.ExportEntity(ctx, "project", p.ID, syncer.ExportOpts{}); err != nil || got == nil || got.Hash != rec.Hash {
		t.Fatal("重新导出不收敛", err)
	}
	for _, record := range []syncer.ChangeRecord{*old, *rec} {
		if _, err = b.RestoreSnapshot(ctx, []syncer.ChangeRecord{record}, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		v, err := right.aiPolicy(ctx, p.ID)
		if err != nil || v.Policy != "disabled" {
			t.Fatal("还原时丢失限制", err)
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("同步产生回环", n, err)
	}
	if hits, err := right.searchProjects(ctx, projectQuery{Query: "独立", ForAI: true, Limit: 5}); err != nil || len(hits) != 0 {
		t.Fatal("禁用后仍可通过搜索推断项目", err)
	}
	if hits, err := right.searchProjects(ctx, projectQuery{Query: "独立", Limit: 5}); err != nil || len(hits) != 1 {
		t.Fatal("用户手动检索受影响", err)
	}
}
