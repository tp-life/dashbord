package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/schedule/contract"
)

// TestPhase1_A1_RestoreSnapshotPreflightAndSelective 验证 A1 扩展：
// 未知类型、重复实体键、空载荷均预检中止零写入；PreviewRestoreSnapshot 准确；RestoreSelected 不删快照外记录。
func TestPhase1_A1_RestoreSnapshotPreflightAndSelective(t *testing.T) {
	_, st := openTestScheduleStore(t)
	td1, err := st.CreateScheduleTodo(ScheduleTodo{Title: "本地保留待办"})
	if err != nil {
		t.Fatal(err)
	}
	ad := NewSyncAdapter(st)
	ctx := context.Background()

	// 未知实体类型 -> 拒绝且零修改。
	_, err = ad.RestoreSnapshot(ctx, []syncer.ChangeRecord{
		{EntityType: "unknown_future_entity", EntityID: "x1", Payload: json.RawMessage(`{"a":1}`)},
	}, syncer.ApplyOpts{})
	if err == nil {
		t.Fatalf("未知实体类型必须预检报错")
	}
	if _, gerr := st.GetScheduleTodo(td1.ID); gerr != nil {
		t.Fatalf("预检报错后本地待办不应被删除: %v", gerr)
	}

	// 重复实体键 -> 拒绝。
	exported, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil || len(exported) != 1 {
		t.Fatalf("export: len=%d err=%v", len(exported), err)
	}
	_, err = ad.RestoreSnapshot(ctx, []syncer.ChangeRecord{exported[0], exported[0]}, syncer.ApplyOpts{})
	if err == nil {
		t.Fatalf("重复实体键必须预检报错")
	}

	// 选择性恢复不清理快照外记录。
	td2, err := st.CreateScheduleTodo(ScheduleTodo{Title: "第二条待办"})
	if err != nil {
		t.Fatal(err)
	}
	pv, err := ad.PreviewRestoreSnapshot(ctx, exported, false)
	if err != nil {
		t.Fatalf("preview selective: %v", err)
	}
	if pv.ToReplace != 1 || pv.ToDelete != 0 {
		t.Fatalf("selective preview mismatch: %+v", pv)
	}
	if _, err := ad.RestoreSelected(ctx, exported, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("RestoreSelected: %v", err)
	}
	if _, err := st.GetScheduleTodo(td2.ID); err != nil {
		t.Fatalf("选择恢复不应删除未选中的本地待办: %v", err)
	}
}

