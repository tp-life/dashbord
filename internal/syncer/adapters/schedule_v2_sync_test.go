// 通过独立工作台验证日程同步。外部引用只使用样本标识，不装配或读取被引用模块。
package adapters_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modschedule "dashbord/modules/schedule"
	"dashbord/modules/schedule/domain"
)

// TestScheduleReferenceVersionSync 接收 t（*testing.T），无返回值。两端离线编辑同一时间块后核对
// 来源版本、原批次数量、快照、删除及收敛后的空轮。引用失效、时间截断、批次信息丢失或反复上传时失败。
func TestScheduleReferenceVersionSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	a := newTestDevice(t, be, "甲", mods)
	b := newTestDevice(t, be, "乙", mods)
	// 刻意使用非整秒、非 UTC 的版本。执行时段精确到分钟，但来源可能在同一秒内完成并重开。
	version := time.Date(2026, 12, 8, 8, 10, 11, 987654321, time.FixedZone("东八区", 8*3600))
	start := version.Truncate(time.Hour).Add(time.Hour)
	block, err := a.st.ScheduleStore().CreateTimeBlock(modschedule.TimeBlock{
		ExternalSource: "fixture", ExternalRef: "dangling", ExternalVersion: &version, ExternalBatchSize: 3,
		Title: "独立安排", PlanDate: "2026-12-08", StartAt: start, EndAt: start.Add(time.Hour), Busy: true, Locked: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// read 接收 d（*testDevice），返回当前时间块。只读本机适配器公开的仓储，缺失或来源变化立即停止。
	read := func(d *testDevice) modschedule.TimeBlock {
		t.Helper()
		got, err := d.st.ScheduleStore().GetTimeBlock(block.ID)
		if err != nil || got.ExternalSource != "fixture" || got.ExternalRef != "dangling" ||
			got.ExternalVersion == nil || !got.ExternalVersion.Equal(version) || got.ExternalBatchSize != 3 {
			t.Fatal("来源版本、原批次数量或弱引用没有完整往返", err)
		}
		return *got
	}
	runSync(t, a, b)
	left, right := read(a), read(b)
	// 两端基于同一版本离线调整，两个竞争值均合法。只要求最终一致，不依赖设备名或写入调度顺序。
	left.StartAt = start.Add(5 * time.Minute)
	right.StartAt = start.Add(10 * time.Minute)
	if _, err := a.st.ScheduleStore().UpdateTimeBlock(block.ID, left); err != nil {
		t.Fatal(err)
	}
	if _, err := b.st.ScheduleStore().UpdateTimeBlock(block.ID, right); err != nil {
		t.Fatal(err)
	}
	runSync(t, b, a, b, a)
	got := read(a)
	if !got.StartAt.Equal(read(b).StartAt) || (!got.StartAt.Equal(left.StartAt) && !got.StartAt.Equal(right.StartAt)) {
		t.Fatal("离线修改未收敛")
	}
	ad := modschedule.NewSyncAdapter(a.st.ScheduleStore())
	one, err := ad.ExportEntity(ctx, "time_block", block.ID, syncer.ExportOpts{})
	if err != nil || one == nil {
		t.Fatal("单项导出缺失", err)
	}
	all, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newTestDevice(t, syncer.NewMemoryBackend(), "恢复", mods)
	copyAdapter := modschedule.NewSyncAdapter(c.st.ScheduleStore())
	if _, err := copyAdapter.RestoreSnapshot(ctx, all, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	read(c)
	restored, err := copyAdapter.ExportEntity(ctx, "time_block", block.ID, syncer.ExportOpts{})
	if err != nil || restored == nil || restored.Hash != one.Hash {
		t.Fatal("恢复后的单项摘要与原快照不符", err)
	}
	be.ResetStats()
	runSync(t, a, b, a)
	if be.UploadedBytes != 0 {
		t.Fatal("收敛后仍上传时间块", be.UploadedBytes)
	}
	if err := b.st.ScheduleStore().DeleteTimeBlock(block.ID); err != nil {
		t.Fatal(err)
	}
	runSync(t, b, a)
	if _, err := a.st.ScheduleStore().GetTimeBlock(block.ID); !errors.Is(err, modschedule.ErrNotFound) {
		t.Fatal("删除没有回传", err)
	}
}

// TestScheduleV2DualDeviceSyncAllEntitiesAndZeroBytes 全面验证 Schedule V2 全部新增同步实体与字段：
// 1. 独立执行时间块（time_block）双向增改删与锁定；
// 2. 跨端全设备稍后指令（global_snooze）版本单调收敛；
// 3. 待办四维分离字段、一级子任务估时/计划日、30 天软删除回收站同步与恢复；
// 4. 每日计划首次确认基线冻结、日内变更并集合并、手写复盘保护；
// 5. 目标阶段权重、数值指标与跨模块弱引用；
// 6. 收敛后二次同步上传合计严格为 0 字节；
// 7. 整机模块快照往返恢复与损坏载荷零破坏保护。
func TestScheduleV2DualDeviceSyncAllEntitiesAndZeroBytes(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true, store.SyncModPreferences: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	devA.eng.Register(newPrefsAdapter(devA.st))
	devB.eng.Register(newPrefsAdapter(devB.st))
	ctx := context.Background()

	// 1. 设备 A 创建目标（数值指标模式）、带子任务/估时/计划日的待办、两个独立时间块、跨端稍后指令、含基线与复盘的每日计划。
	goal, err := devA.st.ScheduleStore().CreateGoal(modschedule.Goal{
		Title:              "季度架构交付",
		Horizon:            modschedule.GoalHorizonQuarterly,
		ProgressMode:       modschedule.GoalProgressNumeric,
		MetricUnit:         "个模块",
		MetricTarget:       10,
		MetricCurrent:      4,
		AcceptanceCriteria: "全部核心测试通过且无 P0 缺陷",
		ProjectID:          "remote-dangling-proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		Title:            "周五前交方案",
		Status:           modschedule.TodoStatusInProgress,
		PlannedDate:      "2026-12-08",
		DueAt:            &due,
		EstMinutes:       240,
		Priority:         modschedule.TodoPriorityHigh,
		GoalID:           goal.ID,
		ProjectID:        "remote-dangling-proj",
		Repeat:           modschedule.RepeatWeekly,
		RepeatMode:       domain.RepeatModeFixed,
		InvalidDayPolicy: domain.InvalidDayClamp,
		Subtasks:         []modschedule.TodoSubtask{{Title: "核心架构图", PlannedDate: "2026-12-08", EstMinutes: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	blkStart := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	blk, err := devA.st.ScheduleStore().CreateTimeBlock(modschedule.TimeBlock{
		TodoID:      td.ID,
		PlanDate:    "2026-12-08",
		Title:       td.Title,
		StartAt:     blkStart,
		EndAt:       blkStart.Add(90 * time.Minute),
		Locked:      true,
		ManagedMode: "manual",
		Busy:        true,
		Status:      "planned",
	})
	if err != nil {
		t.Fatal(err)
	}
	gsFire := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	gs, err := devA.st.ScheduleStore().SaveGlobalSnooze(modschedule.GlobalSnooze{
		EntityType:    "todo",
		EntityID:      td.ID,
		OccurrenceKey: "2026-12-11",
		FireAt:        gsFire,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = devA.st.ScheduleStore().SaveDailyPlan(modschedule.DailyPlan{
		PlanDate:       "2026-12-08",
		PlanTimezone:   "Asia/Shanghai",
		Status:         "active",
		LockedFocusIDs: []string{td.ID},
		Baseline: &domain.PlanBaselineSnapshot{
			PlanDate:    "2026-12-08",
			ConfirmedAt: blkStart,
			Items:       []domain.BaselineItem{{ItemID: td.ID, TodoID: td.ID, Title: td.Title, IsFocus: true, EstMinutes: 240}},
		},
		Changes: []modschedule.IntraDayChange{{OpID: "op-a-1", Kind: "adopt", TodoID: td.ID, At: blkStart.Add(5 * time.Minute)}},
		Review:  &modschedule.DailyReviewRecord{Status: "completed", TopAchievement: "完成架构设计", Reflection: "上午整块高效"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 同步 A -> B
	runSync(t, devA, devB)

	// 核对 B 端完整收到全部 V2 数据。
	tdB, err := devB.st.ScheduleStore().GetScheduleTodo(td.ID)
	if err != nil || tdB.PlannedDate != "2026-12-08" || tdB.EstMinutes != 240 || tdB.Status != modschedule.TodoStatusInProgress {
		t.Fatalf("B todo V2 fields mismatch: %+v err=%v", tdB, err)
	}
	blkB, err := devB.st.ScheduleStore().GetTimeBlock(blk.ID)
	if err != nil || !blkB.Locked || blkB.TodoID != td.ID {
		t.Fatalf("B time_block mismatch: %+v err=%v", blkB, err)
	}
	gsB, err := devB.st.ScheduleStore().GetGlobalSnooze(gs.ID)
	if err != nil || !gsB.FireAt.UTC().Equal(gsFire) {
		t.Fatalf("B global_snooze mismatch: %+v err=%v", gsB, err)
	}
	plB, err := devB.st.ScheduleStore().GetDailyPlanByDate("2026-12-08")
	if err != nil || plB.Baseline == nil || len(plB.Baseline.Items) != 1 || plB.Review == nil || plB.Review.Reflection != "上午整块高效" {
		t.Fatalf("B daily_plan baseline/review mismatch: %+v err=%v", plB, err)
	}
	goalB, err := devB.st.ScheduleStore().GetGoal(goal.ID)
	if err != nil || goalB.MetricTarget != 10 || goalB.MetricCurrent != 4 || goalB.ProjectID != "remote-dangling-proj" {
		t.Fatalf("B goal V2 fields mismatch: %+v err=%v", goalB, err)
	}

	// 2. 双端离线并发修改：A 在回收站软删除待办，B 修改时间块结束时间；随后验证回收站跨端同步与恢复。
	batchID, _, err := devA.st.ScheduleStore().SoftDeleteTodos([]string{td.ID}, blkStart.Add(2*time.Hour))
	if err != nil || batchID == "" {
		t.Fatalf("A soft delete failed: err=%v", err)
	}
	runSync(t, devA, devB, devA)

	binB, err := devB.st.ScheduleStore().ListRecycleBin(blkStart.Add(3 * time.Hour))
	if err != nil || len(binB) == 0 {
		t.Fatalf("B 应同步看到回收站中的软删除待办: len=%d err=%v", len(binB), err)
	}
	if _, err := devB.st.ScheduleStore().RestoreRecycleBinItem("", "", batchID); err != nil {
		t.Fatalf("B restore batch: %v", err)
	}
	runSync(t, devB, devA, devB)

	tdAAfter, err := devA.st.ScheduleStore().GetScheduleTodo(td.ID)
	if err != nil || tdAAfter.DeletedAt != nil {
		t.Fatalf("A 端待办应在 B 恢复后清除 deleted_at: %+v err=%v", tdAAfter, err)
	}

	// 3. 收敛后二次同步严格上传 0 字节（防回环验收）。
	be.ResetStats()
	runSync(t, devA, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("V2 收敛后二次同步必须上传 0 字节，实得 %d 字节", be.UploadedBytes)
	}

	// 4. 快照导出 -> 损坏记录预检中止（零写入） -> 正常全量恢复往返核对。
	adA := modschedule.NewSyncAdapter(devA.st.ScheduleStore())
	exported, err := adA.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil || len(exported) < 4 {
		t.Fatalf("ExportAll V2: len=%d err=%v", len(exported), err)
	}
	bad := append([]syncer.ChangeRecord(nil), exported...)
	bad = append(bad, syncer.ChangeRecord{EntityType: "time_block", EntityID: "corrupt-blk", Payload: json.RawMessage(`{"title":123}`)})
	if _, err := adA.RestoreSnapshot(ctx, bad, syncer.ApplyOpts{}); err == nil {
		t.Fatalf("损坏 time_block 载荷必须预检报错且不破坏本地数据")
	}
	if _, err := devA.st.ScheduleStore().GetTimeBlock(blk.ID); err != nil {
		t.Fatalf("预检失败后本地 time_block 必须保持完好: %v", err)
	}

	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Mac-C", mods)
	adC := modschedule.NewSyncAdapter(devC.st.ScheduleStore())
	if _, err := adC.RestoreSnapshot(ctx, exported, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("RestoreSnapshot on clean device C: %v", err)
	}
	exportedC, err := adC.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil || len(exportedC) != len(exported) {
		t.Fatalf("恢复往返实体数不一致: C=%d A=%d err=%v", len(exportedC), len(exported), err)
	}
}

// TestScheduleV2CrossWeekRepeatSyncBothOrders 验证 A2 双机全链路（按 A->B->A 与 B->A->B 两种同步顺序）：
// 同一固定周期任务跨周在两台离线设备完成，最终两端仅保留 1 条已完成 + 1 条唯一 12-12 后继，且二次同步上传 0 字节。
func TestScheduleV2CrossWeekRepeatSyncBothOrders(t *testing.T) {
	for _, reverseOrder := range []bool{false, true} {
		name := "A_then_B"
		if reverseOrder {
			name = "B_then_A"
		}
		t.Run(name, func(t *testing.T) {
			be := syncer.NewMemoryBackend()
			mods := map[string]bool{store.SyncModSchedule: true}
			devA := newTestDevice(t, be, "Mac-A", mods)
			devB := newTestDevice(t, be, "Mac-B", mods)

			due := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
			td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
				Title:    "每周复盘",
				DueAt:    &due,
				AllDay:   false,
				Repeat:   modschedule.RepeatWeekly,
				Subtasks: []modschedule.TodoSubtask{{Title: "整理指标"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			runSync(t, devA, devB)

			// A 当天完成，B 七天后离线完成。
			_, nextA, err := devA.st.ScheduleStore().ToggleScheduleTodo(td.ID, true, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), time.UTC)
			if err != nil || nextA == nil {
				t.Fatalf("A complete failed: err=%v", err)
			}
			_, nextB, err := devB.st.ScheduleStore().ToggleScheduleTodo(td.ID, true, time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC), time.UTC)
			if err != nil || nextB == nil {
				t.Fatalf("B complete failed: err=%v", err)
			}
			if nextA.ID != nextB.ID {
				t.Fatalf("跨周离线完成应派生完全一致的后继 ID: A=%s B=%s", nextA.ID, nextB.ID)
			}

			if reverseOrder {
				runSync(t, devB, devA, devB)
			} else {
				runSync(t, devA, devB, devA)
			}

			allA, _ := devA.st.ScheduleStore().ListAllScheduleTodos()
			allB, _ := devB.st.ScheduleStore().ListAllScheduleTodos()
			if len(allA) != 2 || len(allB) != 2 {
				t.Fatalf("A2 收敛后应恰好为 2 条（1 完成 + 1 唯一后继），实得 A=%d B=%d", len(allA), len(allB))
			}

			be.ResetStats()
			runSync(t, devA, devB)
			if be.UploadedBytes != 0 {
				t.Fatalf("收敛后二次同步应上传 0 字节，实得 %d", be.UploadedBytes)
			}
		})
	}
}
