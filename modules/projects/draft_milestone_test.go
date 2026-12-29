// 本机里程碑草稿只通过模块公开入口提交。用单独的 SQLite 临时库模拟中断，避免改动实际项目或同步配置。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestMilestoneDraftDependencies 接收 t（测试上下文），无返回值。若父项未登记即接受子项、误绑同名记录、
// 编辑冲突被覆盖或补领回执再次入队，立即停止测试。模拟的网络重试按用户确认顺序串行执行。
func TestMilestoneDraftDependencies(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "依赖项目"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "同名记录"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "发布"}); err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 接收当前请求，返回模拟的固定用户标识，不读取实际会话或凭据。
	m.DraftOwner = func(*http.Request) string { return "local" }
	scope, err := st.localDraftScope(t.Context(), "local")
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	m.Mount(router)
	// post 接收类型路径、提交载荷与预期状态码，返回响应正文。序列化失败或错误响应泄漏内部信息时终止。
	post := func(path string, body any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/drafts/v1/"+path, bytes.NewReader(raw)))
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte("模拟登记中断")) {
			t.Fatal(path, w.Code)
		}
		return w.Body.Bytes()
	}
	parent := milestoneDraftRequest{Scope: scope.ID, Project: p.ID, Operation: uuid.NewString()}
	parent.Input.Title = "发布"
	parent.Input.RemindMinutes = NoReminder
	child := taskDraftRequest{Scope: scope.ID, Project: p.ID, Operation: uuid.NewString(), MilestoneOperation: parent.Operation,
		Input: draftTaskInput{Title: "准备", Status: TaskTodo, AllDay: true, RemindMinutes: NoReminder}}
	post("tasks", child, 409)
	// 此回调接收同步模块、实体和删除标记，模拟正文提交后本机账本不可用，固定返回可识别的内部错误。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("模拟登记中断") })
	post("milestones", parent, 503)
	post("tasks", child, 409)
	wb.SetSyncHook(nil)
	// confirm 无参数，返回已确认的里程碑。若范围、操作号或里程碑身份错误则终止当前测试。
	confirm := func() Milestone {
		t.Helper()
		var reply struct {
			Scope     string    `json:"scope"`
			Operation string    `json:"operation_id"`
			Milestone Milestone `json:"milestone"`
		}
		if json.Unmarshal(post("milestones", parent, 200), &reply) != nil || reply.Scope != scope.ID || reply.Operation != parent.Operation || reply.Milestone.ID == "" {
			t.Fatal("里程碑回执无效")
		}
		return reply.Milestone
	}
	saved := confirm()
	if got := confirm(); got.ID != saved.ID || !got.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatal("重复写入里程碑")
	}
	child.Project = other.ID
	post("tasks", child, 409)
	child.Project = p.ID
	for range 2 {
		child.Operation = uuid.NewString()
		var reply struct {
			Task Task `json:"task"`
		}
		if json.Unmarshal(post("tasks", child, 200), &reply) != nil || reply.Task.MilestoneID != saved.ID {
			t.Fatal("未关联原里程碑")
		}
		post("tasks", child, 200)
	}
	items, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(items) != 3 {
		t.Fatal("登记数量异常", err, len(items))
	}
	parent.Target, parent.Expected, parent.Operation = saved.ID, &saved.UpdatedAt, uuid.NewString()
	parent.Input.Done = true
	updated := confirm()
	if got := confirm(); !got.Done || !got.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatal("编辑回执丢失后版本变化")
	}
	parent.Input.Title = "过期编辑"
	post("milestones", parent, 409)
}