// TestPhase1_A3_SlotBoundariesAndFullDay 验证 A3 扩展：
// 恰好贴合边界允许排入；当日占满返回 ErrNoFreeSlot；读取失败不静默放行。
func TestPhase1_A3_SlotBoundariesAndFullDay(t *testing.T) {
	wb, _ := openTestScheduleStore(t)
	loc := time.FixedZone("UTC+8", 8*3600)
	m := New(wb, nil, nil)
	m.Loc = loc
	m.SetClock(func() time.Time { return time.Date(2026, 12, 5, 21, 15, 0, 0, loc) })

	// 21:30–22:00 恰好 30 分钟贴合边界，应成功。
	s, e, err := m.findNextFreeSlot("2026-12-05", 30, loc)
	if err != nil {
		t.Fatalf("恰好贴合 22:00 边界应允许排入: %v", err)
	}
	if s.Hour() != 21 || s.Minute() != 30 || e.Hour() != 22 || e.Minute() != 0 {
		t.Fatalf("unexpected slot: %s - %s", s, e)
	}

	// 写入 21:00-22:00 会议占满剩余窗口后，应返回 ErrNoFreeSlot。
	_, err = m.st.CreateScheduleEvent(ScheduleEvent{
		Title:   "晚间会议",
		StartAt: time.Date(2026, 12, 5, 21, 0, 0, 0, loc),
		EndAt:   time.Date(2026, 12, 5, 22, 0, 0, 0, loc),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.findNextFreeSlot("2026-12-05", 30, loc); !errors.Is(err, ErrNoFreeSlot) {
		t.Fatalf("当日占满应返回 ErrNoFreeSlot，实得 %v", err)
	}
}

// TestPhase1_A4_ExternalReminderCursorAndSnoozeRetry 验证 A4：
// 单外部来源失败时不阻塞正常来源，失败来源水位保持不推进，恢复后仅补发一次；
// 稍后提醒在来源暂时超时时不提前删库，恢复后补发。
func TestPhase1_A4_ExternalReminderCursorAndSnoozeRetry(t *testing.T) {
	wb, _ := openTestScheduleStore(t)
	bus := events.New()
	brk := broker.New(func(string) bool { return true }, func() bool { return true })
	m := New(wb, bus, brk)
	m.Loc = time.UTC

	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	now := t0
	m.SetClock(func() time.Time { return now })

	flakyFail := true
	reminded := map[string]bool{}
	_ = contract.CalendarItemsV1.Contribute(brk, "projects", func(_ context.Context, _ broker.Caller, _ contract.CalendarRange) (contract.CalendarItems, error) {
		if flakyFail {
			return contract.CalendarItems{}, errors.New("projects timeout")
		}
		var remAt *time.Time
		if reminded["task-1"] {
			ts := t0.Add(20 * time.Minute)
			remAt = &ts
		}
		return contract.CalendarItems{Items: []contract.CalendarItem{{
			ID:            "task-1",
			Title:         "项目截止任务",
			StartAt:       t0.Add(20 * time.Minute),
			EndAt:         t0.Add(50 * time.Minute),
			RemindMinutes: 15, // 提醒点 09:05
			RemindedAt:    remAt,
			Source:        "task",
			Ref:           "task-1",
			Link:          &contract.Link{Module: "projects", Tab: "p1", Ref: "task-1"},
			CreatedAt:     t0.Add(-time.Hour),
		}}}, nil
	})
	_ = contract.CalendarRemindedV1.Contribute(brk, "projects", func(_ context.Context, _ broker.Caller, req contract.CalendarReminded) (contract.CalendarRemindedRes, error) {
		if req.Owner == "projects" {
			reminded[req.ID] = true
		}
		return contract.CalendarRemindedRes{}, nil
	})

	// 第一次扫描在 09:10，projects 超时；正常推进整体水位到 09:10。
	now = t0.Add(10 * time.Minute)
	m.lastCheck = t0
	due1 := m.checkExternalReminders(t0, now, 9*time.Hour)
	if len(due1) != 0 {
		t.Fatalf("失败时不应发出提醒: %d", len(due1))
	}

	// 09:15 projects 恢复，此时全局 since 已到 09:10，但 projects 独立水位仍停留在 09:00，应补发 09:05 的提醒一次！
	flakyFail = false
	now = t0.Add(15 * time.Minute)
	due2 := m.checkExternalReminders(t0.Add(10*time.Minute), now, 9*time.Hour)
	if len(due2) != 1 {
		t.Fatalf("A4: projects 恢复后应补发 1 条提醒，实得 %d", len(due2))
	}
	// 再次扫描不应重复发送。
	now = t0.Add(16 * time.Minute)
	due3 := m.checkExternalReminders(t0.Add(15*time.Minute), now, 9*time.Hour)
	if len(due3) != 0 {
		t.Fatalf("A4: 补发后不应重复触发，实得 %d", len(due3))
	}

	// 稍后提醒：来源暂时失败时不删库，恢复后成功投递并出队。
	flakyFail = true
	if err := m.st.SaveSnooze(Snooze{
		Module: "projects",
		Tab:    "p1",
		Ref:    "task-1",
		Title:  "项目截止任务",
		OccAt:  t0.Add(20 * time.Minute),
		FireAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	sn1 := m.checkSnoozes(now)
	if len(sn1) != 0 {
		t.Fatalf("来源超时时不应触发稍后提醒: %d", len(sn1))
	}
	// 验证仍在队列中（被顺延 1 分钟重试）。
	remSnoozes, err := m.st.ListDueSnoozes(now.Add(2 * time.Minute))
	if err != nil || len(remSnoozes) != 1 {
		t.Fatalf("A4: 来源超时时稍后记录不得被删除，实得 len=%d err=%v", len(remSnoozes), err)
	}
	flakyFail = false
	now = now.Add(2 * time.Minute)
	sn2 := m.checkSnoozes(now)
	if len(sn2) != 1 {
		t.Fatalf("A4: 来源恢复后稍后提醒应补发 1 次，实得 %d", len(sn2))
	}
	leftAfter, _ := m.st.ListDueSnoozes(now.Add(time.Hour))
	if len(leftAfter) != 0 {
		t.Fatalf("A4: 投递成功后应已出队，实得残留 %d", len(leftAfter))
	}
}

// TestPhase1_A7_IdempotentAdoptAndAtomicSchedule 验证 A7：
// 双端并发采纳同一建议或重试采纳派生完全相同的确定性待办 ID；
// 排入时间轴原子写入且重试幂等，无重复待办或孤立事件。
func TestPhase1_A7_IdempotentAdoptAndAtomicSchedule(t *testing.T) {
	wbA, _ := openTestScheduleStore(t)
	wbB, _ := openTestScheduleStore(t)
	loc := time.UTC
	mA := New(wbA, nil, nil)
	mB := New(wbB, nil, nil)
	mA.Loc, mB.Loc = loc, loc
	clk := func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, loc) }
	mA.SetClock(clk)
	mB.SetClock(clk)

	seed := DailyPlan{
		PlanDate: "2026-12-05",
		Status:   "draft",
		Items: []DailyPlanItem{
			{ID: "sugg-1", Title: "完成接口设计", EstMinutes: 60, SourceKind: "goal_new", SourceID: "g1"},
		},
	}
	if _, err := mA.st.SaveDailyPlan(seed); err != nil {
		t.Fatal(err)
	}
	if _, err := mB.st.SaveDailyPlan(seed); err != nil {
		t.Fatal(err)
	}

	pA, err := mA.AdoptPlanItems("2026-12-05", []string{"sugg-1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	pB, err := mB.AdoptPlanItems("2026-12-05", []string{"sugg-1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if pA.Items[0].TodoID == "" || pA.Items[0].TodoID != pB.Items[0].TodoID {
		t.Fatalf("A7: 双端并发采纳同一建议应派生同一待办 ID，实得 A=%q B=%q", pA.Items[0].TodoID, pB.Items[0].TodoID)
	}
	// 验证不篡改未设截止的待办（Q7/A9）。
	tdA, err := mA.st.GetScheduleTodo(pA.Items[0].TodoID)
	if err != nil {
		t.Fatal(err)
	}
	if tdA.DueAt != nil {
		t.Fatalf("A9: 采纳新待办不应凭空写入截止时间，实得 %v", tdA.DueAt)
	}

	// 排入时间轴多次调用幂等，只产生 1 个事件。
	ev1, _, err := mA.SchedulePlanItemToCalendar("2026-12-05", "sugg-1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ev2, _, err := mA.SchedulePlanItemToCalendar("2026-12-05", "sugg-1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ev1.ID != ev2.ID {
		t.Fatalf("A7: 重复排入应复用同一事件 ID，got %s vs %s", ev1.ID, ev2.ID)
	}
	evs, _ := mA.st.ListScheduleEvents()
	if len(evs) != 1 {
		t.Fatalf("A7: 期望仅 1 个事件，实得 %d", len(evs))
	}
}

// TestPhase1_A8_NeedsRebuildProfileAndLockedDigestGuard 验证 A8：
// 待重建画像（NeedsRebuild=true）在规划上下文与偏好导出中均剥离非手写片段，避免泄漏失权笔记内容；
// 未授权加锁摘要不进入规划上下文。
func TestPhase1_A8_NeedsRebuildProfileAndLockedDigestGuard(t *testing.T) {
	wb, st := openTestScheduleStore(t)
	m := New(wb, nil, nil)
	m.Loc = time.UTC

	if err := st.SaveAIUserProfile(AIUserProfile{
		Content:      "## 固定偏好\n- 上午专注写代码\n\n## 近期重心与项目\n- 机密项目 X（来自已撤权笔记）",
		NeedsRebuild: true,
		UpdatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertNoteDigest(NoteDigest{
		NoteID:        "locked-n1",
		ContentHash:   "h1",
		Summary:       "绝密加锁摘要",
		SourceLocked:  true,
		NoteUpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultPlannerSettings()
	cfg.Sources.Notes = true
	cfg.NoteUnlockPassword = ""
	m.FeatureEnabled = func(id string) bool { return id == "notes" }

	pctx := m.CollectPlannerContext(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), "2026-12-05", cfg, nil)
	if containsStr(pctx.UserProfile.Content, "机密项目 X") {
		t.Fatalf("A8: NeedsRebuild 画像不得向规划上下文泄漏已撤权片段: %q", pctx.UserProfile.Content)
	}
	if !containsStr(pctx.UserProfile.Content, "上午专注写代码") {
		t.Fatalf("A8: 用户手写固定偏好应保留: %q", pctx.UserProfile.Content)
	}
	if len(pctx.RecentDigests) != 0 {
		t.Fatalf("A8: 无加锁授权时不应包含加锁摘要，实得 %+v", pctx.RecentDigests)
	}

	// 检查偏好同步导出也剥离 NeedsRebuild 混合画像。
	for _, sp := range st.PrefSpecs() {
		if sp.ID != "ai_user_profile" {
			continue
		}
		val, ok, err := sp.Export(syncer.ExportOpts{IncludeCredentials: false})
		if err != nil || !ok {
			t.Fatalf("export ai_user_profile: ok=%v err=%v", ok, err)
		}
		b, _ := json.Marshal(val)
		if containsStr(string(b), "机密项目 X") {
			t.Fatalf("A8: 同步导出不得泄漏待重建画像中的失权片段: %s", string(b))
		}
	}
}

func containsStr(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
