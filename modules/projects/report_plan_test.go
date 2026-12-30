// 复盘用例通过项目模块自己的写入口产生样本。没有跨模块测试依赖，不连接模型或外网。
package projects

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/iteration"
	"github.com/google/uuid"
)

// TestReportPlanReview 接收 t（临时项目数据库），无返回值。计划、截止、结转、里程碑来源或回收可见性不一致时失败。
func TestReportPlanReview(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "交付复盘"})
	if err != nil {
		t.Fatal(err)
	}
	// 用下一自然日作为目标，即使建样本跨过午夜也能覆盖任务创建时间。计划按自然日，定时截止按绝对时间。
	due := time.Now().UTC().AddDate(0, 0, 1)
	day := due.Format(time.DateOnly)
	start := due.AddDate(0, 0, -1).Format(time.DateOnly)
	source, _, err := s.saveIteration(ctx, p.ID, iterationCommand{Operation: uuid.NewString(), Content: iteration.Content{Title: "阶段复盘", Window: iteration.Window{Cadence: "custom", Start: start, End: day}}})
	if err != nil {
		t.Fatal(err)
	}
	milestone, err := s.CreateMilestone(Milestone{ProjectID: p.ID, Title: "交付检查", Description: "不应导出验收原文", Done: true, DueAt: &due})
	if err != nil {
		t.Fatal(err)
	}
	var tasks []*Task
	for _, name := range []string{"需结转的内容", "需重新计划的内容", "保留事项"} {
		task, err := s.CreateTask(Task{ProjectID: p.ID, Title: name, MilestoneID: milestone.ID, IterationChoice: &source.ID, DueAt: &due})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	// 通过两步预览与确认设置真实的甘特图计划，避免测试写入与线上不同的任务字段。
	raw, _, err := s.timeline(ctx, p.ID, false, time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := timelineRequest{Version: raw.(timelineView).Version, ID: tasks[0].ID, Span: &board.Span{Start: day, End: day}}
	approval, _, err := s.timeline(ctx, p.ID, false, time.UTC, &cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Confirm = approval.(map[string]any)["token"].(string)
	if _, wrote, err := s.timeline(ctx, p.ID, false, time.UTC, &cmd); err != nil || !wrote {
		t.Fatal("计划未保存", err)
	}
	request := closeCommand{Expected: source.UpdatedAt}
	next, _, err := s.closeIteration(ctx, p.ID, source.ID, request)
	if err != nil || next.Generated == nil {
		t.Fatal("缺少后继迭代", err)
	}
	request.Confirm = next.Token
	request.Result = iteration.Result{NextID: next.Generated.ID, Decisions: map[string]string{tasks[0].ID: "next", tasks[1].ID: "backlog", tasks[2].ID: "keep"}}
	if _, changed, err := s.closeIteration(ctx, p.ID, source.ID, request); err != nil || !changed {
		t.Fatal("无法关闭", err)
	}
	for _, req := range []reportRequest{{Kind: "iteration", Iteration: source.ID, Zone: "UTC"}, {Kind: "month", Day: day, Zone: "UTC"}} {
		preview, err := s.projectReport(ctx, p.ID, req)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"计划本期结束（1）", "本期到期（3）", "结转到下一期", "退回待规划", "保留在原迭代", "已标完成，仍有关联任务未完成"} {
			if !strings.Contains(preview.Body, want) {
				t.Fatal("未包含", req.Kind, want, preview.Body)
			}
		}
		if len(preview.PlanLinks) != 8 || preview.PlanRevision == "" || strings.Contains(preview.Body, "不应导出验收原文") || strings.Contains(preview.Body, tasks[0].ID) {
			t.Fatal("报告明细或正文范围不正确", req.Kind, preview.PlanLinks)
		}
		req.VerifyOnly = true
		check, err := s.projectReport(ctx, p.ID, req)
		if err != nil || check.PlanRevision != preview.PlanRevision || check.Body != preview.Body || len(check.PlanLinks) != 0 {
			t.Fatal("保存前复核不稳定", err)
		}
	}
	if err = s.DeleteTask(tasks[1].ID); err != nil {
		t.Fatal(err)
	}
	view, err := s.projectReport(ctx, p.ID, reportRequest{Kind: "iteration", Iteration: source.ID, Zone: "UTC"})
	if err != nil || strings.Contains(view.Body, tasks[1].Title) || !strings.Contains(view.Body, "退回待规划 0 项") || !strings.Contains(view.Body, "关联 2 项") {
		t.Fatal("已回收任务进入迭代决定或里程碑统计", err, view.Body)
	}
}

// TestReportMilestoneSourceReplacement 接收 t（测试上下文），无返回值。回收后同名同日重建的目标沿用旧核对版本时失败。
func TestReportMilestoneSourceReplacement(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "同名目标"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Date(2027, 2, 2, 0, 0, 0, 0, time.UTC)
	input := Milestone{ProjectID: p.ID, Title: "手工验收", DueAt: &due}
	old, err := s.CreateMilestone(input)
	if err != nil {
		t.Fatal(err)
	}
	req := reportRequest{Kind: "month", Day: due.Format(time.DateOnly), Zone: "UTC"}
	before, err := s.projectReport(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteMilestone(old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateMilestone(input); err != nil {
		t.Fatal(err)
	}
	req.VerifyOnly = true
	after, err := s.projectReport(ctx, p.ID, req)
	if err != nil || before.Body != after.Body || after.PlanRevision == "" || before.PlanRevision == after.PlanRevision {
		t.Fatal("同名里程碑替换后来源版本不正确", err)
	}
}
