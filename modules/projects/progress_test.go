// 计划进度使用本模块的隔离数据库，校验全项目摘要与单项重开、回收和旧表单的交互。
package projects

import (
	"dashbord/modules/projects/domain/board"
	"testing"
)

// TestProgressScope 接收 t（测试上下文），无返回值。父子重复、跨目标误计、取消误计或重开仍被排除均终止。
func TestProgressScope(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "进度"})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	goal, err := s.CreateMilestone(Milestone{Title: "交付", ProjectID: p.ID, Done: true, Weight: &zero})
	if err != nil {
		t.Fatal(err)
	}
	legacy := *goal
	legacy.Weight = nil
	legacy.Title = "兼容旧表单"
	goal, err = s.UpdateMilestone(goal.ID, legacy)
	if err != nil || goal.Weight == nil || *goal.Weight != 0 {
		t.Fatal("丢失零权重", err)
	}
	negative := -1
	if _, err = s.CreateMilestone(Milestone{Title: "负权", ProjectID: p.ID, Weight: &negative}); err == nil {
		t.Fatal("允许负权重")
	}
	// add 接收 title、parent、milestone（字符串标题、父项和目标标识），返回新任务，创建失败终止。
	add := func(title, parent, milestone string) *Task {
		t.Helper()
		row, err := s.CreateTask(Task{Title: title, ProjectID: p.ID, MilestoneID: milestone, Work: &board.Work{ParentID: parent}})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	parent := add("父任务", "", goal.ID)
	child := add("未归属子任务", parent.ID, "")
	cancelled := add("取消", "", goal.ID)
	cancelled.Status, cancelled.EndReason = TaskDone, board.Cancelled
	cancelled, err = s.UpdateTask(cancelled.ID, *cancelled)
	if err != nil {
		t.Fatal(err)
	}
	// expect 接收 total、done（应计和已完成件数），无返回值。统计受验收标记影响或读取失败时终止。
	expect := func(total, done int) {
		t.Helper()
		counts, err := s.milestoneCounts(t.Context(), p.ID)
		if err != nil || counts[goal.ID] != (milestoneCount{total: total, done: done}) {
			t.Fatal("目标件数不一致", counts, err)
		}
	}
	expect(0, 0)
	if err = s.changeRecycle(t.Context(), "task", child.ID, removalVersion{project: p.ID, updated: child.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	expect(1, 0)
	if err = s.MoveTasks(p.ID, TaskTodo, []string{cancelled.ID}); err != nil {
		t.Fatal(err)
	}
	reopened, err := s.GetTask(cancelled.ID)
	if err != nil || reopened.EndReason != "" || reopened.DoneAt != nil {
		t.Fatal("重开后仍被排除", err)
	}
	expect(2, 0)
	if err = s.MoveTasks(p.ID, TaskDone, []string{cancelled.ID}); err != nil {
		t.Fatal(err)
	}
	expect(2, 1)
}
