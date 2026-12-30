// 核对首页轻量日期查询与完整档案对同一份历史的投影，确保私有分类与移除标记不会通过连续天数泄露。
package practice

import (
	"maps"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// TestGrowthDashboard 接收测试上下文，无返回值。仅在临时库构造三个自然日，比较移除前后统计及关闭激励后的宿主摘要。
func TestGrowthDashboard(t *testing.T) {
	_, s := openTestPracticeStore(t)
	now := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)
	// 临时库按正常本地事务写入，不使用裸表插入，便于同时检查摘要与主键规则。
	for i, mode := range []string{"free", "free", "interview"} {
		if _, err := s.CreatePracticeAttempt(PracticeAttempt{Slug: "demo", Mode: mode, Grade: "good", FinishedAt: now.AddDate(0, 0, -i)}); err != nil {
			t.Fatal(err)
		}
	}
	m := Module{Store: s, Now: func() time.Time { return now }}
	for want := 2; want > 0; want-- {
		_, days, _, err := s.growthDays(now)
		if err != nil {
			t.Fatal(err)
		}
		// 读取期间无并发写入，使用只读事务保证与正式查询相同的可见范围。
		tx, err := s.wb.DB().Begin()
		if err != nil {
			t.Fatal(err)
		}
		archive, err := (&Store{wb: s.wb, tx: tx}).growthArchive(now)
		tx.Rollback()
		if err != nil {
			t.Fatal(err)
		}
		_, full := domain.GrowthStats(archive.Rows, now)
		if !maps.Equal(days, full) || len(days) != want || m.computeStreak(now) != want {
			t.Fatal("日期查询与档案不一致", days, full)
		}
		if want == 2 {
			// 模拟另一设备合入昨日的移除标记，不删除原始作答。
			if _, err = s.applyGrowthMarker(growthMarker(archive.Rows[1].Key)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.SavePracticeSettings(PracticeSettings{HideStreak: true}); err != nil {
		t.Fatal(err)
	}
	summary, err := m.Summary(t.Context())
	if err != nil || m.computeStreak(now) != 0 {
		t.Fatal("关闭未生效", err)
	}
	for _, metric := range summary.Metrics {
		if metric.Key == "streak" {
			t.Fatal("摘要仍然展示激励")
		}
	}
}
