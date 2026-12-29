// 本文件使用独立 SQLite 库和模块实际路由验证任务重试、编辑冲突与过滤拖动。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// taskRequest 将 body（任意 JSON 数据）用 method、path（string）发给 st（*Store）的测试路由。
// 返回 *httptest.ResponseRecorder。t（*testing.T）在编码错误时终止，业务错误交给测试断言。
func taskRequest(t *testing.T, st *Store, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewWithStore(st).Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+path, bytes.NewReader(data)))
	return w
}

// TestPlanRetryAndConflict 用 t（*testing.T）模拟创建回执丢失、相同标题的独立任务与过期草稿。
// 无返回值。发现重试新建、重复出站或过期写入覆盖新内容时失败。
func TestPlanRetryAndConflict(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "任务重试"})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"title": "相同标题", "operation_id": uuid.NewString()}
	path := p.ID + "/tasks"
	var first Task
	for i := 0; i < 3; i++ {
		if i == 2 {
			body["operation_id"] = uuid.NewString()
		}
		w := taskRequest(t, st, http.MethodPost, path, body)
		var got Task
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID == "" {
			t.Fatal(w.Body.String())
		}
		if i == 0 {
			first = got
			if err := wb.ClearOutbox(SyncModProjects); err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 {
			if first.ID != got.ID {
				t.Error("丢失回执后出现重复任务")
			}
			if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
				t.Error("重试写入出站", n, err)
			}
			body["title"] = "不同请求"
			if w := taskRequest(t, st, http.MethodPost, path, body); w.Code != 409 {
				t.Error("操作标识复用未拦截", w.Code)
			}
			body["title"] = first.Title
		}
		if i == 2 && first.ID == got.ID {
			t.Error("同名任务不应合并")
		}
	}
	update := map[string]any{"title": "新版本", "project_id": p.ID, "expected_updated_at": first.UpdatedAt}
	if w := taskRequest(t, st, http.MethodPut, "tasks/"+first.ID, update); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	update["title"] = "旧草稿"
	if w := taskRequest(t, st, http.MethodPut, "tasks/"+first.ID, update); w.Code != 409 {
		t.Error("旧版本覆盖新值", w.Code)
	}
	if got, err := st.GetTask(first.ID); err != nil || got.Title != "新版本" {
		t.Error("最新任务丢失", err)
	}
}

