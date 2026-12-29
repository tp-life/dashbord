// 本文件验证项目归档和旧版删除入口，使用独立数据库且不装配部署模块。
package projects

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestProjectDeleteEnumerationFailure 用 t（*testing.T）模拟子项查询和扫描失败，无返回值。
// 发现父项被删、产生墓碑或未返回错误时失败。临时视图只遮蔽读请求，保留主库的真实级联约束。
func TestProjectDeleteEnumerationFailure(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	st.db.SetMaxOpenConns(1)
	for i, view := range []string{
		"CREATE TEMP VIEW projects_tasks AS SELECT 1 AS missing",
		"CREATE TEMP VIEW projects_milestones AS SELECT NULL AS id, project_id FROM main.projects_milestones",
	} {
		p, err := st.CreateProject(Project{Name: "保留", Slug: []string{"tasks", "milestones"}[i]})
		if err != nil {
			t.Fatal(err)
		}
		m, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "一期"})
		if err != nil {
			t.Fatal(err)
		}
		task, err := st.CreateTask(Task{ProjectID: p.ID, MilestoneID: m.ID, Title: "保留任务"})
		if err != nil {
			t.Fatal(err)
		}
		if err = wb.ClearOutbox(SyncModProjects); err != nil {
			t.Fatal(err)
		}
		if _, err = st.db.Exec(view); err != nil {
			t.Fatal(err)
		}
		deleteErr := st.DeleteProject(p.ID)
		if _, err = st.db.Exec("DROP VIEW IF EXISTS temp.projects_tasks; DROP VIEW IF EXISTS temp.projects_milestones"); err != nil {
			t.Fatal(err)
		}
		if deleteErr == nil {
			t.Error("子项枚举失败后仍报告删除成功")
		}
		if _, err := st.GetProject(p.ID); err != nil {
			t.Error("父项丢失", err)
		}
		if _, err := st.GetTask(task.ID); err != nil {
			t.Error("任务丢失", err)
		}
		if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
			t.Errorf("失败后产生墓碑 %d %v", n, err)
		}
	}
}

// TestProjectArchiveWithoutDeploy 通过 t（*testing.T）验证旧客户端不能绕开归档，且归档可撤销。
// 无返回值。状态、子项、出站标识或 HTTP 回执异常时失败。
func TestProjectArchiveWithoutDeploy(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "保留"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "待办"})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewWithStore(st).Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/projects/"+p.ID, nil))
	if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "归档") {
		t.Errorf("旧接口未说明如何保留数据 %d", w.Code)
	}
	for _, value := range []string{"true", "false"} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/projects-hub/"+p.ID+"/meta", strings.NewReader(`{"archived":`+value+`}`)))
		got, err := st.GetProject(p.ID)
		if w.Code != 200 || err != nil || got.Archived != (value == "true") {
			t.Fatalf("归档状态不正确 %d %v", w.Code, err)
		}
		if _, err := st.GetTask(task.ID); err != nil {
			t.Fatal(err)
		}
		rows, err := wb.ListSyncOutbox(SyncModProjects)
		if err != nil || len(rows) != 1 || rows[0].EntityID != p.ID || rows[0].Deleted {
			t.Fatalf("归档不应产生删除或子项变更 %+v %v", rows, err)
		}
		if err = wb.ClearOutbox(SyncModProjects); err != nil {
			t.Fatal(err)
		}
	}
}
