package domain

import (
	"testing"
	"time"
)

func TestSchedulingExampleA_UtilizationAndBudgetDualConstraint(t *testing.T) {
	// 例 A：上午窗口 09:00-12:00，会议 09:30-10:30 与 10:00-11:00（并集 90m，空档 30+60=90m）。
	// 预算余 120m，使用率 80% -> 自动新增上限 72m。60m 不可拆任务放 11:00-12:00；余 12m 不能再放 15m 块。
	loc := time.FixedZone("UTC+8", 8*3600)
	dayStart := time.Date(2026, 12, 8, 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)
	now := time.Date(2026, 12, 8, 8, 30, 0, 0, loc)

	windows := []Interval{{Start: dayStart.Add(9 * time.Hour), End: dayStart.Add(12 * time.Hour)}}
	busy := []Interval{
		{Start: dayStart.Add(9*time.Hour + 30*time.Minute), End: dayStart.Add(10*time.Hour + 30*time.Minute)},
		{Start: dayStart.Add(10 * time.Hour), End: dayStart.Add(11 * time.Hour)},
	}
	policy := DefaultSchedulePolicy(120)
	tasks := []CandidateTask{
		{ID: "t1", Title: "60分不可拆", Priority: 3, EstMinutes: 60, AllowSplit: false},
		{ID: "t2", Title: "15分小任务", Priority: 2, EstMinutes: 15, AllowSplit: false},
	}

	res := PlanTasks(dayStart, dayEnd, now, windows, busy, nil, tasks, policy)
	if res.Availability.BusyUnionMinutes != 90 {
		t.Fatalf("忙碌并集应为 90m，实得 %d", res.Availability.BusyUnionMinutes)
	}
	if res.Availability.TotalFreeMinutes != 90 {
		t.Fatalf("空档总计应为 90m，实得 %d", res.Availability.TotalFreeMinutes)
	}
	if res.Availability.AutoQuotaMinutes != 72 {
		t.Fatalf("自动新增上限应为 72m，实得 %d", res.Availability.AutoQuotaMinutes)
	}
	if len(res.Proposed) != 1 {
		t.Fatalf("应仅排入 1 个 60m 块，实得 %+v", res.Proposed)
	}
	if res.Proposed[0].TaskID != "t1" || res.Proposed[0].Start.Hour() != 11 || res.Proposed[0].End.Hour() != 12 {
		t.Fatalf("60m 任务应放在 11:00-12:00，实得 %+v", res.Proposed[0])
	}
	if len(res.Unscheduled) != 1 || res.Unscheduled[0].TaskID != "t2" {
		t.Fatalf("余 12m 额度不能再放 15m 任务，应进未排列表: %+v", res.Unscheduled)
	}
}

func TestSchedulingExampleB_LateNightNoSlot(t *testing.T) {
	// 例 B：23:40 自动排入 30m 不可拆任务，无合法连续空档，新增安排为 0。
	loc := time.FixedZone("UTC+8", 8*3600)
	dayStart := time.Date(2026, 12, 8, 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)
	now := time.Date(2026, 12, 8, 23, 40, 0, 0, loc)
	windows := []Interval{{Start: dayStart.Add(9 * time.Hour), End: dayStart.Add(22 * time.Hour)}}

	res := PlanTasks(dayStart, dayEnd, now, windows, nil, nil, []CandidateTask{
		{ID: "t1", Title: "整理文档", EstMinutes: 30, AllowSplit: false},
	}, DefaultSchedulePolicy(240))
	if len(res.Proposed) != 0 {
		t.Fatalf("例 B 新增安排必须为 0，实得 %+v", res.Proposed)
	}
	if len(res.Unscheduled) != 1 {
		t.Fatalf("例 B 应返回未排原因，实得 %+v", res.Unscheduled)
	}
}