// TestPlanFilteredPosition 通过 t（*testing.T）在两张隐藏卡之间调整可见项，无返回值。
// 若移动损坏隐藏顺序、重写其他版本、重复出站、过期定位仍能生效或完成时间错误，则测试失败。
func TestPlanFilteredPosition(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "排序"})
	if err != nil {
		t.Fatal(err)
	}
	var tasks []*Task
	for _, title := range []string{"隐藏甲", "可见甲", "隐藏乙", "可见乙"} {
		v, err := st.CreateTask(Task{ProjectID: p.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, v)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	a, b := tasks[1], tasks[3]
	path := p.ID + "/tasks/position"
	in := taskPositionRequest{ID: b.ID, UpdatedAt: b.UpdatedAt, From: TaskTodo, To: TaskTodo, AnchorID: a.ID, AnchorVersion: a.UpdatedAt}
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, err := st.ListTasks(TaskFilter{ProjectID: p.ID})
	if err != nil || len(got) != 4 {
		t.Fatal(err)
	}
	for i, index := range []int{0, 3, 1, 2} {
		if got[i].ID != tasks[index].ID || (index != 3 && !got[i].UpdatedAt.Equal(tasks[index].UpdatedAt)) {
			t.Fatal("隐藏顺序或无关版本被改动", i)
		}
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].EntityID != b.ID || rows[0].Deleted {
		t.Fatal("移动出站不准确", rows, err)
	}
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 409 {
		t.Fatal("过期移动未被拒绝", w.Code)
	}
	in.UpdatedAt = got[1].UpdatedAt
	in.AnchorVersion = b.UpdatedAt
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 409 {
		t.Fatal("过期锚点未被拒绝", w.Code)
	}
	// 跨列切换应只改变移动项，重开后不残留完成时间。
	for _, next := range []string{TaskDone, TaskDoing} {
		in = taskPositionRequest{ID: b.ID, UpdatedAt: in.UpdatedAt, From: in.To, To: next}
		if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		v, err := st.GetTask(b.ID)
		if err != nil || v.Status != next || (v.DoneAt != nil) != (next == TaskDone) {
			t.Fatal("跨列状态错误", err)
		}
		in.UpdatedAt = v.UpdatedAt
	}
}

// TestPlanLegacyMove 以 t（*testing.T）核对旧协议兼容范围，无返回值。
// 缺版本的旧多项请求不得再重排筛选结果，单项标记完成和撤销仍须可用。
func TestPlanLegacyMove(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "旧端"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, title := range []string{"甲", "乙", "丙"} {
		v, err := st.CreateTask(Task{ProjectID: p.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.ID)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/tasks/move"
	if w := taskRequest(t, st, http.MethodPost, path, map[string]any{"status": "todo", "ids": []string{ids[2], ids[0]}}); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, status := range []string{TaskDone, TaskTodo} {
		if w := taskRequest(t, st, http.MethodPost, path, map[string]any{"status": status, "ids": ids[1:2]}); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if got, err := st.taskRow(ids[1]); err != nil || got.Status != status {
			t.Fatal(err)
		}
	}
}

// TestPlanLegacyTimestamp 用 t（*testing.T）模拟旧库不带时区后缀的 SQLite 时间文本，无返回值。
// 同一时刻的不同存储格式不能被误判为并发更新，真实过期版本仍由前面的冲突测试阻断。
func TestPlanLegacyTimestamp(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "旧库时间"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "原始"})
	if err != nil {
		t.Fatal(err)
	}
	// 隔离库中单次改写模拟历史行，测试无并发，不需要跨语句事务。
	if _, err := st.db.Exec("UPDATE projects_tasks SET updated_at='2026-01-01 00:00:00' WHERE id=?", task.ID); err != nil {
		t.Fatal(err)
	}
	w := taskRequest(t, st, http.MethodPut, "tasks/"+task.ID, map[string]any{"title": "编辑旧行", "project_id": p.ID, "expected_updated_at": "2026-01-01T00:00:00Z"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

// TestPlanDenseUpgradeAndRollback 用 t（*testing.T）从 v1 旧列升级并在第二次写入时注入故障。
// 无返回值。若升级覆盖旧值、失败后仍有局部提交或出站、重试改动不相关任务，则测试失败。
func TestPlanDenseUpgradeAndRollback(t *testing.T) {
	wb, st := openProjectsAt(t, Migrations())
	p, err := st.CreateProject(Project{Name: "稠密位置"})
	if err != nil {
		t.Fatal(err)
	}
	// 旧端可能生成重复位置。单语句填充独占测试库，迁移应只建索引，不能改写用户数据。
	_, err = st.db.Exec(`INSERT INTO projects_tasks(id,project_id,number,title,sort_order,created_at,updated_at)
 SELECT id,?,n,id,pos,'2026-01-01','2026-01-01' FROM (
 SELECT 'a' id,1 n,1 pos UNION ALL SELECT 'b',2,2 UNION ALL SELECT 'c',3,2
 UNION ALL SELECT 'd',4,8 UNION ALL SELECT 'x',5,10)`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", NewWithStore(st).Migrations()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRow("SELECT count(*) FROM pragma_index_info('idx_projects_tasks_position')").Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	a, err := st.taskRow("a")
	if err != nil {
		t.Fatal(err)
	}
	x, err := st.taskRow("x")
	if err != nil {
		t.Fatal(err)
	}
	in := taskPositionRequest{ID: x.ID, UpdatedAt: x.UpdatedAt, From: TaskTodo, To: TaskTodo, AnchorID: a.ID, AnchorVersion: a.UpdatedAt, After: true}
	// 在写入移动项后阻断第一张碰撞卡，验证同一事务会回滚移动项，出站只发生在提交后。
	if _, err := st.db.Exec(`CREATE TRIGGER fail_neighbor BEFORE UPDATE ON projects_tasks WHEN OLD.id='b'
 BEGIN SELECT RAISE(ABORT,'neighbor failed'); END`); err != nil {
		t.Fatal(err)
	}
	if n, err := st.positionTask(t.Context(), p.ID, in); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if got, err := st.taskRow("x"); err != nil || got.SortOrder != 10 || !got.UpdatedAt.Equal(x.UpdatedAt) {
		t.Fatal(got, err)
	}
	if _, err := st.db.Exec("DROP TRIGGER fail_neighbor"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.positionTask(t.Context(), p.ID, in); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	for id, order := range map[string]int{"a": 1, "x": 2, "b": 3, "c": 4, "d": 8} {
		if got, err := st.taskRow(id); err != nil || got.SortOrder != order {
			t.Fatal(id, got, err)
		}
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	want := map[string]bool{"x": true, "b": true, "c": true}
	for _, row := range rows {
		if !want[row.EntityID] || row.Deleted {
			t.Fatal(rows)
		}
		delete(want, row.EntityID)
	}
}
