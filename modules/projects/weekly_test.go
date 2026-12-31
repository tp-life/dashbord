// 项目周报在模块自身的临时库上校验，不需要周报宿主或其他业务模块。
package projects

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
)

// TestProjectWeeklyZoneBoundary 接收 t（*testing.T，独立项目库），无返回值。
// 同一批异机任务在不同地区可能归入不同周。宿主统计与项目正文必须分别命中正确任务，读写失败立即中止。
func TestProjectWeeklyZoneBoundary(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "周界"})
	if err != nil {
		t.Fatal(err)
	}
	// 上海周一零点创建的两条任务，在纽约周一零点前一纳秒及零点整完成。
	// 使用同步入口在各自事务中完整落库，避免本机创建流程把时间替换成当前时刻。
	created := time.Date(2026, 3, 8, 16, 0, 0, 0, time.UTC)
	midnight := time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC)
	for i, done := range []time.Time{midnight.Add(-time.Nanosecond), midnight} {
		task := Task{
			ID: fmt.Sprintf("boundary-%d", i), ProjectID: project.ID, Number: i + 1,
			Title: fmt.Sprintf("交付样本%d", i), Status: TaskDone, CreatedAt: created, DoneAt: &done,
		}
		if _, err := st.SyncUpsertTask(task); err != nil {
			t.Fatal(err)
		}
	}
	m := NewWithStore(st)
	for _, sample := range []struct {
		zone, monday       string
		hours, created     int
		before, atMidnight bool
	}{
		{"Asia/Shanghai", "2026-03-02", 168, 0, false, false},
		{"Asia/Shanghai", "2026-03-09", 168, 2, true, true},
		{"America/New_York", "2026-03-02", 167, 2, true, false},
		{"America/New_York", "2026-03-09", 168, 0, false, true},
	} {
		zone, err := time.LoadLocation(sample.zone)
		if err != nil {
			t.Fatal(err)
		}
		from, err := time.ParseInLocation(time.DateOnly, sample.monday, zone)
		if err != nil {
			t.Fatal(err)
		}
		// 独立给出周长，防止两处实现都以固定 168 小时计算时相互印证。
		to := from.Add(time.Duration(sample.hours) * time.Hour)
		view, err := st.projectReport(t.Context(), project.ID, reportRequest{Kind: "week", Day: sample.monday, Zone: sample.zone})
		if err != nil || !view.window.From.Equal(from) || !view.window.To.Equal(to) ||
			strings.Contains(view.Body, "交付样本0") != sample.before || strings.Contains(view.Body, "交付样本1") != sample.atMidnight {
			t.Fatal("项目周报归属错误", sample, err)
		}
		done := strings.Count(view.Body, "交付样本")
		section, err := m.WeeklyStats(t.Context(), from, to)
		if err != nil || len(section.Metrics) != 2 || section.Metrics[0].Current != done || section.Metrics[1].Current != sample.created ||
			!strings.Contains(view.Body, fmt.Sprintf("期间新建 %d 项，交付 %d 项", sample.created, done)) {
			t.Fatal("周报指标与按当地周界统计的任务不符", sample, section, err)
		}
	}
}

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
