// 按固定规划日检验复习负担。测试只操作排期值对象，避免模拟过程产生正式评分。
package domain

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
)

// TestOutlookShifts 接收测试上下文，无返回值。跨夏令时的日界、限幅、守恒、峰值下降或输入顺序不独立时失败。
func TestOutlookShifts(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 7, 23, 30, 0, 0, loc)
	var units []OutlookUnit
	// add 接收距今天数、排期间隔、重复个数、风险档与类型，追加测试数据。各单元表示独立的挖空或题目，无返回值及外部错误。
	add := func(offset, interval, n int, risk string, problem bool) {
		at := now.AddDate(0, 0, offset)
		for range n {
			units = append(units, OutlookUnit{State: ScheduleState{DueAt: &at, Interval: float64(interval), Risk: risk}, Problem: problem})
		}
	}
	add(-2, 20, 3, "high", false)
	add(0, 10, 1, "watch", true)
	add(1, 12, 2, "steady", false)
	add(5, 30, 8, "steady", false)
	add(5, 30, 8, "steady", true)
	add(8, 9, 6, "steady", true)
	add(15, 30, 4, "", false)
	add(90, 30, 1, "steady", false)
	units = append(units, OutlookUnit{State: ScheduleState{Pending: 2}})
	result := BuildReviewOutlook(DefaultPolicy(true), units, now)
	if result.Days[1].Date != "2026-03-08" || result.Days[1].Due.Cards != 2 || result.Pending.Cards != 2 || result.Overdue.Cards != 3 || result.High.Cards != 3 || result.Watch.Problems != 1 {
		t.Fatal("日界、积压或待核实数量不符", result.Days[:2])
	}
	if len(result.Moves) != 3 || result.Days[5].Suggested != (ReviewCount{Cards: 2, Problems: 2}) {
		t.Fatal("未在三天内平衡两类单元", result.Moves)
	}
	before, after := ReviewCount{}, ReviewCount{}
	for i, d := range result.Days {
		before.Cards += d.Due.Cards
		before.Problems += d.Due.Problems
		after.Cards += d.Suggested.Cards
		after.Problems += d.Suggested.Problems
		if (i < 2 || i > 5) && d.Due != d.Suggested {
			t.Fatal("超出可移动范围", d)
		}
	}
	if before != after || before != (ReviewCount{Cards: 17, Problems: 15}) {
		t.Fatal("丢失或重复派发", before, after)
	}
	slices.Reverse(units)
	if !reflect.DeepEqual(result, BuildReviewOutlook(DefaultPolicy(true), units, now)) {
		t.Fatal("结果依赖输入顺序")
	}
	for _, policy := range []ReviewPolicy{DefaultPolicy(false), {Algorithm: "fixed", Version: "1", Days: []int{30}, Failure: "reset"}} {
		if r := BuildReviewOutlook(policy, units, now); len(r.Moves) > 0 {
			t.Fatal("旧策略或固定周期发生偏移", r.Moves)
		}
	}
}

// TestRecallRiskBands 接收测试上下文，无返回值。保持目标、五个百分点分界或无效输入处理错误时立即失败。
func TestRecallRiskBands(t *testing.T) {
	for _, tc := range []struct {
		value float64
		band  string
	}{{0.9, "steady"}, {0.88, "watch"}, {0.85, "high"}, {0, "high"}, {math.NaN(), ""}, {2, ""}} {
		if got := recallRisk(tc.value, 0.9); got != tc.band {
			t.Fatal(tc, got)
		}
	}
}
