// 项目复盘集成用例只读取本模块的隔离测试库，无需模型、运行进程或网络。
package projects

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/release"
	"dashbord/modules/projects/domain/requirement"
	"github.com/google/uuid"
)

// TestProjectReportFacts 接收 t（*testing.T），无返回值。报告混入任务正文、其他项目或错误统计时即失败。
func TestProjectReportFacts(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "复盘"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "检查交付", Description: "不能带出正文", Status: TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "其他"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateTask(Task{ProjectID: other.ID, Title: "不可串入"}); err != nil {
		t.Fatal(err)
	}
	day := task.CreatedAt.UTC().Format(time.DateOnly)
	for _, kind := range []string{"day", "week", "month", "release", "incident", "archive"} {
		view, err := st.projectReport(t.Context(), p.ID, reportRequest{Kind: kind, Day: day, End: day, Zone: "UTC"})
		if err != nil || !strings.Contains(view.Body, "检查交付") || strings.Contains(view.Body, "不可串入") ||
			strings.Contains(view.Body, "不能带出正文") || !strings.Contains(view.Body, "未统计实际耗时") {
			t.Fatal(kind, err)
		}
	}
	if _, err = st.projectReport(t.Context(), p.ID, reportRequest{Kind: "iteration", Zone: "UTC", Iteration: "missing"}); err == nil {
		t.Fatal("悬空迭代不能退化为全部任务")
	}
}

// TestReportSourceRevision 接收 t（*testing.T），无返回值。各周期预览与复读必须同版，替换任务即使正文未变也要使原确认失效。
func TestReportSourceRevision(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "来源核对"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "同名任务"})
	if err != nil {
		t.Fatal(err)
	}
	date := task.CreatedAt.UTC().Format(time.DateOnly)
	other, err := st.CreateTask(Task{ProjectID: p.ID, Title: task.Title})
	if err != nil {
		t.Fatal(err)
	}
	// 两张同名卡片交换编号后，显示内容与清单顺序不变，但实际对应任务已经调换。
	before := map[string]reportPreview{}
	for _, kind := range []string{"day", "week", "month", "incident", "release", "archive"} {
		req := reportRequest{Kind: kind, Zone: "UTC", Day: date, End: date}
		view, err := st.projectReport(t.Context(), p.ID, req)
		if err != nil || view.SourceRevision == "" {
			t.Fatal(kind, err)
		}
		req.VerifyOnly = true
		verified, err := st.projectReport(t.Context(), p.ID, req)
		if err != nil || view.SourceRevision != verified.SourceRevision || view.Body != verified.Body {
			t.Fatal(kind, err)
		}
		before[kind] = view
	}
	// 隔离库只含两项，用同一事务先移到空闲编号，再交换原编号，保留所有引用和主键。
	tx, err := st.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE projects_tasks SET number=number+100 WHERE project_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("UPDATE projects_tasks SET number=CASE WHEN id=? THEN ? ELSE ? END WHERE project_id=?", task.ID, other.Number, task.Number, p.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for kind, prior := range before {
		view, err := st.projectReport(t.Context(), p.ID, reportRequest{Kind: kind, Zone: "UTC", Day: date, End: date, VerifyOnly: true})
		if err != nil || view.Body != prior.Body || view.SourceRevision == prior.SourceRevision {
			t.Fatal("同名替换未使报告确认失效", kind, err)
		}
	}
	// 隔离库无并发写入。单句改名只改正文，保持任务顺序、项目版本及时间不变，排除其他版本变化的干扰。
	req := reportRequest{Kind: "day", Zone: "UTC", Day: date}
	prior, err := st.projectReport(t.Context(), p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("UPDATE projects_tasks SET title=? WHERE id=?", "改名后的任务", task.ID); err != nil {
		t.Fatal(err)
	}
	renamed, err := st.projectReport(t.Context(), p.ID, req)
	if err != nil || renamed.Body == prior.Body || renamed.SourceRevision == prior.SourceRevision {
		t.Fatal("正文变化后不能复用旧保存操作", err)
	}
}

// TestReportEvidenceScope 接收 t（*testing.T 隔离环境），无返回值。
// 校验单版本只使用用户确认的关联；跨项目、已解除的需求边或本机检查点进入便携正文时立即失败。
func TestReportEvidenceScope(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "版本归属"})
	if err != nil {
		t.Fatal(err)
	}
	plan := release.Plan{ProjectID: p.ID, Version: "v1.0.0", SHA: strings.Repeat("a", 40), Target: strings.Repeat("b", 64), Notes: "未确认导出说明"}
	if _, err = insertReleasePlan(s.db, plan, false); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "确认提交", DevelopmentEdit: []string{"commit:" + plan.SHA}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cmd := requirementCommand{Content: requirement.Content{Title: "关联需求"}, Operation: uuid.NewString(), Tasks: []string{task.ID}}
	row, _, err := s.saveRequirement(ctx, p.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.checkpoint(workflowRecord{ID: "run-1", Owner: p.ID, Name: "本机核对", State: "success", At: task.CreatedAt, Steps: map[string]workflowStepRecord{"a": {State: "success", Message: "禁止带出日志"}}}); err != nil {
		t.Fatal(err)
	}
	day := task.CreatedAt.UTC().Format(time.DateOnly)
	req := reportRequest{Kind: "release", Zone: "UTC", Day: day, End: day, Plan: plan.ID()}
	out, err := s.projectReport(ctx, p.ID, req)
	if err != nil || !strings.Contains(out.Body, plan.SHA) || !strings.Contains(out.Body, "关联需求（1）") || strings.Contains(out.Body, plan.Notes) || strings.Contains(out.Body, "本机核对") {
		t.Fatal("版本正文范围错误", err)
	}
	m := Module{st: s}
	found := false
	for _, source := range m.reportSources(ctx, p.ID, req, out) {
		if strings.Contains(source.Title, "禁止带出日志") {
			t.Fatal("核对区暴露日志")
		}
		if source.Source == "run" && source.ID == "run-1" && strings.Contains(source.Title, "本机核对") {
			found = true
		}
	}
	if !found {
		t.Fatal("遗漏本机工作流")
	}
	// 时间线跳转和复盘链接共用只读详情，只需要步骤汇总，不能把步骤消息、进程和运行输入发给浏览器。
	if w := taskRequest(t, s, http.MethodGet, p.ID+"/workflows/run-1/evidence", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "本机核对") || strings.Contains(w.Body.String(), "禁止带出日志") {
		t.Fatal("检查点详情越界", w.Code)
	}

	// 解除关系后重复生成同一报告，需要重新解析有效边，不能继续使用上一份预览。
	cmd.ID, cmd.Expected, cmd.Tasks, cmd.Operation = row.ID, &row.UpdatedAt, []string{}, uuid.NewString()
	if _, _, err = s.saveRequirement(ctx, p.ID, cmd); err != nil {
		t.Fatal(err)
	}
	if out, err = s.projectReport(ctx, p.ID, req); err != nil || !strings.Contains(out.Body, "关联需求（0）") {
		t.Fatal("仍包含已移除关系", err)
	}
	other, err := s.CreateProject(Project{Name: "另一个项目"})
	if err != nil {
		t.Fatal(err)
	}
	if w := taskRequest(t, s, http.MethodGet, other.ID+"/workflows/run-1/evidence", nil); w.Code != http.StatusNotFound {
		t.Fatal("跨项目读取工作流", w.Code)
	}
	if _, err = s.projectReport(ctx, other.ID, req); err == nil {
		t.Fatal("跨项目读取版本计划")
	}
	req.Kind = "incident"
	if _, err = s.projectReport(ctx, p.ID, req); err == nil {
		t.Fatal("其他报告误用版本选择")
	}
}