func TestSchedulingExampleC_ConflictKeepsLockedMovesUnlocked(t *testing.T) {
	// 例 C：15:00 临时会议覆盖两个块，锁定块保持原位，未锁定块建议移动到可用空档。
	loc := time.FixedZone("UTC+8", 8*3600)
	dayStart := time.Date(2026, 12, 8, 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)
	now := time.Date(2026, 12, 8, 13, 0, 0, 0, loc)
	windows := []Interval{{Start: dayStart.Add(14 * time.Hour), End: dayStart.Add(18 * time.Hour)}}
	meeting := Interval{Start: dayStart.Add(15 * time.Hour), End: dayStart.Add(16 * time.Hour)}
	existing := []ExistingBlock{
		{ID: "b-lock", TodoID: "t1", Title: "锁定块", Start: dayStart.Add(15 * time.Hour), End: dayStart.Add(15*time.Hour + 30*time.Minute), Locked: true},
		{ID: "b-free", TodoID: "t2", Title: "可移块", Start: dayStart.Add(15*time.Hour + 30*time.Minute), End: dayStart.Add(16 * time.Hour), Locked: false},
	}

	diffs := ResolveConflictDiff(dayStart, dayEnd, now, windows, nil, meeting, existing, DefaultSchedulePolicy(240))
	if len(diffs) != 2 {
		t.Fatalf("应返回 2 条冲突差异，实得 %+v", diffs)
	}
	byID := map[string]ConflictDiffItem{}
	for _, d := range diffs {
		byID[d.BlockID] = d
	}
	if byID["b-lock"].Action != "keep_locked" {
		t.Fatalf("锁定块应保持原位: %+v", byID["b-lock"])
	}
	if byID["b-free"].Action != "move" || byID["b-free"].NewStart == nil {
		t.Fatalf("未锁定块应建议移动到空档: %+v", byID["b-free"])
	}
	if (Interval{Start: *byID["b-free"].NewStart, End: *byID["b-free"].NewEnd}).Overlaps(meeting) {
		t.Fatalf("新建议时段不得仍与会议重叠: %+v", byID["b-free"])
	}
}

func TestRecurrenceInvalidMonthDayAndModesAndDST(t *testing.T) {
	// 每月 31 日：2026 年非闰年 2 月测试 clamp / skip / rollover 三策略。
	jan31 := time.Date(2026, 1, 31, 9, 0, 0, 0, time.UTC)
	clamp, ok := NextOccurrence(jan31, time.Time{}, RecurrenceRule{Repeat: RepeatMonthly, AnchorDay: 31, InvalidDayPolicy: InvalidDayClamp}, time.UTC, nil)
	if !ok || clamp.Format("2006-01-02") != "2026-02-28" {
		t.Fatalf("clamp 应落 2026-02-28，实得 %v (ok=%v)", clamp, ok)
	}
	// 下一月仍锚定 31 日 -> 2026-03-31。
	mar, ok := NextOccurrence(clamp, time.Time{}, RecurrenceRule{Repeat: RepeatMonthly, AnchorDay: 31, InvalidDayPolicy: InvalidDayClamp}, time.UTC, nil)
	if !ok || mar.Format("2006-01-02") != "2026-03-31" {
		t.Fatalf("3 月应恢复锚点 2026-03-31，实得 %v", mar)
	}

	skip, ok := NextOccurrence(jan31, time.Time{}, RecurrenceRule{Repeat: RepeatMonthly, AnchorDay: 31, InvalidDayPolicy: InvalidDaySkip}, time.UTC, nil)
	if !ok || skip.Format("2006-01-02") != "2026-03-31" {
		t.Fatalf("skip 应跳过 2 月直达 2026-03-31，实得 %v", skip)
	}

	roll, ok := NextOccurrence(jan31, time.Time{}, RecurrenceRule{Repeat: RepeatMonthly, AnchorDay: 31, InvalidDayPolicy: InvalidDayRollover}, time.UTC, nil)
	if !ok || roll.Format("2006-01-02") != "2026-03-01" {
		t.Fatalf("rollover 应顺延至 2026-03-01，实得 %v", roll)
	}

	// 完成后重复：原截止 12/05，12/10 完成，按 7 天间隔应推至 12/17 09:00。
	dec5 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	done10 := time.Date(2026, 12, 10, 18, 30, 0, 0, time.UTC)
	after, ok := NextOccurrence(dec5, done10, RecurrenceRule{Repeat: RepeatWeekly, Mode: RepeatModeAfterCompletion}, time.UTC, nil)
	if !ok || after.Format("2006-01-02 15:04") != "2026-12-17 09:00" {
		t.Fatalf("完成后重复应为 2026-12-17 09:00，实得 %v", after)
	}

	// 夏令时 23 小时日（America/New_York 2026-03-08 春季跳钟）：按本地钟点 09:00 推进，不是 +24h。
	ny, err := time.LoadLocation("America/New_York")
	if err == nil {
		beforeDST := time.Date(2026, 3, 7, 9, 0, 0, 0, ny)
		afterDST, ok := NextOccurrence(beforeDST, time.Time{}, RecurrenceRule{Repeat: RepeatDaily}, ny, nil)
		if !ok || afterDST.In(ny).Hour() != 9 || afterDST.In(ny).Day() != 8 {
			t.Fatalf("DST 跨日应保持本地 09:00，实得 %v", afterDST.In(ny))
		}
		if afterDST.Sub(beforeDST) != 23*time.Hour {
			t.Fatalf("春季 DST 跨日实际间隔应为 23h，实得 %v", afterDST.Sub(beforeDST))
		}
	}
}

