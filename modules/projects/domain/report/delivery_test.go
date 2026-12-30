// 交付对照只依赖给定时区和任务快照。用例不访问数据库、设备时钟或外部模型。
package report

import (
	"testing"
	"time"
)

// TestDeliveryComparison 接收 t（隔离测试上下文），无返回值。目标错位、夏令时按固定时长计算、跨期与取消误判时失败。
func TestDeliveryComparison(t *testing.T) {
	w, err := Period("month", "2026-03-08", "", "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	midnight := w.From.AddDate(0, 0, 7)
	next := midnight.AddDate(0, 0, 1)
	last := next.Add(-time.Nanosecond)
	if next.Sub(midnight) != 23*time.Hour {
		t.Fatal("样本没有跨越夏令时")
	}
	early := w.From.Add(-time.Hour)
	day := midnight.Format(time.DateOnly)
	all := Task{ID: "calendar", Status: "done", Created: w.From, PlanEnd: day, Due: &midnight, AllDay: true, Done: &last}
	timed := Task{ID: "timed", Status: "done", Created: w.From, PlanEnd: day, Due: &midnight, Done: &last}
	result := w.Compare([]Task{
		all, all, timed,
		{ID: "boundary", Status: "done", Created: w.From, PlanEnd: day, Due: &midnight, AllDay: true, Done: &next},
		{ID: "after", Status: "done", Created: w.From, PlanEnd: "2026-03-31", Due: &w.To, Done: &w.To},
		{ID: "before", Status: "done", Created: early, PlanEnd: "2026-03-01", Done: &early},
		{ID: "open", Status: "todo", Created: w.From, PlanEnd: day},
		{ID: "cancel", Status: "done", Created: w.From, PlanEnd: day, EndReason: "cancelled", Done: &last},
		{ID: "unknown", Status: "done", Created: w.From, PlanEnd: day},
		{ID: "other", Status: "done", Created: w.From, PlanEnd: "2026-04-01", Due: &last, Done: &last},
		{ID: "future", Status: "todo", Created: w.To, PlanEnd: day},
	})
	counts := result.Planned.Counts
	if len(result.Planned.Rows) != 8 || counts[OnTime] != 3 || counts[Late] != 2 || counts[Outstanding] != 1 || counts[Withdrawn] != 1 || counts[UnknownDate] != 1 {
		t.Fatalf("计划结束口径错误 %+v", counts)
	}
	if len(result.Due.Rows) != 4 || result.Due.Counts[OnTime] != 2 || result.Due.Counts[Late] != 2 || result.Due.Rows[0].State != OnTime || result.Due.Rows[1].State != Late {
		t.Fatalf("定时与全天截止混淆 %+v", result.Due)
	}
	if len(result.Outside) != 1 || result.Outside[0].ID != "other" {
		t.Fatal("期间计划外的交付范围错误")
	}
}
