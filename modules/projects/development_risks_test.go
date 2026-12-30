// 研发风险投影使用项目自己的临时库和本机缓存，不需要网络、运行服务或其他业务模块。
package projects

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// TestPlanRisks 接收 t（测试上下文），无返回值。来源查询失败、数量被首屏截断或自然日边界错误时终止测试。
func TestPlanRisks(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "风险日期"})
	if err != nil {
		t.Fatal(err)
	}
	today := time.Date(2026, 12, 30, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	now := today.Add(12 * time.Hour)
	// 全天任务次日才逾期。精确截止任务到点即逾期，已完成与未到期的任务均不占用组内名额。
	for i := 0; i < 10; i++ {
		due := today.AddDate(0, 0, -1)
		status := TaskTodo
		if i == 7 {
			status = TaskDone
		}
		if i == 8 {
			due = today
		}
		if i == 9 {
			due = now
		}
		if _, err := st.CreateTask(Task{ProjectID: p.ID, Title: "任务", Status: status, DueAt: &due, AllDay: i != 9}); err != nil {
			t.Fatal(err)
		}
	}
	for _, day := range []int{-1, 0, 2, 3} {
		due := today.AddDate(0, 0, day)
		if _, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "目标", DueAt: &due}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := st.planRisks(t.Context(), now)
	if err != nil || len(items) != 3 {
		t.Fatalf("计划分组异常 %+v %v", items, err)
	}
	want := map[string]int{"task": 8, "upcoming": 2, "milestone": 1}
	for _, item := range items {
		if item.ProjectID != p.ID || item.Target == "" || item.Count != want[item.Kind] || item.DueAt == nil ||
			item.DueAt.In(now.Location()).Hour() != 0 {
			t.Fatalf("截止日或分组内容错误 %+v", item)
		}
		delete(want, item.Kind)
	}
	archived := true
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if items, err = st.planRisks(t.Context(), now); err != nil || len(items) > 0 {
		t.Fatalf("归档后仍有计划风险 %+v %v", items, err)
	}
}

// TestDevelopmentRiskCache 接收 t（测试上下文），无返回值。缓存未隔离、失败序列错误或错误详情进入响应时终止测试。
func TestDevelopmentRiskCache(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "风险缓存"})
	if err != nil {
		t.Fatal(err)
	}
	repo, branch := "owner/demo", "main"
	if _, err = st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo, DefaultBranch: &branch}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.mountPlan(router)
	// read 无参数，返回当前 HTTP 投影。空数组、脱敏和禁止缓存都是本机响应的契约，违约即终止。
	read := func() riskReport {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/development/risks", nil))
		var result riskReport
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
			result.Items == nil || result.UnverifiedCI == nil || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("无效响应 %d %s", w.Code, w.Body.String())
		}
		return result
	}
	// 使用未启动观察器的独立模块，顺序替换缓存后再同步读取，不存在并行写入。
	now := time.Now()
	latest := WorkflowRun{ID: 9, WorkflowID: 20, RunNumber: 3, HeadBranch: branch, Status: "completed", Conclusion: "failure", UpdatedAt: now, DisplayTitle: "private"}
	previous := latest
	previous.ID, previous.Conclusion = 7, "timed_out"
	other := latest
	other.ID, other.HeadBranch, other.Conclusion = 8, "feature", "success"
	state := &ciState{repo: repo, runs: []WorkflowRun{latest, latest, other, previous}, fetched: now}
	m.ci.by[p.ID] = state
	if got := read(); len(got.Items) != 1 || got.Items[0].Count != 2 || got.Items[0].Target != "9" || got.Items[0].Unverified {
		t.Fatalf("重复运行或分支导致误判 %+v", got)
	}
	state.err = "private"
	if got := read(); len(got.Items) != 1 || !got.Items[0].Unverified || len(got.UnverifiedCI) != 1 {
		t.Fatalf("旧缓存未降级 %+v", got)
	}
	state.err, state.account = "", "private"
	if got := read(); len(got.Items) != 0 || len(got.UnverifiedCI) != 1 {
		t.Fatalf("跨账号泄露 %+v", got)
	}
	state.account = ""
	state.runs[0].Conclusion = "success"
	if got := read(); len(got.Items) != 0 || len(got.UnverifiedCI) != 0 {
		t.Fatalf("成功后未解除 %+v", got)
	}
}

// TestDependencyAndStalledRisk 接收 t（测试上下文），无返回值。前置完成和解除等待后仍显示历史风险即失败。
func TestDependencyAndStalledRisk(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "临期依赖"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := st.CreateTask(Task{ProjectID: p.ID, Title: "前置"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due := now.Add(time.Hour)
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "交付", DueAt: &due})
	if err != nil {
		t.Fatal(err)
	}
	// 用隔离库构造一周前保存的版本。单测没有并发写入，单行修改自带事务，不登记模拟历史的出站事件。
	raw, err := json.Marshal(map[string]any{"blocked": true, "dependencies": map[string]int{prior.ID: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec("UPDATE projects_tasks SET work_json=?,updated_at=? WHERE id=?", string(raw), now.AddDate(0, 0, -8), task.ID); err != nil {
		t.Fatal(err)
	}
	risks, err := st.planRisks(t.Context(), now)
	if err != nil || len(risks) != 2 || risks[0].Kind != "dependency" || risks[1].Kind != "stalled" || risks[1].DueAt != nil {
		t.Fatal(risks, err)
	}
	// 在同一条语句中模拟前置完成和交付解除阻塞，读取只能发生在提交后。
	if _, err = st.db.Exec("UPDATE projects_tasks SET status=CASE WHEN id=? THEN 'done' ELSE status END,work_json=json_remove(work_json,'$.blocked') WHERE project_id=?", prior.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if risks, err = st.planRisks(t.Context(), now); err != nil || len(risks) != 0 {
		t.Fatal("失效风险未解除", risks, err)
	}
}