func TestGoalProgressAcceptanceExample(t *testing.T) {
	// 验收例：父目标直属任务 1/1，阶段 A 1/3，阶段 B 0/1 -> 默认 2/5 = 40%；
	// 三组权重 20%/60%/20% -> 20*(1/1)+60*(1/3)+20*(0/1) = 40%；完成阶段 B 任务后按件数 3/5 = 60%。
	stages := []GoalStageInput{
		{ID: "st-a", Title: "阶段 A", Weight: 60},
		{ID: "st-b", Title: "阶段 B", Weight: 20},
	}
	tasks := []GoalTaskRef{
		{ID: "t1", GoalID: "g-root", Done: true},
		{ID: "t2", GoalID: "st-a", Done: true},
		{ID: "t3", GoalID: "st-a", Done: false},
		{ID: "t4", GoalID: "st-a", Done: false},
		{ID: "t5", GoalID: "st-b", Done: false},
		{ID: "t-abandoned", GoalID: "st-b", Abandoned: true},
	}
	rAuto := ComputeGoalProgress(GoalProgressInput{GoalID: "g-root", Status: "active", Mode: ProgressModeAuto, Stages: stages, Tasks: tasks})
	if rAuto.DoneCount != 2 || rAuto.TotalCount != 5 || rAuto.Percent != 40 || rAuto.ExcludedCount != 1 {
		t.Fatalf("自动完成率验收失败: %+v", rAuto)
	}
	rWeight := ComputeGoalProgress(GoalProgressInput{GoalID: "g-root", Status: "active", Mode: ProgressModeStageWeight, DirectWeight: 20, Stages: stages, Tasks: tasks})
	if rWeight.Percent != 40 || rWeight.WeightInvalid {
		t.Fatalf("阶段权重验收失败: %+v", rWeight)
	}
	tasks[4].Done = true
	rAuto2 := ComputeGoalProgress(GoalProgressInput{GoalID: "g-root", Status: "active", Mode: ProgressModeAuto, Stages: stages, Tasks: tasks})
	if rAuto2.DoneCount != 3 || rAuto2.TotalCount != 5 || rAuto2.Percent != 60 {
		t.Fatalf("阶段 B 完成后应为 3/5 (60%%)，实得 %+v", rAuto2)
	}
	// 满格需显式确认验收。
	rFull := ComputeGoalProgress(GoalProgressInput{GoalID: "g-root", Status: "active", Mode: ProgressModeNumeric, MetricTarget: 10, MetricCurrent: 12})
	if rFull.Percent != 100 || !rFull.NeedsConfirmation {
		t.Fatalf("数值指标满格应封顶 100%% 并提示验收确认: %+v", rFull)
	}
}

func TestDailyReviewAcceptanceExample(t *testing.T) {
	// 验收例：确认 5 项，移出 2 项，余下 3 项全完成，临时新增 3 项完成 2 项 ->
	// 原计划完成率 3/5 (0.6)，当日成果 5 项，临时完成 2 项。
	base := &PlanBaselineSnapshot{
		PlanDate:    "2026-12-08",
		ConfirmedAt: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC),
		Items: []BaselineItem{
			{ItemID: "i1", TodoID: "t1", IsFocus: true},
			{ItemID: "i2", TodoID: "t2", IsFocus: true},
			{ItemID: "i3", TodoID: "t3", IsFocus: true},
			{ItemID: "i4", TodoID: "t4"},
			{ItemID: "i5", TodoID: "t5"},
		},
	}
	completed := []CompletedTaskOutcome{
		{TaskID: "t1"}, {TaskID: "t2"}, {TaskID: "t3"},
		{TaskID: "adhoc-1"}, {TaskID: "adhoc-2"},
	}
	m := ComputeDailyReviewMetrics(base, completed, nil)
	if !m.HasBaseline || m.BaselineDone != 3 || m.BaselineTotal != 5 || m.BaselineCompletionRate == nil || *m.BaselineCompletionRate != 0.6 {
		t.Fatalf("原计划完成率应为 3/5: %+v", m)
	}
	if m.TotalCompletedOutcomes != 5 || m.AdHocCompletedOutcomes != 2 {
		t.Fatalf("当日成果应为 5（临时 2）: %+v", m)
	}
	// 无基线时不伪造 0% 或 100%。
	mNoBase := ComputeDailyReviewMetrics(nil, completed, nil)
	if mNoBase.HasBaseline || mNoBase.BaselineCompletionRate != nil {
		t.Fatalf("无基线时不应伪造完成率: %+v", mNoBase)
	}
}
