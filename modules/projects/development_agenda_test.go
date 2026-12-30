// 计划浏览回归只读取项目自己的临时库，保持日程、部署和平台服务缺席时也可运行。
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

// TestDevelopmentAgenda 接收 t（测试上下文），无返回值。日期、分页、状态和里程碑范围不一致时立即失败。
func TestDevelopmentAgenda(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "日界线"})
	if err != nil {
		t.Fatal(err)
	}
	today := time.Date(2026, 12, 30, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	now := today.Add(10 * time.Hour)
	// 足够多的历史积压可挤满原有概览。今日专属读取必须先限定自然日，不能在截断的结果上过滤。
	for i := -8; i <= 1; i++ {
		due := today.AddDate(0, 0, i)
		if _, err := st.CreateTask(Task{ProjectID: project.ID, Title: "全天", DueAt: &due, AllDay: true, Status: TaskTodo}); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{TaskDoing, TaskDone} {
		if _, err := st.CreateTask(Task{ProjectID: project.ID, Title: "定时", DueAt: &now, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := st.CreateMilestone(Milestone{ProjectID: project.ID, Title: "里程碑", DueAt: &today})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMilestone(Milestone{ProjectID: project.ID, Title: "未定"}); err != nil {
		t.Fatal(err)
	}
	// read 接收 q（页面条件），返回同一工作区时间下的投影。查询或工作区跨日计算错误时终止测试。
	read := func(q agendaQuery) agendaPage {
		t.Helper()
		out, err := st.agenda(t.Context(), now, q)
		if err != nil || out.Day != "2026-12-30" || !out.Tomorrow.Equal(today.AddDate(0, 0, 1)) {
			t.Fatalf("日期或读取异常 %+v %v", out, err)
		}
		return out
	}
	q := agendaQuery{View: "today", State: "open", Size: 2}
	first := read(q)
	if !first.More || len(first.Items) != 2 || first.Items[0].ID != ms.ID || first.Items[1].Overdue {
		t.Fatalf("首页范围错误 %+v", first)
	}
	q.Page = 1
	last := read(q)
	if last.More || len(last.Items) != 1 || !last.Items[0].Overdue || last.Items[0].Status != TaskDoing {
		t.Fatalf("精确截止错误 %+v", last)
	}
	q.Page, q.State = 0, "done"
	if done := read(q); len(done.Items) != 1 || done.Items[0].Overdue {
		t.Fatalf("完成状态错误 %+v", done)
	}
	q.View, q.State = "milestones", "all"
	if milestones := read(q); len(milestones.Items) != 2 || milestones.Items[1].DueAt != nil {
		t.Fatalf("里程碑排序错误 %+v", milestones)
	}
	q.Project = "missing"
	if got := read(q); len(got.Items) > 0 {
		t.Fatal("失效项目不能扩展到所有项目")
	}
}

// TestDevelopmentRecent 接收 t（测试上下文），无返回值。限制最近动态的响应字段与条数，错误范围和归档泄漏导致失败。
func TestDevelopmentRecent(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "动态"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if _, err := st.CreateTask(Task{ProjectID: p.ID, Title: "任务", Description: "private-body", Status: TaskTodo}); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	NewWithStore(st).mountPlan(r)
	// read 接收 query（查询参数）和 code（预期状态），返回响应条数。重复读取均不得携带计划正文或缓存授权结果。
	read := func(query string, code int) int {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/development/agenda?"+query, nil))
		if w.Code != code || strings.Contains(w.Body.String(), "private-body") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("错误响应 %d %s", w.Code, w.Body.String())
		}
		if code != http.StatusOK {
			return 0
		}
		var page agendaPage
		if json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Items == nil {
			t.Fatalf("错误结构 %s", w.Body.String())
		}
		return len(page.Items)
	}
	if read("view=recent", 200) != 6 {
		t.Fatal("最近动态数量错误")
	}
	read("view=recent&page=1", 400)
	read("view=milestones&page=-1", 400)
	read("view=today&state=unknown", 400)
	archived := true
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if read("view=recent", 200) != 0 {
		t.Fatal("归档项目仍出现在动态")
	}
}
