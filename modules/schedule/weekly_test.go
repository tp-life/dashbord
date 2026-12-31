// 日程周报的可见性用例只操作本模块临时库，回收与恢复沿用正式写入路径。
package schedule

import (
	"testing"
	"time"
)

// TestWeeklyTodoRecycle 接收 t（*testing.T，测试上下文），无返回值。写入失败或两周计数与可见待办不一致时终止。
func TestWeeklyTodoRecycle(t *testing.T) {
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 7)
	m, _, _ := newTestModule(t, from)
	// 用同步入口保留真实完成时间。两条同名记录分处周界两侧，恢复时不可按恢复日期重新归周。
	for id, done := range map[string]time.Time{"before": from.Add(-time.Minute), "after": from} {
		if err := m.st.SyncUpsertScheduleTodo(ScheduleTodo{
			ID: id, Title: "交付", Done: true, DoneAt: &done, CreatedAt: done, UpdatedAt: done,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// check 接收 current、previous（int，本期与上期预期完成数），无返回值。缺项与合法的零项必须区分。
	check := func(current, previous int) {
		t.Helper()
		section, err := m.WeeklyStats(t.Context(), from, to)
		if err != nil {
			t.Fatal(err)
		}
		for _, metric := range section.Metrics {
			if metric.Label == "完成待办" {
				if metric.Current != current || metric.Previous != previous {
					t.Fatalf("本期、上期完成数为 %d、%d，期望 %d、%d", metric.Current, metric.Previous, current, previous)
				}
				return
			}
		}
		t.Fatal("周报缺少完成待办")
	}
	check(1, 1)
	batch, n, err := m.st.SoftDeleteTodos([]string{"before", "after"}, from.Add(time.Hour))
	if err != nil || n != 2 || batch == "" {
		t.Fatalf("回收待办失败，数量 %d，错误 %v", n, err)
	}
	check(0, 0)
	if n, err := m.st.RestoreRecycleBinItem("", "", batch); err != nil || n != 2 {
		t.Fatalf("恢复待办失败，数量 %d，错误 %v", n, err)
	}
	check(1, 1)
}
