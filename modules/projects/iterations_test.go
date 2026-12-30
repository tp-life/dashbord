// 迭代测试只使用项目模块与自己的隔离数据库。任务改派、回收、结转均不得自动验收交付目标。
package projects

import (
	"errors"
	"testing"

	"dashbord/modules/projects/domain/iteration"
	"github.com/google/uuid"
)

// TestIterationPeriods 接收 t（测试上下文），无返回值。跨年、闰月与自定义区间延续不符合自然日语义时终止。
func TestIterationPeriods(t *testing.T) {
	for _, tc := range []struct{ kind, start, end, next string }{
		{"week", "2026-12-28", "2027-01-03", "2027-01-10"},
		{"fortnight", "2026-12-28", "2027-01-10", "2027-01-24"},
		{"month", "2028-02-01", "2028-02-29", "2028-03-31"},
		{"custom", "2028-02-28", "2028-03-01", "2028-03-04"},
	} {
		got, err := iteration.Period(tc.kind, tc.start, tc.end)
		if err != nil || got.End != tc.end {
			t.Fatal(tc, got, err)
		}
		next, err := got.Next()
		if err != nil || next.End != tc.next {
			t.Fatal(tc, next, err)
		}
	}
	if _, err := iteration.Period("custom", "2027-02-02", "2027-02-01"); err == nil {
		t.Fatal("接受了负周期")
	}
}

// TestIterationClose 接收 t（迁移后的项目测试库），无返回值。过期预览、缺少决定、重复生成或改写里程碑均终止。
func TestIterationClose(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "报告"})
	if err != nil {
		t.Fatal(err)
	}
	milestone, err := s.CreateMilestone(Milestone{Title: "验收导出结果", ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	cmd := iterationCommand{Operation: uuid.NewString(), Content: iteration.Content{Title: "第一期", Window: iteration.Window{Cadence: "week", Start: "2027-01-01"}}}
	source, changed, err := s.saveIteration(t.Context(), p.ID, cmd)
	if err != nil || !changed {
		t.Fatal("创建迭代", err)
	}
	if same, changed, err := s.saveIteration(t.Context(), p.ID, cmd); err != nil || changed || same.ID != source.ID {
		t.Fatal("创建重试重复写入", err)
	}
	var tasks []*Task
	for _, title := range []string{"结转", "待规划", "保留", "完成"} {
		task, err := s.CreateTask(Task{Title: title, ProjectID: p.ID, MilestoneID: milestone.ID, IterationChoice: &source.ID})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{tasks[3].ID}); err != nil {
		t.Fatal(err)
	}
	request := closeCommand{Expected: source.UpdatedAt}
	first, changed, err := s.closeIteration(t.Context(), p.ID, source.ID, request)
	if err != nil || changed || len(first.Open) != 3 || first.Generated == nil {
		t.Fatal("预览包含已完成或丢失成员", err)
	}
	request.Confirm = first.Token
	request.Result = iteration.Result{NextID: first.Generated.ID, Decisions: map[string]string{tasks[0].ID: "next", tasks[1].ID: "backlog"}}
	if _, _, err = s.closeIteration(t.Context(), p.ID, source.ID, request); err == nil {
		t.Fatal("允许漏选任务")
	}
	request.Result.Decisions[tasks[2].ID] = "keep"
	tasks[1].Description = "其他设备已修改"
	if _, err = s.UpdateTask(tasks[1].ID, *tasks[1]); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.closeIteration(t.Context(), p.ID, source.ID, request); !errors.Is(err, errIterationConflict) {
		t.Fatal("过期预览未失效", err)
	}
	request.Confirm = ""
	second, _, err := s.closeIteration(t.Context(), p.ID, source.ID, request)
	if err != nil || second.Generated == nil || second.Generated.ID != first.Generated.ID || second.Token == first.Token {
		t.Fatal("下一期身份或预览版本错误", err)
	}
	request.Confirm = second.Token
	for _, want := range []bool{true, false} {
		reply, changed, err := s.closeIteration(t.Context(), p.ID, source.ID, request)
		if err != nil || !reply.Closed || changed != want {
			t.Fatal("关闭或重发异常", err)
		}
	}
	rows, err := readIterations(s.db, p.ID, false)
	if err != nil || len(rows) != 2 || rows[0].Ending == nil {
		t.Fatal("没有保存决议或重复生成下一期", err)
	}
	for i, want := range []string{first.Generated.ID, "", source.ID, source.ID} {
		row, err := s.GetTask(tasks[i].ID)
		if err != nil || row.details().IterationID != want || row.MilestoneID != milestone.ID {
			t.Fatal("任务归属错误", i, err)
		}
	}
	goal, err := s.GetMilestone(milestone.ID)
	if err != nil || goal.Done {
		t.Fatal("关闭迭代不应验收里程碑", err)
	}
	if _, err = s.CreateTask(Task{ProjectID: p.ID, Title: "迟到任务", IterationChoice: &source.ID}); !errors.Is(err, errIterationConflict) {
		t.Fatal("允许新任务进入已结束的迭代", err)
	}
}

// TestIterationRecycleReassignment 接收 t（隔离数据库），无返回值。跨项目分配、恢复后覆盖改派或弱引用丢失时终止。
func TestIterationRecycleReassignment(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "归属"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := s.CreateProject(Project{Name: "其他项目"})
	if err != nil {
		t.Fatal(err)
	}
	item, _, err := s.saveIteration(t.Context(), p.ID, iterationCommand{Operation: uuid.NewString(), Content: iteration.Content{Title: "五月", Window: iteration.Window{Start: "2027-05-01", Cadence: "month"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateTask(Task{ProjectID: q.ID, Title: "不可跨项目", IterationChoice: &item.ID}); !errors.Is(err, errIterationConflict) {
		t.Fatal("接受跨项目归属", err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "原任务", IterationChoice: &item.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeRecycle(t.Context(), "iteration", item.ID, removalVersion{project: p.ID, updated: item.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	old, err := s.UpdateTask(task.ID, Task{Title: "仍可编辑"})
	if err != nil || old.details().IterationID != item.ID {
		t.Fatal("旧表单覆盖原归属", err)
	}
	empty := ""
	old.IterationChoice = &empty
	if _, err = s.UpdateTask(old.ID, *old); err != nil {
		t.Fatal(err)
	}
	rows, err := readIterations(s.db, p.ID, true)
	if err != nil || len(rows) != 1 || rows[0].Life == nil {
		t.Fatal("回收后无法定位", err)
	}
	if err = s.changeRecycle(t.Context(), "iteration", item.ID, removalVersion{project: p.ID, updated: rows[0].UpdatedAt}, rows[0].Life.Batch); err != nil {
		t.Fatal(err)
	}
	current, err := s.GetTask(task.ID)
	if err != nil || current.details().IterationID != "" {
		t.Fatal("恢复覆盖后续改派", err)
	}
}
