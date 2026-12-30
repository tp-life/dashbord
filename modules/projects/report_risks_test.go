// 报告风险明细的隔离用例。历史时间由项目自己的活动写入口注入，无需平台、模型、设备日志或其他模块的测试夹具。
package projects

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/iteration"
	"github.com/google/uuid"
)

// TestReportRiskMovement 接收 t（隔离测试环境），无返回值。跨迭代结转、事件边界、当前状态和采纳文本不一致时失败。
func TestReportRiskMovement(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "迭代变化"})
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := s.saveIteration(ctx, p.ID, iterationCommand{Operation: uuid.NewString(), Content: iteration.Content{
		Title: "风险回看", Window: iteration.Window{Cadence: "custom", Start: "2026-03-07", End: "2026-03-09"}}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "后续迭代中的任务", Description: "不能导出正文", DependencyEdit: &board.DependencyEdit{IDs: []string{}, Waiting: true}})
	if err != nil {
		t.Fatal(err)
	}
	zone := "America/New_York"
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 7, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 3)
	// 在同一写事务内构造跨夏令时的前后归属。测试库无其他写者，全部提交后再开始报告只读快照。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, event := range []struct {
		at            time.Time
		before, after string
		delta         int
	}{
		{start.Add(-time.Second), source.ID, source.ID, -1},
		{start, "", source.ID, 1},
		{start.Add(time.Hour), source.ID, source.ID, -1},
		{start.Add(2 * time.Hour), "other", "other", 1},
		{end.Add(-time.Second), source.ID, "next", 1},
		{end, source.ID, "next", -1},
	} {
		if err = recordPlanChange(tx, p.ID, task.ID, "", event.before, event.after, event.at, board.PlanChange{Summary: "不能采纳流水", Risk: event.delta}); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	req := reportRequest{Kind: "iteration", Iteration: source.ID, Zone: zone}
	preview, err := s.projectReport(ctx, p.ID, req)
	review := preview.RiskReview
	if err != nil || review == nil || review.Totals.Affected != 1 || review.Totals.Repeated != 1 || review.Totals.Active != 1 || review.Totals.Entered != 2 || review.Totals.Exited != 1 || len(review.Items) != 1 || review.Items[0].State != "waiting" {
		t.Fatal(review, err)
	}
	if !strings.Contains(review.Candidate, "2026-03-07 至 2026-03-09") || len(preview.Local) == 0 || !strings.Contains(preview.Local[0].Title, "等待 2 次，退出 1 次") || strings.Contains(review.Candidate, task.Title) || strings.Contains(review.Candidate, task.ID) || strings.Contains(review.Candidate, "流水") || strings.Contains(preview.Body, review.Candidate) {
		t.Fatal("证据自动进入报告或泄露来源")
	}
	req.VerifyOnly = true
	verified, err := s.projectReport(ctx, p.ID, req)
	if err != nil || verified.RiskReview != nil || len(verified.Local) != 0 || verified.Body != preview.Body {
		t.Fatal("核对区影响保存", err)
	}
	req.VerifyRisks = true
	verified, err = s.projectReport(ctx, p.ID, req)
	if err != nil || verified.RiskRevision != review.Revision || verified.RiskReview != nil || len(verified.Local) != 0 {
		t.Fatal("复核应只回传风险版本", err)
	}
	q := reportRiskSelection{Kind: req.Kind, Zone: zone, Iteration: source.ID, Revision: review.Revision, Filter: "repeated"}
	if page, err := s.reportRiskDetails(ctx, p.ID, q); err != nil || page.Matched != 1 {
		t.Fatal(page, err)
	}
	q.Zone = "UTC"
	if _, err = s.reportRiskDetails(ctx, p.ID, q); err != errRiskChanged {
		t.Fatal("换时区后沿用旧版本", err)
	}
}

// TestReportRiskPages 接收 t（隔离项目库），无返回值。翻页重复、过滤错位、末页变动未撤权或复用失效标识时失败。
func TestReportRiskPages(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "风险分页"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(s)
	var tasks []*Task
	for i := 0; i < riskPageSize+1; i++ {
		item, err := s.CreateTask(Task{ProjectID: p.ID, Title: fmt.Sprintf("变化 %d", i), DependencyEdit: &board.DependencyEdit{IDs: []string{}, Blocked: true}})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, item)
	}
	req := reportRequest{Kind: "month", Day: tasks[0].CreatedAt.UTC().Format(time.DateOnly), Zone: "UTC"}
	preview, err := s.projectReport(ctx, p.ID, req)
	first := preview.RiskReview
	if err != nil || first == nil || len(first.Items) != riskPageSize || first.Next != first.Items[riskPageSize-1].ID || first.Matched != len(tasks) {
		t.Fatal(first, err)
	}
	// read 接收 q（过滤条件与位置）和 want（预期状态码），返回新页面。过期响应禁止夹带旧任务标题。
	read := func(q reportRiskSelection, want int) reportRiskPage {
		t.Helper()
		w := aiPost(t, m, p.ID+"/reports/risks", q)
		var page reportRiskPage
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || want == 200 && json.Unmarshal(w.Body.Bytes(), &page) != nil || want != 200 && strings.Contains(w.Body.String(), "变化 20") {
			t.Fatal(w.Code, w.Body.String())
		}
		return page
	}
	q := reportRiskSelection{Kind: req.Kind, Day: req.Day, Zone: req.Zone, Revision: first.Revision, After: first.Next}
	last := read(q, 200)
	if len(last.Items) != 1 || last.Items[0].ID != tasks[riskPageSize].ID || last.Next != "" || last.Totals != first.Totals {
		t.Fatal(last)
	}
	q.Filter = "closed"
	read(q, 409)
	q.After = ""
	if got := read(q, 200); got.Matched != 0 || got.Candidate != first.Candidate {
		t.Fatal(got)
	}
	q.Filter = "unknown"
	read(q, 400)
	q.Filter = "active"
	changed := tasks[riskPageSize]
	changed.Title = "末页同类任务更名"
	changed, err = s.UpdateTask(changed.ID, *changed)
	if err != nil {
		t.Fatal(err)
	}
	read(q, 409)
	preview, err = s.projectReport(ctx, p.ID, req)
	if err != nil || preview.RiskReview == nil {
		t.Fatal(err)
	}
	q.Revision = preview.RiskReview.Revision
	if err = s.changeRecycle(ctx, "task", changed.ID, removalVersion{p.ID, changed.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	read(q, 409)
	// 末页消失时即使草稿只包含合计数字，保存和下载也不能把旧版本识别成当前版本。
	verify := req
	verify.VerifyOnly, verify.VerifyRisks = true, true
	latest, err := s.projectReport(ctx, p.ID, verify)
	if err != nil || latest.RiskRevision == "" || latest.RiskRevision == q.Revision || latest.RiskReview != nil {
		t.Fatal("回收后保存复核仍认可旧证据", err)
	}
	preview, err = s.projectReport(ctx, p.ID, req)
	if err != nil || preview.RiskReview == nil || preview.RiskReview.Totals.Affected != riskPageSize || preview.RiskReview.Next != "" {
		t.Fatal("回收后仍在汇总或占用页容量", preview.RiskReview, err)
	}
}