// TestReportWindowIdentity 接收 t（*testing.T），无返回值。无模型也能复核规则报告，换身份后即使正文完全相同也不能继续保存旧预览。
func TestReportWindowIdentity(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "报告窗口"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	owner := "reader-A"
	// 身份回调接收当前 HTTP 请求并返回串行切换的工作台标识，不访问真实账户。
	m.DraftOwner = func(*http.Request) string { return owner }
	req := reportRequest{Kind: "day", Zone: "UTC", Day: p.UpdatedAt.UTC().Format(time.DateOnly)}
	path := p.ID + "/reports/preview"
	// read 无参数，返回当前身份所见报告，若缺少版本或泄露身份直接中止用例。
	read := func() reportPreview {
		t.Helper()
		w := aiPost(t, m, path, req)
		var preview reportPreview
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.TreeScope == "" || preview.SourceRevision == "" ||
			preview.ProjectID != p.ID || preview.Range == nil || *preview.Range != req || len(preview.DraftScope) != 64 || strings.Contains(w.Body.String(), owner) {
			t.Fatal(w.Code, w.Body.String())
		}
		return preview
	}
	original := read()
	req.VerifyOnly = true
	if verified := read(); verified.SourceRevision != original.SourceRevision || verified.TreeScope != original.TreeScope || verified.DraftScope != original.DraftScope || verified.Body != original.Body {
		t.Fatal("同一窗口无法复读")
	}
	owner = "reader-B"
	if other := read(); other.SourceRevision == original.SourceRevision || other.TreeScope == original.TreeScope || other.DraftScope == original.DraftScope || other.Body != original.Body {
		t.Fatal("相同正文未隔离访问身份")
	}
	owner = ""
	if w := aiPost(t, m, path, req); w.Code != 409 {
		t.Fatal(w.Code)
	}
}
