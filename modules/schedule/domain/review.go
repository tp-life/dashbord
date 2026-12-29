package domain

import "time"

// BaselineItem 是首次确认每日计划时冻结的单条承诺快照（Q26）。
type BaselineItem struct {
	ItemID     string     `json:"item_id"`
	TodoID     string     `json:"todo_id,omitempty"`
	Title      string     `json:"title"`
	IsFocus    bool       `json:"is_focus"`
	EstMinutes int        `json:"est_minutes,omitempty"`
	SortOrder  int        `json:"sort_order"`
	StartAt    *time.Time `json:"start_at,omitempty"`
	EndAt      *time.Time `json:"end_at,omitempty"`
}

// PlanBaselineSnapshot 在当天首次确认计划时冻结，日内调整不修改本基线。
type PlanBaselineSnapshot struct {
	PlanDate    string         `json:"plan_date"`
	ConfirmedAt time.Time      `json:"confirmed_at"`
	Items       []BaselineItem `json:"items"`
}

// CompletedTaskOutcome 表示当日完成的一项唯一任务（不含任何实测工时字段，遵守 Q5 C）。
type CompletedTaskOutcome struct {
	TaskID      string    `json:"task_id"`
	Title       string    `json:"title"`
	CompletedAt time.Time `json:"completed_at"`
	GoalID      string    `json:"goal_id,omitempty"`
	Category    string    `json:"category,omitempty"`
}

// PlannedBlockDistribution 表示用于计划分布汇总的日历预留时段（只表示计划，不表示实测耗时）。
type PlannedBlockDistribution struct {
	Category string   `json:"category"` // goal | project | work | study | life | other
	Interval Interval `json:"interval"`
}

// DailyReviewMetrics 汇总复盘口径（schedule-v2-planning.md 收工与复盘）。
type DailyReviewMetrics struct {
	HasBaseline             bool           `json:"has_baseline"`
	BaselineTotal           int            `json:"baseline_total"`
	BaselineDone            int            `json:"baseline_done"`
	BaselineCompletionRate  *float64       `json:"baseline_completion_rate,omitempty"` // 无基线时为空，绝不伪造 0% 或 100%
	FocusTotal              int            `json:"focus_total"`
	FocusDone               int            `json:"focus_done"`
	TotalCompletedOutcomes  int            `json:"total_completed_outcomes"`
	AdHocCompletedOutcomes  int            `json:"ad_hoc_completed_outcomes"`
	PlannedUnionMinutes     int            `json:"planned_union_minutes"`
	PlannedByCategoryMin    map[string]int `json:"planned_by_category_minutes"`
	HasOverlap              bool           `json:"has_overlap"`
}

// ComputeDailyReviewMetrics 计算日复盘核心指标：
// - 原计划完成率 = 当天结束时已完成的基线项数 / 首次确认基线项数（移出与延期仍在分母中）；
// - 无基线时 HasBaseline=false 且 BaselineCompletionRate=nil；
// - 当日成果按任务 ID 去重，拆分原计划完成与临时新增完成；
// - 计划分布按区间并集统计预留分钟，绝不用完成时间减开始时间推算耗时。
func ComputeDailyReviewMetrics(baseline *PlanBaselineSnapshot, completed []CompletedTaskOutcome, plannedBlocks []PlannedBlockDistribution) DailyReviewMetrics {
	m := DailyReviewMetrics{
		PlannedByCategoryMin: map[string]int{},
	}

	completedSet := map[string]bool{}
	for _, c := range completed {
		if c.TaskID != "" {
			completedSet[c.TaskID] = true
		}
	}
	m.TotalCompletedOutcomes = len(completedSet)

	baselineTaskIDs := map[string]bool{}
	if baseline != nil && len(baseline.Items) > 0 {
		m.HasBaseline = true
		m.BaselineTotal = len(baseline.Items)
		for _, it := range baseline.Items {
			key := it.TodoID
			if key == "" {
				key = it.ItemID
			}
			baselineTaskIDs[key] = true
			done := completedSet[key]
			if done {
				m.BaselineDone++
			}
			if it.IsFocus {
				m.FocusTotal++
				if done {
					m.FocusDone++
				}
			}
		}
		rate := float64(m.BaselineDone) / float64(m.BaselineTotal)
		m.BaselineCompletionRate = &rate
	}

	for id := range completedSet {
		if !baselineTaskIDs[id] {
			m.AdHocCompletedOutcomes++
		}
	}

	// 计算日历预留分布（按类别并集 + 全局并集检测重叠）。
	allIntervals := make([]Interval, 0, len(plannedBlocks))
	byCat := map[string][]Interval{}
	rawSum := 0
	for _, b := range plannedBlocks {
		if !b.Interval.End.After(b.Interval.Start) {
			continue
		}
		cat := b.Category
		if cat == "" {
			cat = "other"
		}
		allIntervals = append(allIntervals, b.Interval)
		byCat[cat] = append(byCat[cat], b.Interval)
		rawSum += b.Interval.Minutes()
	}
	m.PlannedUnionMinutes = UnionMinutes(allIntervals)
	m.HasOverlap = rawSum > m.PlannedUnionMinutes
	for cat, ivs := range byCat {
		m.PlannedByCategoryMin[cat] = UnionMinutes(ivs)
	}
	return m
}
