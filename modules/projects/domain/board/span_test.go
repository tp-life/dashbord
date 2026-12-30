// 自然日区间与后继顺延回归。日期不受设备时区或日程执行状态影响。
package board

import "testing"

// TestShiftPlan 接收 t（测试上下文），无返回值。闰日、依赖汇合、循环或已结束任务的边界不符合预期时终止。
func TestShiftPlan(t *testing.T) {
	bars := []Bar{
		{ID: "A", Span: &Span{"2028-02-26", "2028-02-27"}},
		{ID: "B", Span: &Span{"2028-02-28", "2028-02-29"}, Before: []string{"A"}},
		{ID: "C", Span: &Span{"2028-02-28", "2028-03-01"}, Before: []string{"A"}},
		{ID: "D", Span: &Span{"2028-03-02", "2028-03-02"}, Before: []string{"B", "C"}},
		{ID: "E", Closed: true, Span: &Span{"2028-02-29", "2028-03-03"}, Before: []string{"A"}},
		{ID: "F", Before: []string{"A"}},
	}
	next := &Span{"2028-02-28", "2028-02-29"}
	one, err := ShiftPlan(bars, "A", next, false)
	if err != nil || len(one) != 1 {
		t.Fatal(one, err)
	}
	all, err := ShiftPlan(bars, "A", next, true)
	if err != nil || len(all) != 4 || all[3].ID != "D" || all[3].After.Start != "2028-03-04" || bars[3].Span.Start != "2028-03-02" {
		t.Fatal(all, err)
	}
	bars[0].Before = []string{"D"}
	if _, err := ShiftPlan(bars, "A", next, true); err == nil {
		t.Fatal("顺延未拦截循环")
	}
	if _, err := ShiftPlan(bars, "A", &Span{"2027-02-29", "2027-03-01"}, false); err == nil {
		t.Fatal("非闰年日期未拦截")
	}
}
