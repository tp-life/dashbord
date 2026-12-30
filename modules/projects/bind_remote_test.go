// 通过真实项目路由与隔离数据库验证远端关联。只保存仓库身份，测试中不访问任何 Git 服务。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestBindRemotePreservesPlan 接收 t（*testing.T，临时库上下文），无返回值。
// 项目标识或子项改变、重复关联写入、出站身份错位、过期目录覆盖仓库时失败。串行模拟两个旧表单。
func TestBindRemotePreservesPlan(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "原计划", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	milestone, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "第一期"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, MilestoneID: milestone.ID, Title: "保留任务"})
	if err != nil {
		t.Fatal(err)
	}
	p, err = st.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "另一计划", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewWithStore(st).Mount(router)
	// submit 接收目标 id、地址（string）、原版本（time.Time）及预期状态（int），返回响应字节。错误信息不得包含原始秘密。
	submit := func(id, address string, version time.Time, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"repo_url": address, "expected_updated_at": version})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+id+"/bind-remote", bytes.NewReader(raw)))
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte("fixture-secret")) {
			t.Fatalf("关联响应异常，状态 %d", w.Code)
		}
		return w.Body.Bytes()
	}
	const url = "https://github.com/team/project.git"
	submit(p.ID, url+"?token=fixture-secret", p.UpdatedAt, http.StatusBadRequest)
	submit(p.ID, url, p.UpdatedAt.Add(-time.Second), http.StatusConflict)
	submit(p.ID, url, p.UpdatedAt, http.StatusOK)
	submit(p.ID, url, p.UpdatedAt, http.StatusConflict)
	if _, err = st.bindProjectLocal(p.ID, t.TempDir(), "", "", p.UpdatedAt); !errors.Is(err, repository.ErrBindingChanged) {
		t.Fatal("旧目录表单未被拒绝", err)
	}
	var result struct {
		Bound    bool                `json:"bound"`
		Existing *existingRepository `json:"existing"`
	}
	if err = json.Unmarshal(submit(other.ID, "git@github.com:Team/Project.git", other.UpdatedAt, http.StatusOK), &result); err != nil || result.Bound || result.Existing == nil || result.Existing.ID != p.ID {
		t.Fatal("重复地址未定位到原项目", err)
	}
	unchanged, err := st.GetProject(other.ID)
	if err != nil || unchanged.RepoRemote != "" || !unchanged.UpdatedAt.Equal(other.UpdatedAt) {
		t.Fatal("重复项目被修改", err)
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.RepoRemote != url || got.GithubRepo != "team/project" || got.LocalDir != "" || got.Name != p.Name {
		t.Fatal("关联结果异常", err)
	}
	linked, err := st.GetTask(task.ID)
	if err != nil || linked.ProjectID != p.ID || linked.MilestoneID != milestone.ID || linked.Number != task.Number || !linked.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatal("任务关联或版本变化", err)
	}
	stage, err := st.GetMilestone(milestone.ID)
	if err != nil || stage.ProjectID != p.ID || !stage.UpdatedAt.Equal(milestone.UpdatedAt) {
		t.Fatal("里程碑发生变化", err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].EntityID != p.ID || rows[0].Deleted {
		t.Fatal("项目登记身份或数量异常", err)
	}
	record, err := NewProjectsAdapter(st).ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{})
	if err != nil || record == nil || !bytes.Contains(record.Payload, []byte(url)) || bytes.Contains(record.Payload, []byte("expected_updated_at")) {
		t.Fatal("远端关联的便携载荷不正确", err)
	}
}
