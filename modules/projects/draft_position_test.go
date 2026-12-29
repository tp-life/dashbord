// 看板草稿回归只使用项目自己的临时数据。验证相邻卡片的登记中断不会导致重复调整顺序。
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

// TestPositionDraftReplay 接收 t（测试上下文），无返回值。模拟旧库升级、密集位置重排与部分登记失败。
// 如果重试生成新版本、重复登记相邻卡、漏掉失败项或接受篡改的目标，测试立即失败。
func TestPositionDraftReplay(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:12])
	p, err := st.CreateProject(Project{Name: "看板位置"})
	if err != nil {
		t.Fatal(err)
	}
	// 独立旧库未启动并发同步，以一条语句模拟中间没有空隙的列。插入锚点之后必须连带移动下一项。
	_, err = st.db.Exec(`INSERT INTO projects_tasks(id,project_id,number,title,sort_order,created_at,updated_at)
 SELECT id,?,n,id,pos,'2026-01-01','2026-01-01' FROM (
 SELECT 'anchor' id,1 n,1 pos UNION ALL SELECT 'next',2,2 UNION ALL SELECT 'drag',3,10)`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule("projects", migrations); err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	anchor, err := st.taskRow("anchor")
	if err != nil {
		t.Fatal(err)
	}
	drag, err := st.taskRow("drag")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := st.localDraftScope(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 接收请求，返回隔离库的模拟用户标识，不使用宿主登录数据。
	m.DraftOwner = func(*http.Request) string { return "owner" }
	router := chi.NewRouter()
	m.Mount(router)
	req := positionDraftRequest{Scope: scope.ID, Operation: uuid.NewString(), Project: p.ID, Position: taskPositionRequest{
		ID: drag.ID, UpdatedAt: drag.UpdatedAt, From: TaskTodo, To: TaskTodo, AnchorID: anchor.ID, AnchorVersion: anchor.UpdatedAt, After: true,
	}}
	// post 接收期望状态码，按当前请求模拟一次手动重试。无返回值，错误回执或重试未返回原变更数时终止。
	post := func(status int) {
		t.Helper()
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/drafts/v1/positions", bytes.NewReader(body)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var reply struct {
			Changed int    `json:"changed"`
			Task    string `json:"task_id"`
		}
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Changed != 2 || reply.Task != drag.ID) {
			t.Fatal("未返回原位置回执")
		}
	}
	// 记录每个任务的登记尝试。只拒绝相邻任务的第一次登记，其他调用交给当前测试库的同步账本。
	calls := map[string]int{}
	wb.SetSyncHook(func(module, kind, id string, deleted bool) error {
		calls[id]++
		if id == "next" && calls[id] == 1 {
			return errors.New("模拟相邻任务登记中断")
		}
		return wb.SyncTables.RecordSyncChange(module, kind, id, deleted)
	})
	defer wb.SetSyncHook(nil)
	post(503)
	before, err := st.taskRow("drag")
	if err != nil || before.SortOrder != 2 {
		t.Fatal("移动未提交", err)
	}
	post(200)
	post(200)
	req.Position.After = false
	post(409)
	after, err := st.taskRow("drag")
	if err != nil || !before.UpdatedAt.Equal(after.UpdatedAt) || calls["drag"] != 1 || calls["next"] != 2 || len(calls) != 2 {
		t.Fatal("重试改变原结果", calls, err)
	}
	if err = st.requireRemovalReceipts(); err != nil {
		t.Fatal(err)
	}
}
