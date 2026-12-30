// 复盘风险的领域用例只使用任务快照和进出次数，避免把设备相关流水或数据库行为混入统计口径。
package report

import (
	"strings"
	"testing"
)

// TestRiskMovementClassification 接收 t（*testing.T 测试上下文），无返回值。
// 关闭仍保留标志、重复进入、仅有退出或缺失证据被误分类时报告失败。
func TestRiskMovementClassification(t *testing.T) {
	window, err := Period("month", "2024-02-14", "", "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	var totals RiskTotals
	if totals.Candidate(window) != "" {
		t.Fatal("缺失证据不能生成结论")
	}
	for _, sample := range []struct {
		task            Task
		entered, exited int
		state, filter   string
	}{
		{Task{ID: "private-A", Title: "隐私标题", Blocked: true, Waiting: true}, 2, 1, "both", "active"},
		{Task{ID: "private-B", Blocked: true, Status: "done", EndReason: "cancelled"}, 0, 1, "closed", "closed"},
		{Task{ID: "private-C"}, 0, 1, "unmarked", "unmarked"},
		{Task{ID: "private-D", Waiting: true}, 1, 0, "waiting", "active"},
		{Task{ID: "private-E", Blocked: true}, 1, 0, "blocked", "active"},
	} {
		row, ok := sample.task.Movement(sample.entered, sample.exited)
		if !ok || row.State != sample.state || !row.Matches("") || !row.Matches(sample.filter) || row.Matches("unknown") || row.Matches("repeated") != (sample.entered > 1) {
			t.Fatal("任务分类与进出证据不一致", row)
		}
		totals.Include(row)
	}
	if totals != (RiskTotals{Affected: 5, Entered: 4, Exited: 3, Repeated: 1, Active: 3, Closed: 1}) {
		t.Fatal(totals)
	}
	text := totals.Candidate(window)
	if strings.Contains(text, "private") || strings.Contains(text, "隐私标题") || !strings.Contains(text, "2024-02-01 至 2024-02-29") || !strings.Contains(text, "退出含关闭任务") {
		t.Fatal(text)
	}
	for _, counts := range [][2]int{{0, 0}, {-1, 1}, {1, -1}} {
		if _, ok := (Task{ID: "invalid"}).Movement(counts[0], counts[1]); ok {
			t.Fatal("错误计数不应产生核对条目", counts)
		}
	}
	if _, ok := (Task{}).Movement(1, 0); ok {
		t.Fatal("缺少任务标识无法归并")
	}
}
