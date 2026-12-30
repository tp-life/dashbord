// 项目周报在模块自身的临时库上校验，不需要周报宿主或其他业务模块。
package projects

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
)

// TestProjectWeeklyStats 以 t（*testing.T）验证跨时区区间边界及状态计数，无返回值，写入或统计不符立即失败。
func TestProjectWeeklyStats(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	// 工作量点数和计划分钟是独立估计值。以不同量级的样本核实项目报告和周报贡献都只统计真实交付。
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "one", Status: TaskDone,
		Work: &board.Work{Estimate: 87654, Timing: &board.Timing{Minutes: 76543}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "two"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	view, err := st.projectReport(t.Context(), p.ID, reportRequest{Kind: "week", Zone: "UTC", Day: task.CreatedAt.UTC().Format(time.DateOnly)})
	if err != nil || !strings.Contains(view.Body, "未统计实际耗时") || strings.Contains(view.Body, "87654") || strings.Contains(view.Body, "76543") {
		t.Fatal("周报混入估算或缺少实耗说明", err)
	}
	start := task.CreatedAt.In(time.FixedZone("UTC+8", 8*3600))
	for _, test := range []struct {
		from, to      time.Time
		done, created int
	}{
		{start.Add(-time.Hour), start, 0, 0},
		{start, start.Add(time.Hour), 1, 2},
	} {
		section, err := m.WeeklyStats(t.Context(), test.from, test.to)
		if err != nil || len(section.Metrics) != 2 || section.Metrics[0].Label != "完成任务" || section.Metrics[1].Label != "新建任务" ||
			section.Metrics[0].Current != test.done || section.Metrics[1].Current != test.created {
			t.Fatalf("统计不符 %+v %v", section, err)
		}
	}
	if _, err = m.WeeklyStats(t.Context(), start, start); err == nil {
		t.Fatal("未拒绝无效区间")
	}
}
