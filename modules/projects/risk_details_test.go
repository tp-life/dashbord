// 计划风险回归只依赖本模块的临时库和 HTTP 路由，不访问真实平台、部署或用户目录。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/go-chi/chi/v5"
)

// TestCrossProjectRiskEvidence 接收 t（*testing.T，独立临时库），无返回值。
// 跨项目遗漏、将取消解释成交付、重复计数、越过理由泄露或关系解除后仍提示时失败。
func TestCrossProjectRiskEvidence(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "交付项目"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(Project{Name: "其他项目"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := s.CreateTask(Task{ProjectID: other.ID, Title: "隐藏前置标题"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due := now.Add(time.Hour)
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "交付", DueAt: &due, DependencyEdit: &board.DependencyEdit{IDs: []string{prior.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	// check 接收 kind（期望的唯一类别，空值表示解除），无返回值。每次重新核对当前授权及汇总，任何额外内容均失败。
	check := func(kind string) {
		t.Helper()
		items, err := s.planRisks(t.Context(), now)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "" {
			if len(items) != 0 {
				t.Fatal("风险未解除", items)
			}
			return
		}
		if len(items) != 1 || items[0].Kind != kind || items[0].Count != 1 || items[0].ProjectID != p.ID || items[0].Target != task.ID || items[0].Unverified != (kind == "unresolved") {
			t.Fatal("风险分类或归属错误", items)
		}
		if kind == "unresolved" && items[0].Pending != 0 || kind != "unresolved" && items[0].Pending != 1 {
			t.Fatal("前置数量错误", items)
		}
		raw, err := json.Marshal(items)
		if err != nil || strings.Contains(string(raw), prior.ID) || strings.Contains(string(raw), "隐藏前置标题") || strings.Contains(string(raw), "内部审批说明") {
			t.Fatal("泄露关联或说明", err)
		}
	}
	check("dependency")
	prior.Status, prior.EndReason = TaskDone, board.Cancelled
	if _, err = s.UpdateTask(prior.ID, *prior); err != nil {
		t.Fatal(err)
	}
	check("dependency")
	task.Status = TaskDoing
	task.DependencyEdit = &board.DependencyEdit{IDs: []string{prior.ID}, Reason: "内部审批说明"}
	task, err = s.UpdateTask(task.ID, *task)
	if err != nil {
		t.Fatal(err)
	}
	check("override")
	// 取消任务只有重开再交付才解除前置。旧越过记录保留，不能独自产生持续风险。
	if err = s.MoveTasks(other.ID, TaskTodo, []string{prior.ID}); err != nil {
		t.Fatal(err)
	}
	if err = s.MoveTasks(other.ID, TaskDone, []string{prior.ID}); err != nil {
		t.Fatal(err)
	}
	check("")
	if err = s.DeleteTask(prior.ID); err != nil {
		t.Fatal(err)
	}
	check("unresolved")
	// 显式提交空集合才能解除失效依赖，省略列表应被拒绝。
	task.DependencyEdit = &board.DependencyEdit{IDs: []string{}}
	if _, err = s.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	check("")
}

// TestRiskDetailNavigation 接收 t（*testing.T，独立临时库），无返回值。
// 等时刻漏项、虚构下一页、项目范围扩大、失效锚点回放或允许无范围查询时终止。
func TestRiskDetailNavigation(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "风险明细"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(Project{Name: "其他范围"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < riskPageSize+2; i++ {
		project := p.ID
		if i == 0 {
			project = other.ID
		}
		if _, err = s.CreateTask(Task{ProjectID: project, Title: "待跟进", DueAt: &due}); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	NewWithStore(s).mountPlan(router)
	// read 接收 selection（筛选与锚点）及 status（预期 HTTP 状态），返回解码页。缓存头、状态或归属不符则失败。
	read := func(selection riskSelection, status int) riskDetails {
		t.Helper()
		raw, err := json.Marshal(selection)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/development/risks/details", bytes.NewReader(raw)))
		var page riskDetails
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(w.Code, w.Body.String())
		}
		if status == http.StatusOK {
			if err = json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Items == nil {
				t.Fatal("无效明细", err)
			}
			for _, item := range page.Items {
				if item.ProjectID != selection.Project || item.Kind != selection.Kind {
					t.Fatal("跨范围返回", item)
				}
			}
		}
		return page
	}
	read(riskSelection{Kind: "task"}, 400)
	read(riskSelection{Project: p.ID, Kind: "ci"}, 400)
	selection := riskSelection{Project: p.ID, Kind: "task"}
	first := read(selection, 200)
	if len(first.Items) != riskPageSize || first.Items[0].Count != riskPageSize+1 || first.Next != first.Items[riskPageSize-1].Target {
		t.Fatal("首屏定位错误", first)
	}
	// 客户端必须能用汇总的版本读取任意一页，观测时刻变化不能让同一组数据失效。
	summary, err := s.planRisks(t.Context(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range summary {
		if item.ProjectID == p.ID {
			selection.Revision = item.Revision
		}
	}
	if len(selection.Revision) != 64 || selection.Revision != first.Items[0].Revision {
		t.Fatal("汇总版本与明细不一致")
	}
	read(riskSelection{Project: p.ID, Kind: "task", Revision: "bad"}, 400)
	read(riskSelection{Project: other.ID, Kind: "task", Revision: selection.Revision}, 409)
	selection.After = first.Next
	last := read(selection, 200)
	if len(last.Items) != 1 || last.Next != "" || last.Items[0].Target <= first.Next {
		t.Fatal("同刻分页错误", last)
	}
	// 末页对象更换，首项、总数和第一页锚点均不变。不能继续沿用旧汇总的下一页。
	if err = s.MoveTasks(p.ID, TaskDone, []string{last.Items[0].Target}); err != nil {
		t.Fatal(err)
	}
	later := due.Add(time.Minute)
	replacement, err := s.CreateTask(Task{ProjectID: p.ID, Title: "新风险", DueAt: &later})
	if err != nil {
		t.Fatal(err)
	}
	read(selection, 409)
	current := read(riskSelection{Project: p.ID, Kind: "task"}, 200)
	if len(current.Items) != riskPageSize || current.Next != first.Next || current.Items[0].Target != first.Items[0].Target ||
		current.Items[0].Count != first.Items[0].Count || current.Items[0].Revision == selection.Revision {
		t.Fatal("整组替换未更新证据")
	}
	selection.Revision = current.Items[0].Revision
	if page := read(selection, 200); len(page.Items) != 1 || page.Items[0].Target != replacement.ID {
		t.Fatal("新版本未读到替换项")
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{first.Next}); err != nil {
		t.Fatal(err)
	}
	read(selection, 409)
	// 没有版本的旧客户端继续沿用失效锚点返回空页的行为。
	selection.Revision = ""
	if page := read(selection, 200); len(page.Items) != 0 || page.Next != "" {
		t.Fatal("失效锚点回放", page)
	}
}

// TestRiskRevisionTracksPrerequisites 接收 t（*testing.T，独立项目库），无返回值。
// 前置集合发生等量替换但后继未编辑时，版本必须变化。只改变读取时刻或其他项目时应保持稳定。
func TestRiskRevisionTracksPrerequisites(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "依赖集合"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.CreateTask(Task{ProjectID: p.ID, Title: "前置甲"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.CreateTask(Task{ProjectID: p.ID, Title: "前置乙", Status: TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due := now.Add(time.Hour)
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "核对依赖", DueAt: &due, DependencyEdit: &board.DependencyEdit{IDs: []string{before.ID, after.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	// revision 接收 at（观测时刻），返回唯一临期证据的版本。后继或计数变化会使本用例失去比较条件，立即终止。
	revision := func(at time.Time) string {
		t.Helper()
		list, err := s.planRisks(t.Context(), at)
		if err != nil || len(list) != 1 || list[0].Kind != "dependency" || list[0].Target != task.ID || !list[0].ChangedAt.Equal(task.UpdatedAt) ||
			list[0].Pending != 1 || list[0].Revision == "" {
			t.Fatal("比较基线异常", err, list)
		}
		return list[0].Revision
	}
	original := revision(now)
	if _, err = s.CreateProject(Project{Name: "独立项目"}); err != nil {
		t.Fatal(err)
	}
	if revision(now.Add(time.Minute)) != original {
		t.Fatal("无关信息使证据失效")
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{before.ID}); err != nil {
		t.Fatal(err)
	}
	if err = s.MoveTasks(p.ID, TaskTodo, []string{after.ID}); err != nil {
		t.Fatal(err)
	}
	if revision(now) == original {
		t.Fatal("同数量不同前置仍共用版本")
	}
}
