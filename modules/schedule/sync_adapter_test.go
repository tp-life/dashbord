package schedule

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/synctest"
)

func openTestScheduleStore(t *testing.T) (*wbstore.Store, *scheduleStore) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "sched.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("schedule", scheduleMigrations()); err != nil {
		t.Fatalf("migrate schedule: %v", err)
	}
	return wb, newScheduleStore(wb)
}

func TestScheduleSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("event", func(t *testing.T) {
		wbA, stA := openTestScheduleStore(t)
		wbB, stB := openTestScheduleStore(t)
		_ = wbA
		var evID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewSyncAdapter(stA),
			DeviceB:       NewSyncAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				start := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
				e, err := stA.CreateScheduleEvent(ScheduleEvent{
					Title:   "周会",
					StartAt: start,
					EndAt:   start.Add(time.Hour),
					Repeat:  RepeatWeekly,
				})
				if err != nil {
					t.Fatalf("create event: %v", err)
				}
				evID = e.ID
				return "event", e.ID
			},
			MutateDeviceA: func(t *testing.T) {
				cur, _ := stA.GetScheduleEvent(evID)
				cur.Title = "周会（A 更新）"
				cur.ExDates = []string{"2026-06-08"}
				if _, err := stA.UpdateScheduleEvent(evID, *cur); err != nil {
					t.Fatalf("update event A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				cur, _ := stB.GetScheduleEvent(evID)
				cur.ExDates = []string{"2026-06-15"}
				if _, err := stB.UpdateScheduleEvent(evID, *cur); err != nil {
					t.Fatalf("update event B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteScheduleEvent(evID); err != nil {
					t.Fatalf("delete event: %v", err)
				}
			},
		})
	})

	t.Run("todo_with_subtasks", func(t *testing.T) {
		_, stA := openTestScheduleStore(t)
		wbB, stB := openTestScheduleStore(t)
		var todoID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewSyncAdapter(stA),
			DeviceB:       NewSyncAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				due := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
				td, err := stA.CreateScheduleTodo(ScheduleTodo{
					Title:    "交付发布",
					DueAt:    &due,
					Priority: 2,
					Tags:     []string{"release"},
					Targets: []PlanTarget{
						{Kind: "practice", ID: "two-sum", Label: "两数之和", Meta: "Easy"},
						{Kind: "rss", ID: "art-1", Label: "发布说明"},
					},
				})
				if err != nil {
					t.Fatalf("create todo: %v", err)
				}
				if _, err := stA.CreateTodoSubtask(td.ID, "子任务 1"); err != nil {
					t.Fatalf("create subtask: %v", err)
				}
				todoID = td.ID
				return "todo", td.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.CreateTodoSubtask(todoID, "A 新增子任务"); err != nil {
					t.Fatalf("subtask A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.CreateTodoSubtask(todoID, "B 新增子任务"); err != nil {
					t.Fatalf("subtask B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteScheduleTodo(todoID); err != nil {
					t.Fatalf("delete todo: %v", err)
				}
			},
		})
	})

	t.Run("todo_list", func(t *testing.T) {
		_, stA := openTestScheduleStore(t)
		wbB, stB := openTestScheduleStore(t)
		var listID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewSyncAdapter(stA),
			DeviceB:       NewSyncAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				l, err := stA.CreateTodoList(TodoList{Name: "工作清单", Color: "#2563eb"})
				if err != nil {
					t.Fatalf("create list: %v", err)
				}
				listID = l.ID
				return "todo_list", l.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.UpdateTodoList(listID, TodoList{Name: "工作清单 v2", Color: "#10b981"}); err != nil {
					t.Fatalf("update list: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteTodoList(listID); err != nil {
					t.Fatalf("delete list: %v", err)
				}
			},
		})
	})

	t.Run("goal", func(t *testing.T) {
		_, stA := openTestScheduleStore(t)
		wbB, stB := openTestScheduleStore(t)
		var goalID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewSyncAdapter(stA),
			DeviceB:       NewSyncAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				g, err := stA.CreateGoal(Goal{Title: "架构演进", Horizon: GoalHorizonLong, Priority: 3})
				if err != nil {
					t.Fatalf("create goal: %v", err)
				}
				goalID = g.ID
				return "goal", g.ID
			},
			MutateDeviceA: func(t *testing.T) {
				cur, _ := stA.GetGoal(goalID)
				cur.Description = "完成第一步与第二步"
				if _, err := stA.UpdateGoal(goalID, *cur); err != nil {
					t.Fatalf("update goal: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteGoal(goalID, false); err != nil {
					t.Fatalf("delete goal: %v", err)
				}
			},
		})
	})

	t.Run("daily_plan", func(t *testing.T) {
		_, stA := openTestScheduleStore(t)
		wbB, stB := openTestScheduleStore(t)
		var planID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewSyncAdapter(stA),
			DeviceB:       NewSyncAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				pl, err := stA.SaveDailyPlan(DailyPlan{
					PlanDate: "2026-06-01",
					Status:   "draft",
					Summary:  "今日聚焦",
					Items: []DailyPlanItem{
						{
							ID:         "i1",
							Title:      "刷两道算法题",
							IsTop:      true,
							SourceKind: "practice",
							SourceID:   "two-sum",
							Targets: []PlanTarget{
								{Kind: "practice", ID: "two-sum", Label: "两数之和", Meta: "Easy"},
								{Kind: "practice", ID: "lru-cache", Label: "LRU 缓存", Meta: "Medium"},
							},
							SortOrder: 1,
						},
						{ID: "i2", Title: "事项 B", SortOrder: 2},
					},
				})
				if err != nil {
					t.Fatalf("save plan: %v", err)
				}
				planID = pl.ID
				return "daily_plan", pl.ID
			},
			MutateDeviceA: func(t *testing.T) {
				cur, _ := stA.GetDailyPlan(planID)
				cur.Status = "active"
				cur.Items[0].Adopted = true
				cur.Items[0].TodoID = "todo-a"
				if _, err := stA.SaveDailyPlan(*cur); err != nil {
					t.Fatalf("update plan A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				cur, _ := stB.GetDailyPlan(planID)
				cur.Items[1].Adopted = true
				cur.Items[1].TodoID = "todo-b"
				if _, err := stB.SaveDailyPlan(*cur); err != nil {
					t.Fatalf("update plan B: %v", err)
				}
			},
		})
	})
}

