// 本机任务草稿通过实际模块路由验证。所有操作使用独立临时工作区，不需要访问宿主凭据或其他业务模块。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestTaskDraftScopeAndReplay 接收 t（*testing.T，管理单独的 SQLite 库），无返回值。
// 旧用户越界、回执丢失后重复出站、误接收执行指令、覆盖较新版本或泄漏本机密钥时终止。
func TestTaskDraftScopeAndReplay(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "草稿归属"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	owner := "A"
	// 已鉴权请求不参与测试身份计算。返回当前模拟用户，无异常，顺序切换不共享并发状态。
	m.DraftOwner = func(*http.Request) string { return owner }
	router := chi.NewRouter()
	m.Mount(router)
	// scope 无参数，返回当前授权的本机密钥信息。失败只报告状态，避免记录密钥。
	scope := func() draftScope {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/drafts/v1", nil))
		var reply draftScope
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.ID == "" || reply.Key == "" {
			t.Fatal("草稿身份无效", w.Code)
		}
		return reply
	}
	first := scope()
	// 第一次解析仍是原账号，读取密钥后模拟身份切换。拒绝时不能把范围或解密密钥写入错误响应。
	original := m.DraftOwner
	reads := 0
	// 接收模拟请求，按读取顺序返回账号，无并发写入或异常。
	m.DraftOwner = func(*http.Request) string {
		reads++
		if reads == 1 {
			return owner
		}
		return "B"
	}
	switched := httptest.NewRecorder()
	router.ServeHTTP(switched, httptest.NewRequest(http.MethodGet, "/projects-hub/drafts/v1", nil))
	m.DraftOwner = original
	if switched.Code != 403 || bytes.Contains(switched.Body.Bytes(), []byte(first.ID)) || bytes.Contains(switched.Body.Bytes(), []byte(first.Key)) {
		t.Fatal("切换账号后草稿握手未被安全拒绝", switched.Code)
	}
	// submit 接收 body（草稿请求）和 status（预期状态），返回已确认任务。异常时终止当前测试。
	submit := func(body any, status int) Task {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/drafts/v1/tasks", bytes.NewReader(raw)))
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte(first.Key)) {
			t.Fatal("草稿回执状态错误或泄漏密钥", w.Code)
		}
		var reply struct {
			Task Task `json:"task"`
		}
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Task.ID == "") {
			t.Fatal("缺少任务回执")
		}
		return reply.Task
	}
	req := taskDraftRequest{Scope: first.ID, Project: project.ID, Operation: uuid.NewString(), Input: draftTaskInput{Title: "断线创建", Status: TaskTodo, AllDay: true, RemindMinutes: NoReminder}}
	owner = "B"
	if other := scope(); other.ID == first.ID || other.Key == first.Key {
		t.Fatal("不同用户共用密钥")
	}
	submit(req, 409)
	owner = "A"
	if scope() != first {
		t.Fatal("原用户无法恢复草稿")
	}
	submit(map[string]string{"action": "run", "scope": first.ID}, 400)
	saved := submit(req, 200)
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	if submit(req, 200).ID != saved.ID {
		t.Fatal("重试创建了另一条任务")
	}
	req.Operation, req.Target, req.Expected = uuid.NewString(), saved.ID, &saved.UpdatedAt
	req.Input.Title = "断线修改"
	updated := submit(req, 200)
	if got := submit(req, 200); got.Title != req.Input.Title || !got.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatal("回执丢失导致重复写入")
	}
	req.Input.Title = "过期修改"
	submit(req, 409)
	items, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(items) != 1 || items[0].EntityID != saved.ID {
		t.Fatal("任务登记重复或标识不符", err)
	}
	rows, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte(first.Key)) || bytes.Contains(row.Payload, []byte(first.ID)) {
			t.Fatal("草稿身份进入了备份")
		}
	}
}
