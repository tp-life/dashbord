// 项目报告仅依赖领域事实，覆盖自然日边界、重复任务与取消关闭，不读取网络或本机数据库。
package report

import (
	"testing"
	"time"
)

// TestReportCalendar 接收 t（*testing.T），无返回值。夏令时、左闭右开、跨年周界或重复交付计数异常时失败。
func TestReportCalendar(t *testing.T) {
	w, err := Period("day", "2026-03-08", "", "America/New_York")
	if err != nil || w.To.Sub(w.From) != 23*time.Hour {
		t.Fatal("夏令时自然日错误", w, err)
	}
	a := Task{ID: "a", Status: "done", Created: w.From, Done: &w.From}
	b := Task{ID: "b", Status: "done", Created: w.From, Done: &w.To}
	canceled := Task{ID: "c", Status: "done", EndReason: "cancelled", Created: w.From, Done: &w.From}
	summary := w.Summarize([]Task{a, a, b, canceled, {ID: "d", Created: w.From, Blocked: true}, {ID: "e", Created: w.To}})
	if summary.Created != 4 || len(summary.Delivered) != 1 || len(summary.Blocked) != 1 || len(summary.Open) != 0 {
		t.Fatal(summary)
	}
	week, err := Period("week", "2027-01-01", "", "Asia/Shanghai")
	if err != nil || week.From.Format(time.DateOnly) != "2026-12-28" || week.To.Format(time.DateOnly) != "2027-01-04" {
		t.Fatal(week, err)
	}
}
