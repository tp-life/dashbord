// 用确定的规划日验证来源任务的时间裁剪、拆分与确认约束，无时钟和数据库依赖。
package domain

import (
	"testing"
	"time"
)

// TestReferenceDayConstraints 接收 t（测试环境），无返回值。默认自动安排、穿越固定占用或提交过量时失败。
func TestReferenceDayConstraints(t *testing.T) {
	start := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	// at 接收分钟偏移 n，返回当日绝对时刻，无异常。
	at := func(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }
	windows := []Interval{{Start: at(540), End: at(900)}}
	busy := []Interval{{Start: at(600), End: at(630)}}
	blocks := []ExistingBlock{{ID: "locked", Start: at(720), End: at(750)}}
	policy := DefaultSchedulePolicy(120)
	policy.BufferMinutes, policy.UtilizationPct, policy.MaxBlockMinutes = 10, 100, 45
	// plan 接收自动开关，返回当前策略下的规划日，无错误。已有块占去三十分钟预算。
	plan := func(auto bool) ReferenceDay {
		return PlanReference(start, at(1440), at(480), at(559).Add(time.Second), at(800), windows, busy, blocks, policy, 180, auto)
	}
	manual := plan(false)
	if len(manual.Suggested) != 0 || manual.Capacity != 90 || len(manual.Free) != 3 || !manual.Free[0].Start.Equal(at(560)) || !manual.Free[2].End.Equal(at(800)) {
		t.Fatal(manual)
	}
	auto := plan(true)
	if len(auto.Suggested) < 2 {
		t.Fatal(auto)
	}
	if _, err := auto.Confirm(auto.Suggested); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]Interval{
		{{Start: at(559), End: at(580)}},
		{{Start: at(590), End: at(610)}},
		{{Start: at(700), End: at(720)}},
		{{Start: at(790), End: at(810)}},
		{{Start: at(650), End: at(680)}, {Start: at(685), End: at(705)}},
		{{Start: at(560), End: at(600)}, {Start: at(630), End: at(690)}},
	} {
		if _, err := manual.Confirm(invalid); err == nil {
			t.Fatal("不应接受", invalid)
		}
	}
	policy.DailyBudgetMin = 0
	if day := plan(true); day.Capacity != 0 || len(day.Suggested) > 0 {
		t.Fatal(day)
	}
}