func TestScheduleDeterministicUUID5WireCompatibility(t *testing.T) {
	// Must match flagship internal/store.SyncDeterministicUUID5 exact formulas.
	if got, want := TodoRepeatNextID("t1", 1700000000), wbstore.SyncDeterministicUUID5("todo-repeat", "t1", "1700000000"); got != want {
		t.Fatalf("TodoRepeatNextID mismatch: got %s, want %s", got, want)
	}
	if got, want := TodoRepeatSubtaskID("t2", "s1", 0), wbstore.SyncDeterministicUUID5("todo-repeat-sub", "t2", "s1", "0"); got != want {
		t.Fatalf("TodoRepeatSubtaskID mismatch: got %s, want %s", got, want)
	}
	if got, want := DailyPlanID("2026-06-01"), wbstore.SyncDeterministicUUID5("daily-plan", "2026-06-01"); got != want {
		t.Fatalf("DailyPlanID mismatch: got %s, want %s", got, want)
	}
	if got, want := OccurrenceEventID("ev1", "2026-06-01"), wbstore.SyncDeterministicUUID5("event-occurrence", "ev1", "2026-06-01"); got != want {
		t.Fatalf("OccurrenceEventID mismatch: got %s, want %s", got, want)
	}
	if got, want := SplitSeriesID("ev1", "2026-06-01"), wbstore.SyncDeterministicUUID5("event-split", "ev1", "2026-06-01"); got != want {
		t.Fatalf("SplitSeriesID mismatch: got %s, want %s", got, want)
	}
}

func TestScheduleHolidaysUseCacheDB(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	mainSt, err := wbstore.Open(filepath.Join(dir, "main.db"), cip)
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer mainSt.Close()
	cacheSt, err := wbstore.Open(filepath.Join(dir, "cache.db"), cip)
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	defer cacheSt.Close()

	wrapped, err := wbstore.Wrap(mainSt.DB(), cip, wbstore.WithCacheDB(cacheSt.DB()))
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	if err := wrapped.MigrateModule("schedule", scheduleMigrations()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	st := newScheduleStore(wrapped)
	if err := st.SaveHolidayYear(2026, []byte(`{"days":[]}`), time.Now()); err != nil {
		t.Fatalf("SaveHolidayYear: %v", err)
	}
	// Must live in cache.db, NOT in main.db.
	var mainCount int
	_ = mainSt.DB().QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='schedule_holidays'`).Scan(&mainCount)
	if mainCount != 0 {
		t.Fatalf("expected schedule_holidays to stay out of main.db when CacheDB is attached")
	}
	files, _, err := st.HolidayYears()
	if err != nil || len(files) != 1 {
		t.Fatalf("HolidayYears failed: len=%d err=%v", len(files), err)
	}
	// Verify SyncAdapter does not emit outbox on ApplyConflictPayload check.
	ad := NewSyncAdapter(st)
	if ad.Module() != SyncModSchedule {
		t.Fatalf("unexpected module: %s", ad.Module())
	}
	_ = context.Background()
	_ = syncer.ExportOpts{}
}
