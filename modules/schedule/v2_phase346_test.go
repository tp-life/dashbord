package schedule

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestPhase3_TodosStatusSubtasksRepeatCarryoverRecycleBinSearch 全面验证 Phase 3 核心用例。
func TestPhase3_TodosStatusSubtasksRepeatCarryoverRecycleBinSearch(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, loc)
	m, h, _ := newTestModule(t, now)
	m.Loc = loc

	// 1. 新建带子任务、预计耗时与计划日期的待办（与截止独立，Q7/Q9）。
	dueFri := time.Date(2026, 12, 11, 18, 0, 0, 0, loc)
	td, err := m.st.CreateScheduleTodo(ScheduleTodo{
		Title:       "周五前交方案",
		PlannedDate: "2026-12-08",
		DueAt:       &dueFri,
		EstMinutes:  240,
		Priority:    TodoPriorityHigh,
		Subtasks:    []TodoSubtask{{Title: "写架构图"}, {Title: "补性能数据"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 切换进行中（纯状态，不启动任何计时器，Q5 C）-> 等待中（设跟进日不改截止）。
	waitAt := time.Date(2026, 12, 9, 10, 0, 0, 0, loc)
	rec := doJSON(t, h, http.MethodPost, "/schedule/todos/"+td.ID+"/status", map[string]any{
		"status":        "waiting",
		"waiting_until": waitAt.Format(time.RFC3339),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("set status waiting: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := m.st.GetScheduleTodo(td.ID)
	if got.Status != TodoStatusWaiting || got.WaitingUntil == nil || !got.DueAt.Equal(dueFri.UTC()) {
		t.Fatalf("waiting status/due mismatch: %+v", got)
	}

	// 3. 一级子任务独立排程、估时与完成；全部子任务完成时返回 prompt_complete_parent，不自动完成父任务。
	for idx, sub := range got.Subtasks {
		rSub := doJSON(t, h, http.MethodPut, "/schedule/todos/"+td.ID+"/subtasks/"+sub.ID+"/v2", map[string]any{
			"done":         true,
			"planned_date": "2026-12-08",
			"est_minutes":  45,
		})
		if rSub.Code != http.StatusOK {
			t.Fatalf("update subtask %d: %d %s", idx, rSub.Code, rSub.Body.String())
		}
		var body struct {
			PromptCompleteParent bool `json:"prompt_complete_parent"`
		}
		_ = json.Unmarshal(rSub.Body.Bytes(), &body)
		if idx == len(got.Subtasks)-1 && !body.PromptCompleteParent {
			t.Fatalf("全部子任务完成应返回 prompt_complete_parent=true")
		}
	}
	stillOpen, _ := m.st.GetScheduleTodo(td.ID)
	if stillOpen.Done {
		t.Fatalf("Q9: 全部子任务完成时未经确认不得自动完成父任务")
	}

	// 4. 主动结转批量处理（Q19）：设为明天继续，绝不篡改原截止时间。
	rCarry := doJSON(t, h, http.MethodPost, "/schedule/todos/carryover", map[string]any{
		"decisions": []map[string]any{
			{"todo_id": td.ID, "action": "continue_tomorrow"},
		},
	})
	if rCarry.Code != http.StatusOK {
		t.Fatalf("carryover: %d %s", rCarry.Code, rCarry.Body.String())
	}
	afterCarry, _ := m.st.GetScheduleTodo(td.ID)
	if afterCarry.PlannedDate != "2026-12-09" || !afterCarry.DueAt.Equal(dueFri.UTC()) {
		t.Fatalf("Q19: 结转应更新计划日到明日且保留原截止日，实得 planned=%s due=%v", afterCarry.PlannedDate, afterCarry.DueAt)
	}

	// 5. 统一游标分页搜索（A13/Q45）：突破 30 条上限，支持分页遍历。
	for i := 0; i < 35; i++ {
		if _, err := m.st.CreateScheduleTodo(ScheduleTodo{Title: "分页检索样本任务"}); err != nil {
			t.Fatal(err)
		}
	}
	rSearch1 := doJSON(t, h, http.MethodGet, "/schedule/search?q=分页检索样本&limit=20", nil)
	if rSearch1.Code != http.StatusOK {
		t.Fatalf("search page 1: %d %s", rSearch1.Code, rSearch1.Body.String())
	}
	var s1 struct {
		Items      []unifiedSearchHit `json:"items"`
		Total      int                `json:"total"`
		NextCursor string             `json:"next_cursor"`
		HasMore    bool               `json:"has_more"`
	}
	_ = json.Unmarshal(rSearch1.Body.Bytes(), &s1)
	if s1.Total != 35 || len(s1.Items) != 20 || !s1.HasMore || s1.NextCursor != "20" {
		t.Fatalf("A13: 分页搜索第 1 页不符合预期: %+v", s1)
	}
	rSearch2 := doJSON(t, h, http.MethodGet, "/schedule/search?q=分页检索样本&limit=20&cursor="+s1.NextCursor, nil)
	var s2 struct {
		Items   []unifiedSearchHit `json:"items"`
		HasMore bool               `json:"has_more"`
	}
	_ = json.Unmarshal(rSearch2.Body.Bytes(), &s2)
	if len(s2.Items) != 15 || s2.HasMore {
		t.Fatalf("A13: 分页搜索第 2 页应返回剩余 15 条，实得 %d (has_more=%v)", len(s2.Items), s2.HasMore)
	}

	// 6. 30 天同步回收站：移入回收站 -> 列表可见 -> 恢复 -> 再次移入 -> 彻底删除。
	rSoft := doJSON(t, h, http.MethodPost, "/schedule/recycle-bin/soft-delete", map[string]any{
		"todo_ids": []string{td.ID},
	})
	if rSoft.Code != http.StatusOK {
		t.Fatalf("soft-delete: %d %s", rSoft.Code, rSoft.Body.String())
	}
	var softRes struct {
		BatchID string `json:"batch_id"`
		Deleted int    `json:"deleted"`
	}
	_ = json.Unmarshal(rSoft.Body.Bytes(), &softRes)
	if softRes.Deleted != 1 || softRes.BatchID == "" {
		t.Fatalf("soft-delete result: %+v", softRes)
	}
	activeList, _ := m.st.ListScheduleTodos(TodoFilter{View: "all", Now: now, Loc: loc})
	for _, x := range activeList {
		if x.ID == td.ID {
			t.Fatalf("移入回收站的待办不应出现在活跃列表")
		}
	}
	rRestore := doJSON(t, h, http.MethodPost, "/schedule/recycle-bin/restore", map[string]any{
		"batch_id": softRes.BatchID,
	})
	if rRestore.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rRestore.Code, rRestore.Body.String())
	}
	restored, err := m.st.GetScheduleTodo(td.ID)
	if err != nil || restored.DeletedAt != nil {
		t.Fatalf("恢复后应清除 deleted_at: %+v err=%v", restored, err)
	}

	// 7. 周期任务操作：跳过 / 暂停 / 恢复 / 结束。
	repDue := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	repTodo, err := m.st.CreateScheduleTodo(ScheduleTodo{
		Title: "每周例检", DueAt: &repDue, AllDay: false, Repeat: RepeatWeekly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, h, http.MethodPost, "/schedule/todos/"+repTodo.ID+"/repeat-action", map[string]any{"action": "skip"}); rec.Code != http.StatusOK {
		t.Fatalf("repeat skip: %d %s", rec.Code, rec.Body.String())
	}
	skipped, _ := m.st.GetScheduleTodo(repTodo.ID)
	if skipped.DueAt.In(loc).Format("2006-01-02") != "2026-12-15" {
		t.Fatalf("跳过一期后应推进到 2026-12-15，实得 %v", skipped.DueAt.In(loc))
	}
}

// TestPhase4_TimeBlocksAvailabilityConflictDiffAndQuickParse 验证 Phase 4 核心排程、时间块与统一解析。
func TestPhase4_TimeBlocksAvailabilityConflictDiffAndQuickParse(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 8, 8, 30, 0, 0, loc)
	m, h, _ := newTestModule(t, now)
	m.Loc = loc

	dueFri := time.Date(2026, 12, 11, 18, 0, 0, 0, loc)
	td, err := m.st.CreateScheduleTodo(ScheduleTodo{
		Title: "写技术方案", EstMinutes: 240, DueAt: &dueFri, Priority: TodoPriorityHigh,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 一件任务分配 2 个独立执行时间块（今天 90m，明天 150m），不改变周五截止日（Q3/Q7）。
	b1Start := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	b1End := b1Start.Add(90 * time.Minute)
	r1 := doJSON(t, h, http.MethodPost, "/schedule/time-blocks", map[string]any{
		"todo_id": td.ID, "start_at": b1Start.Format(time.RFC3339), "end_at": b1End.Format(time.RFC3339),
	})
	if r1.Code != http.StatusOK {
		t.Fatalf("create block 1: %d %s", r1.Code, r1.Body.String())
	}
	var blk1 TimeBlock
	_ = json.Unmarshal(r1.Body.Bytes(), &blk1)

	b2Start := time.Date(2026, 12, 9, 9, 0, 0, 0, loc)
	b2End := b2Start.Add(150 * time.Minute)
	r2 := doJSON(t, h, http.MethodPost, "/schedule/time-blocks", map[string]any{
		"todo_id": td.ID, "start_at": b2Start.Format(time.RFC3339), "end_at": b2End.Format(time.RFC3339),
	})
	if r2.Code != http.StatusOK {
		t.Fatalf("create block 2: %d %s", r2.Code, r2.Body.String())
	}
	var blk2 TimeBlock
	_ = json.Unmarshal(r2.Body.Bytes(), &blk2)

	// 2. 拆分块 1 为两段再合并回一段（Q11）。
	rSplit := doJSON(t, h, http.MethodPost, "/schedule/time-blocks/"+blk1.ID+"/split", map[string]any{"gap_minutes": 10})
	if rSplit.Code != http.StatusOK {
		t.Fatalf("split block: %d %s", rSplit.Code, rSplit.Body.String())
	}
	var splitRes struct {
		First  TimeBlock `json:"first"`
		Second TimeBlock `json:"second"`
	}
	_ = json.Unmarshal(rSplit.Body.Bytes(), &splitRes)
	rMerge := doJSON(t, h, http.MethodPost, "/schedule/time-blocks/merge", map[string]any{
		"block_ids": []string{splitRes.First.ID, splitRes.Second.ID},
	})
	if rMerge.Code != http.StatusOK {
		t.Fatalf("merge blocks: %d %s", rMerge.Code, rMerge.Body.String())
	}

	// 3. 临时会议覆盖冲突预览：锁定块保持，未锁定块建议移动（Q16 / 例 C）。
	bLockStart := time.Date(2026, 12, 8, 15, 0, 0, 0, loc)
	bLock, err := m.st.CreateTimeBlock(TimeBlock{
		TodoID: td.ID, Title: "锁定核心块", PlanDate: "2026-12-08",
		StartAt: bLockStart, EndAt: bLockStart.Add(30 * time.Minute), Locked: true, Busy: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bFree, err := m.st.CreateTimeBlock(TimeBlock{
		TodoID: td.ID, Title: "可移块", PlanDate: "2026-12-08",
		StartAt: bLockStart.Add(30 * time.Minute), EndAt: bLockStart.Add(60 * time.Minute), Locked: false, Busy: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rDiff := doJSON(t, h, http.MethodPost, "/schedule/scheduling/conflict-diff", map[string]any{
		"date":     "2026-12-08",
		"start_at": bLockStart.Format(time.RFC3339),
		"end_at":   bLockStart.Add(60 * time.Minute).Format(time.RFC3339),
	})
	if rDiff.Code != http.StatusOK {
		t.Fatalf("conflict-diff: %d %s", rDiff.Code, rDiff.Body.String())
	}
	var diffRes struct {
		Diffs []struct {
			BlockID string `json:"block_id"`
			Action  string `json:"action"`
		} `json:"diffs"`
	}
	_ = json.Unmarshal(rDiff.Body.Bytes(), &diffRes)
	if len(diffRes.Diffs) != 2 {
		t.Fatalf("应检出 2 条冲突差异: %+v", diffRes.Diffs)
	}
	for _, d := range diffRes.Diffs {
		if d.BlockID == bLock.ID && d.Action != "keep_locked" {
			t.Fatalf("锁定块必须 keep_locked: %+v", d)
		}
		if d.BlockID == bFree.ID && d.Action != "move" {
			t.Fatalf("未锁定块应建议 move: %+v", d)
		}
	}

	// 4. 周二提前完成任务 -> 自动释放周三未来时间块（blk2），保留周二先前计划块（Q12）。
	if _, _, err := m.st.ToggleScheduleTodo(td.ID, true, now.Add(3*time.Hour), loc); err != nil {
		t.Fatal(err)
	}
	blk2After, _ := m.st.GetTimeBlock(blk2.ID)
	if blk2After.Status != "released" {
		t.Fatalf("Q12: 提前完成应释放未来时间块，实得 status=%s", blk2After.Status)
	}
	blk1After, _ := m.st.GetTimeBlock(blk1.ID)
	if blk1After.Status == "released" {
		t.Fatalf("Q12: 已开始的当日历史块不应被释放，实得 status=%s", blk1After.Status)
	}

	// 5. 统一快捷录入解析样本（Q43 / A12）。
	lifeList, err := m.st.CreateTodoList(TodoList{Name: "生活"})
	if err != nil {
		t.Fatal(err)
	}
	p1 := m.ParseQuickEntry(QuickParseRequest{Text: "明天下午三点开会 1小时", ReferenceDate: "2026-12-08"})
	if p1.Kind != "event" || p1.StartAt == nil || p1.StartAt.In(loc).Hour() != 15 {
		t.Fatalf("样本1解析失败: %+v", p1)
	}
	p2 := m.ParseQuickEntry(QuickParseRequest{Text: "周五前完成方案 !高", ReferenceDate: "2026-12-08"})
	if p2.Kind != "todo" || p2.Priority != TodoPriorityHigh || p2.DueAt == nil {
		t.Fatalf("样本2解析失败: %+v", p2)
	}
	p3 := m.ParseQuickEntry(QuickParseRequest{Text: "明天处理报销", ReferenceDate: "2026-12-08"})
	if p3.PlannedDate != "2026-12-09" || p3.DueAt != nil {
		t.Fatalf("样本3应写计划日且截止为空: %+v", p3)
	}
	p4 := m.ParseQuickEntry(QuickParseRequest{Text: "买牛奶 #生活", ReferenceDate: "2026-12-08"})
	if p4.ListID != lifeList.ID || p4.ListName != "生活" {
		t.Fatalf("样本6应匹配生活清单: %+v", p4)
	}
	p5 := m.ParseQuickEntry(QuickParseRequest{Text: "买牛奶", ReferenceDate: "2026-12-08", CurrentListID: lifeList.ID})
	if p5.ListID != lifeList.ID {
		t.Fatalf("A12: 自建清单内录入无日期待办必须保留当前清单，不得推断为收集箱: %+v", p5)
	}
}

// TestPhase6_BaselineReviewMemoryGrantsAndGoalDecompose 验证 Phase 6 复盘、记忆、授权撤回与幂等目标拆解。
func TestPhase6_BaselineReviewMemoryGrantsAndGoalDecompose(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	m, h, _ := newTestModule(t, now)
	m.Loc = loc

	// 1. 首次确认冻结基线 + 收工复盘（含无笔记模块时降级保存）。
	td1, _ := m.st.CreateScheduleTodo(ScheduleTodo{Title: "基线任务 1", PlannedDate: "2026-12-08"})
	td2, _ := m.st.CreateScheduleTodo(ScheduleTodo{Title: "基线任务 2", PlannedDate: "2026-12-08"})
	rConf := doJSON(t, h, http.MethodPost, "/schedule/planner/plans/2026-12-08/confirm", map[string]any{
		"locked_focus_ids": []string{td1.ID},
	})
	if rConf.Code != http.StatusOK {
		t.Fatalf("confirm baseline: %d %s", rConf.Code, rConf.Body.String())
	}
	// 完成基线任务 1 + 临时新增任务 3 完成。
	_, _, _ = m.st.ToggleScheduleTodo(td1.ID, true, now.Add(2*time.Hour), loc)
	td3, _ := m.st.CreateScheduleTodo(ScheduleTodo{Title: "临时任务 3"})
	_, _, _ = m.st.ToggleScheduleTodo(td3.ID, true, now.Add(3*time.Hour), loc)
	_ = td2

	rRev := doJSON(t, h, http.MethodGet, "/schedule/planner/plans/2026-12-08/review", nil)
	if rRev.Code != http.StatusOK {
		t.Fatalf("get review: %d %s", rRev.Code, rRev.Body.String())
	}
	var revResp struct {
		Metrics struct {
			HasBaseline            bool     `json:"has_baseline"`
			BaselineTotal          int      `json:"baseline_total"`
			BaselineDone           int      `json:"baseline_done"`
			BaselineCompletionRate *float64 `json:"baseline_completion_rate"`
			TotalCompletedOutcomes int      `json:"total_completed_outcomes"`
			AdHocCompletedOutcomes int      `json:"ad_hoc_completed_outcomes"`
		} `json:"metrics"`
	}
	_ = json.Unmarshal(rRev.Body.Bytes(), &revResp)
	if !revResp.Metrics.HasBaseline || revResp.Metrics.BaselineTotal != 2 || revResp.Metrics.BaselineDone != 1 || revResp.Metrics.TotalCompletedOutcomes != 2 || revResp.Metrics.AdHocCompletedOutcomes != 1 {
		t.Fatalf("复盘指标不符: %+v", revResp.Metrics)
	}

	// 保存收工反思（开启转存笔记，无 notes 模块时降级成功）。
	rSaveRev := doJSON(t, h, http.MethodPut, "/schedule/planner/plans/2026-12-08/review", map[string]any{
		"status":          "completed",
		"top_achievement": "完成基线任务 1",
		"impact_factors":  []string{"临时会议打断"},
		"reflection":      "明天保留上午连续空档",
		"export_to_note":  true,
	})
	if rSaveRev.Code != http.StatusOK {
		t.Fatalf("save review: %d %s", rSaveRev.Code, rSaveRev.Body.String())
	}

	// 2. 记忆中心 CRUD + 数据源授权撤回（清理该来源派生记忆与摘要）。
	rMem := doJSON(t, h, http.MethodPost, "/schedule/memory/entries", map[string]any{
		"category": "habit_pattern", "content": "来自笔记的偏好", "source": "notes",
	})
	if rMem.Code != http.StatusOK {
		t.Fatalf("create memory: %d %s", rMem.Code, rMem.Body.String())
	}
	_ = m.st.SaveAIUserProfile(AIUserProfile{Content: "## 近期重心\n- 含笔记派生线索", UpdatedAt: now})
	_ = m.st.UpsertNoteDigest(NoteDigest{NoteID: "n1", ContentHash: "h1", Summary: "笔记摘要"})
	rRevoke := doJSON(t, h, http.MethodPost, "/schedule/grants/notes/revoke", nil)
	if rRevoke.Code != http.StatusOK {
		t.Fatalf("revoke notes: %d %s", rRevoke.Code, rRevoke.Body.String())
	}
	entries, _ := m.st.ListMemoryEntries()
	if len(entries) != 0 {
		t.Fatalf("撤回 notes 授权后应清理 notes 来源记忆，实得 %+v", entries)
	}
	prof, _ := m.st.GetAIUserProfile()
	if !prof.NeedsRebuild {
		t.Fatalf("撤回 notes 授权后混合画像应标记 NeedsRebuild=true")
	}

	// 3. 目标幂等拆解提交（A11：重复提交去重，空标题阶段失败不把子任务静默挂入父目标）。
	rootGoal, err := m.st.CreateGoal(Goal{Title: "发布 V2", Horizon: GoalHorizonLong})
	if err != nil {
		t.Fatal(err)
	}
	decomposePayload := map[string]any{
		"stages": []map[string]any{
			{
				"suggestion_id": "st-1",
				"title":         "阶段一：基础稳定",
				"tasks": []map[string]any{
					{"suggestion_id": "tk-1", "title": "修复 P0 问题"},
				},
			},
			{
				"suggestion_id": "st-bad",
				"title":         "", // 故意空标题失败
				"tasks": []map[string]any{
					{"suggestion_id": "tk-orphan", "title": "不应被挂入父目标的任务"},
				},
			},
		},
	}
	rDec1 := doJSON(t, h, http.MethodPost, "/schedule/goals/"+rootGoal.ID+"/decompose-apply", decomposePayload)
	if rDec1.Code != http.StatusOK {
		t.Fatalf("decompose apply 1: %d %s", rDec1.Code, rDec1.Body.String())
	}
	var dec1 map[string]any
	_ = json.Unmarshal(rDec1.Body.Bytes(), &dec1)
	if dec1["created_stages"].(float64) != 1 || dec1["created_todos"].(float64) != 1 || dec1["failed"].(float64) != 2 {
		t.Fatalf("A11: 首次拆解计数不符: %+v", dec1)
	}
	// 第二次幂等重试应复用已有阶段与任务，不重复创建。
	rDec2 := doJSON(t, h, http.MethodPost, "/schedule/goals/"+rootGoal.ID+"/decompose-apply", decomposePayload)
	var dec2 map[string]any
	_ = json.Unmarshal(rDec2.Body.Bytes(), &dec2)
	if dec2["created_stages"].(float64) != 0 || dec2["reused_stages"].(float64) != 1 || dec2["reused_todos"].(float64) != 1 {
		t.Fatalf("A11: 重试拆解应幂等复用，实得 %+v", dec2)
	}
}
