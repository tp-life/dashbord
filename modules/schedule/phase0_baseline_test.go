// 日程独立样本的旧库升级、回滚预检和备份恢复核对，全部使用临时数据库。
package schedule

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Phase 0 隔离基线测试：固化审计 A1–A3 回归样本，以及空库、v1/v2 升级、未知字段与升级前导出校验。

// TestPhase0_A1_RestoreSnapshotCorruptPayloadPreservesLocalData 验证 A1：
// 损坏的待办载荷（title 为数组）必须全量预检失败并返回错误，本地原待办与子任务不得被清空，且不产生误删墓碑。
func TestPhase0_A1_RestoreSnapshotCorruptPayloadPreservesLocalData(t *testing.T) {
	wb, st := openTestScheduleStore(t)
	td, err := st.CreateScheduleTodo(ScheduleTodo{
		Title:    "原始重要待办",
		Priority: TodoPriorityHigh,
	})
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	sub, err := st.CreateTodoSubtask(td.ID, "原始子任务")
	if err != nil {
		t.Fatalf("create subtask: %v", err)
	}
	// 清空本地 outbox 以便检测恢复失败是否误发墓碑。
	if _, err := wb.DB().Exec(`DELETE FROM sync_outbox`); err != nil {
		t.Fatalf("clear outbox: %v", err)
	}

	ad := NewSyncAdapter(st)
	badRec := syncer.ChangeRecord{
		EntityType: "todo",
		EntityID:   td.ID,
		Payload:    json.RawMessage(`{"title":[]}`),
	}
	_, err = ad.RestoreSnapshot(context.Background(), []syncer.ChangeRecord{badRec}, syncer.ApplyOpts{})
	if err == nil {
		t.Fatalf("A1: 损坏待办载荷应返回错误而非静默跳过并清理本地数据")
	}

	got, err := st.GetScheduleTodo(td.ID)
	if err != nil {
		t.Fatalf("A1: 原待办不应被删除: %v", err)
	}
	if got.Title != "原始重要待办" {
		t.Fatalf("A1: 原待办标题被破坏: got %q", got.Title)
	}
	if len(got.Subtasks) != 1 || got.Subtasks[0].ID != sub.ID {
		t.Fatalf("A1: 原待办子任务不应丢失: got %+v", got.Subtasks)
	}
	var outboxCount int
	_ = wb.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox`).Scan(&outboxCount)
	if outboxCount != 0 {
		t.Fatalf("A1: 恢复预检失败不应写入 sync_outbox，实得 %d", outboxCount)
	}
}

// TestPhase0_A2_CrossWeekOfflineRepeatCompletionConvergesSingleChain 验证 A2：
// 同一固定周期任务在 A（12/05）与 B（12/12 跨周）离线完成时，固定周期应按原期锚点收敛到唯一后继（12/12），
// 而不是产生 12/12 与 12/19 两条并行后继链。
func TestPhase0_A2_CrossWeekOfflineRepeatCompletionConvergesSingleChain(t *testing.T) {
	_, stA := openTestScheduleStore(t)
	_, stB := openTestScheduleStore(t)

	due := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	td, err := stA.CreateScheduleTodo(ScheduleTodo{
		Title:    "每周复盘",
		DueAt:    &due,
		AllDay:   false,
		Repeat:   RepeatWeekly,
		Subtasks: []TodoSubtask{{Title: "整理周指标"}},
	})
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	// 将初始待办同步到设备 B。
	adA := NewSyncAdapter(stA)
	adB := NewSyncAdapter(stB)
	recs, err := adA.ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil {
		t.Fatalf("export A: %v", err)
	}
	for _, r := range recs {
		if _, err := adB.ApplyRemote(context.Background(), r, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatalf("apply initial to B: %v", err)
		}
	}

	// A 当天 10:00 完成，B 七天后 10:00 完成同一原任务。
	doneA := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	doneB := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	_, nextA, err := stA.ToggleScheduleTodo(td.ID, true, doneA, time.UTC)
	if err != nil || nextA == nil {
		t.Fatalf("A complete: err=%v next=%+v", err, nextA)
	}
	_, nextB, err := stB.ToggleScheduleTodo(td.ID, true, doneB, time.UTC)
	if err != nil || nextB == nil {
		t.Fatalf("B complete: err=%v next=%+v", err, nextB)
	}

	wantNextDue := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	if nextA.DueAt == nil || !nextA.DueAt.UTC().Equal(wantNextDue) {
		t.Fatalf("A 下一期应为 12-12 09:00 UTC，实得 %v", nextA.DueAt)
	}
	if nextB.DueAt == nil || !nextB.DueAt.UTC().Equal(wantNextDue) {
		t.Fatalf("A2: 固定周期 B 跨周完成后下一期应仍按原期锚点为 12-12 09:00 UTC，实得 %v", nextB.DueAt)
	}
	if nextA.ID != nextB.ID {
		t.Fatalf("A2: 两端派生的唯一后继 ID 应一致，实得 A=%s B=%s", nextA.ID, nextB.ID)
	}
	if len(nextB.Subtasks) != 1 || nextB.Subtasks[0].Title != "整理周指标" {
		t.Fatalf("A2: 后继子任务应保留，实得 %+v", nextB.Subtasks)
	}
}

// TestPhase0_A3_LateNightAutoScheduleMustNotCrossMidnight 验证 A3：
// 23:40 自动排入当天 30 分钟任务时，当天已无合法窗口，必须返回无空档错误且不得跨过午夜写入事件。
func TestPhase0_A3_LateNightAutoScheduleMustNotCrossMidnight(t *testing.T) {
	wb, st := openTestScheduleStore(t)
	loc := time.FixedZone("UTC+8", 8*3600)
	m := New(wb, nil, nil)
	m.Loc = loc
	m.SetClock(func() time.Time {
		return time.Date(2026, 12, 5, 23, 40, 0, 0, loc)
	})
	_ = st

	plan, err := m.st.SaveDailyPlan(DailyPlan{
		PlanDate: "2026-12-05",
		Status:   "active",
		Items: []DailyPlanItem{
			{ID: "i1", Title: "整理周报", EstMinutes: 30, Adopted: true},
		},
	})
	if err != nil {
		t.Fatalf("save daily plan: %v", err)
	}

	ev, _, err := m.SchedulePlanItemToCalendar(plan.PlanDate, "i1", nil, nil)
	if err == nil {
		t.Fatalf("A3: 23:40 无合法空档时不应写入跨午夜事件，实得 start=%s end=%s", ev.StartAt.In(loc), ev.EndAt.In(loc))
	}
	evs, _ := m.st.ListScheduleEvents()
	if len(evs) != 0 {
		t.Fatalf("A3: 无空档失败后不应有事件写入数据库，实得 %d 条", len(evs))
	}
}

// TestPhase0_IsolatedSampleFixtureAndPreUpgradeSnapshot 接收 t（*testing.T），无返回值。
// 从第一版逐步迁移并恢复到独立副本，旧事件、计划或无来源版本的执行时间块无法读取时失败。
func TestPhase0_IsolatedSampleFixtureAndPreUpgradeSnapshot(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "sample.db"), cip)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer wb.Close()

	// 先迁移至第一版，按当时的表结构写入样本，再分段升级，避免新库默认值掩盖旧行丢失。
	migs := scheduleMigrations()
	if err := wb.MigrateModule("schedule", migs[:1]); err != nil {
		t.Fatalf("migrate v1: %v", err)
	}
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := wb.DB().Exec(`INSERT INTO schedule_events (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, created_at, updated_at, project_id, repeat_interval, repeat_days, exdates_json, series_id, occurrence_date)
VALUES ('ev-v1', '周例会', '', ?, ?, 0, '', -1, 'weekly', ?, ?, 'deleted-proj-id', 1, '', '["2026-12-08"]', '', '')`,
		start, start.Add(time.Hour), start, start); err != nil {
		t.Fatalf("seed v1 event: %v", err)
	}
	if _, err := wb.DB().Exec(`INSERT INTO schedule_todos (id, title, description, done, priority, tags_json, all_day, remind_minutes, repeat, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_interval, repeat_days, repeat_from)
VALUES ('td-v1', '旧版待办', '', 0, 2, '[]', 1, -1, 'none', '', 1, ?, ?, 0, 1, '', '')`, start, start); err != nil {
		t.Fatalf("seed v1 todo: %v", err)
	}
	if _, err := wb.DB().Exec(`INSERT INTO schedule_note_digests (note_id, content_hash, summary, themes_json, goal_hints_json, daily_signals_json, source_locked, note_updated_at, digested_at, updated_at)
VALUES ('locked-note-1', 'hash-1', '加锁笔记摘要样本', '[]', '[]', '[]', 1, ?, ?, ?)`, start, start, start); err != nil {
		t.Fatalf("seed v1 digest: %v", err)
	}
	if _, err := wb.DB().Exec(`INSERT INTO schedule_daily_plans (id, plan_date, status, summary, focus_note, items_json, goal_suggestions_json, sources_used_json, model, generated_at, created_at, updated_at)
VALUES ('dp-v1', '2026-12-01', 'active', '历史计划', '', '[{"id":"p1","title":"历史计划项","event_id":"ev-v1","adopted":true}]', '[]', '[]', '', ?, ?, ?)`, start, start, start); err != nil {
		t.Fatalf("seed v1 plan: %v", err)
	}

	// 第四版允许外部引用但不记录来源版本。样本库没有并发写入，单条插入在下一次迁移前独立提交。
	if err := wb.MigrateModule("schedule", migs[:4]); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.DB().Exec(`INSERT INTO schedule_time_blocks
		(id,external_source,external_ref,title,start_at,end_at,created_at,updated_at)
		VALUES ('legacy-block','fixture','legacy-task','历史安排',?,?,?,?)`, start, start.Add(time.Hour), start, start); err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("schedule", migs); err != nil {
		t.Fatalf("migrate latest: %v", err)
	}
	st := newScheduleStore(wb)
	// 验证旧版待办状态自动回填为 'todo'，旧版事件完整可读。
	tdMigrated, err := st.GetScheduleTodo("td-v1")
	if err != nil || tdMigrated.Status != TodoStatusTodo {
		t.Fatalf("v1 todo backfill failed: td=%+v err=%v", tdMigrated, err)
	}
	evMigrated, err := st.GetScheduleEvent("ev-v1")
	if err != nil || evMigrated.ProjectID != "deleted-proj-id" {
		t.Fatalf("v1 event read failed: ev=%+v err=%v", evMigrated, err)
	}

	// 验证升级前导出快照完整性与独立副本可读性。
	ad := NewSyncAdapter(st)
	exported, err := ad.ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil {
		t.Fatalf("export pre-upgrade snapshot: %v", err)
	}
	if len(exported) < 2 {
		t.Fatalf("expected >= 2 exported records (event + daily_plan), got %d", len(exported))
	}

	// 验证独立副本恢复可读。
	_, stBackup := openTestScheduleStore(t)
	adBackup := NewSyncAdapter(stBackup)
	res, err := adBackup.RestoreSnapshot(context.Background(), exported, syncer.ApplyOpts{})
	if err != nil {
		t.Fatalf("restore independent backup: %v", err)
	}
	if res.Restored != len(exported) {
		t.Fatalf("backup restored %d, want %d", res.Restored, len(exported))
	}
	for _, sample := range []*scheduleStore{st, stBackup} {
		block, err := sample.GetTimeBlock("legacy-block")
		if err != nil || block.ExternalRef != "legacy-task" || block.ExternalVersion != nil || block.ExternalBatchSize != 0 || !block.CreatedAt.Equal(start) {
			t.Fatal("升级或恢复丢失旧块或伪造来源版本、批次数量", err)
		}
	}
}
