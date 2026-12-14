package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func TestPlannerSync_ScheduleGoalsDailyPlansAndTodos(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Schedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewScheduleAdapter(devA.st))
	devB.eng.Register(adapters.NewScheduleAdapter(devB.st))
	ctx := context.Background()

	// Device A creates a parent long-term goal, child milestone, linked todo (with weak refs), and daily plan.
	parent, err := devA.st.CreateGoal(store.Goal{
		Title:    "2026 掌握 Rust 与系统编程",
		Horizon:  store.GoalHorizonLong,
		Priority: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := devA.st.CreateGoal(store.Goal{
		ParentID: parent.ID,
		Title:    "本月完成异步运行时实战",
		Horizon:  store.GoalHorizonMonthly,
		Priority: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	todoA, err := devA.st.CreateScheduleTodo(store.ScheduleTodo{
		Title:    "阅读 tokio 源码第一章",
		GoalID:   child.ID,
		Priority: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Inject a dangling cross-module project_id/note_id via SyncUpsertGoal to confirm weak refs survive sync.
	danglingGoal := *child
	danglingGoal.ProjectID = "remote-project-not-on-b"
	danglingGoal.NoteID = "remote-note-not-on-b"
	if err := devA.st.SyncUpsertGoal(danglingGoal); err != nil {
		t.Fatal(err)
	}
	devA.st.RecordSyncChange(store.SyncModSchedule, "goal", child.ID, false)

	planDate := "2026-12-14"
	if _, err := devA.st.SaveDailyPlan(store.DailyPlan{
		PlanDate:    planDate,
		Status:      "active",
		Summary:     "今天聚焦异步运行时",
		SourcesUsed: []string{"goals", "todos", "notes"},
		Model:       "test-model",
		Items: []store.DailyPlanItem{
			{
				ID:         "item-a",
				Title:      "阅读 tokio 源码第一章",
				IsTop:      true,
				EstMinutes: 45,
				GoalID:     child.ID,
				SourceKind: "todo",
				SourceID:   todoA.ID,
				TodoID:     todoA.ID,
				Adopted:    true,
				SortOrder:  1,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Offline on Device B: independently generates a plan for the SAME date with another adopted item.
	if _, err := devB.st.SaveDailyPlan(store.DailyPlan{
		PlanDate:    planDate,
		Status:      "active",
		Summary:     "设备 B 离线生成的计划",
		SourcesUsed: []string{"goals"},
		Model:       "rule-fallback",
		Items: []store.DailyPlanItem{
			{
				ID:         "item-b",
				Title:      "晚上跑步 30 分钟",
				IsTop:      false,
				EstMinutes: 30,
				SourceKind: "goal_new",
				TodoID:     "todo-b-1",
				Adopted:    true,
				SortOrder:  2,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B -> A to converge.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify goals & weak refs on B.
	goalsB, err := devB.st.ListGoals()
	if err != nil {
		t.Fatal(err)
	}
	if len(goalsB) != 2 {
		t.Fatalf("expected 2 goals on B, got %d", len(goalsB))
	}
	childB, err := devB.st.GetGoal(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if childB.ProjectID != "remote-project-not-on-b" || childB.NoteID != "remote-note-not-on-b" {
		t.Fatalf("weak refs did not survive sync: %+v", childB)
	}
	todoB, err := devB.st.GetScheduleTodo(todoA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if todoB.GoalID != child.ID {
		t.Fatalf("todo goal_id = %q, want %q", todoB.GoalID, child.ID)
	}

	// Verify deterministic daily_plan merged both offline adopted items without duplicates.
	planA, err := devA.st.GetDailyPlanByDate(planDate)
	if err != nil {
		t.Fatal(err)
	}
	planB, err := devB.st.GetDailyPlanByDate(planDate)
	if err != nil {
		t.Fatal(err)
	}
	if planA.ID != store.DailyPlanID(planDate) || planB.ID != store.DailyPlanID(planDate) {
		t.Fatalf("non-deterministic plan IDs: A=%s B=%s", planA.ID, planB.ID)
	}
	if len(planA.Items) != 2 || len(planB.Items) != 2 {
		t.Fatalf("expected 2 merged adopted items on both devices, got A=%d B=%d", len(planA.Items), len(planB.Items))
	}

	// Second sync on both devices must upload 0 bytes (no re-emit).
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after convergence, got %d", be.UploadedBytes)
	}

	// Device backup & restore roundtrip onto fresh Device C.
	bk, err := devA.eng.CreateDeviceBackup(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Mac-C", mods)
	devC.eng.Register(adapters.NewScheduleAdapter(devC.st))
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModSchedule}); err != nil {
		t.Fatal(err)
	}
	goalsC, _ := devC.st.ListGoals()
	planC, err := devC.st.GetDailyPlanByDate(planDate)
	if len(goalsC) != 2 || err != nil || len(planC.Items) != 2 {
		t.Fatalf("backup restore incomplete: goals=%d planErr=%v", len(goalsC), err)
	}
}

func TestPlannerSync_NotesExcludeAndDigests(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Notes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewNotesAdapter(devA.st))
	devB.eng.Register(adapters.NewNotesAdapter(devB.st))
	ctx := context.Background()

	n1, err := devA.st.CreateNote(store.Note{Title: "日常思考", Content: "本周想多写 Rust 和锻炼"})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := devA.st.CreateNote(store.Note{Title: "私密财务", Content: "不想被 AI 读取", AIExclude: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := devA.st.UpsertNoteDigest(store.NoteDigest{
		NoteID:        n1.ID,
		ContentHash:   "sha256-abc",
		Summary:       "关注 Rust 学习与锻炼习惯",
		Themes:        []string{"Rust", "锻炼"},
		GoalHints:     []string{"持续学习 Rust"},
		DailySignals:  []string{"晚间精力好"},
		NoteUpdatedAt: now,
		DigestedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// B receives both the ai_exclude flag and the digest (so B won't re-read n1).
	n2B, err := devB.st.GetNote(n2.ID)
	if err != nil || !n2B.AIExclude {
		t.Fatalf("expected n2 AIExclude=true on B, got %+v err=%v", n2B, err)
	}
	d1B, err := devB.st.GetNoteDigest(n1.ID)
	if err != nil || d1B.ContentHash != "sha256-abc" || d1B.Summary != "关注 Rust 学习与锻炼习惯" {
		t.Fatalf("digest did not sync to B: %+v err=%v", d1B, err)
	}

	// Mark n1 excluded on B -> purges digest on B and propagates tombstone to A.
	if _, purged, err := devB.st.SetNoteAIExclude(n1.ID, true); err != nil || purged != 1 {
		t.Fatalf("SetNoteAIExclude failed: purged=%d err=%v", purged, err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.GetNoteDigest(n1.ID); err != store.ErrNotFound {
		t.Fatalf("expected digest tombstoned on A, got err=%v", err)
	}

	// Second sync uploads 0 bytes.
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes, got %d", be.UploadedBytes)
	}
}

func TestPlannerSync_PreferencesSettingsProfileAndCredentials(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Preferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()

	// Disable credential sync on both devices first to verify note_unlock_password protection.
	setCreds := func(st *store.Store, v bool) {
		cfg, _ := st.GetSyncSettings()
		cfg.SyncCredentials = v
		if _, err := st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	setCreds(devA.st, false)
	setCreds(devB.st, false)

	// Device B already has its own local unlock password & local scheduler flag (seeded without outbox dirty).
	cfgB0 := store.DefaultPlannerSettings()
	cfgB0.NoteUnlockPassword = "local-b-secret"
	if err := devB.st.SyncSavePlannerSettings(cfgB0, true); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.SavePlannerLocal(store.PlannerLocal{
		AutoGenOnThisDevice: false,
		LastAutoPlanDate:    "2026-12-13",
	}); err != nil {
		t.Fatal(err)
	}

	// Device A configures custom sources, hours, secret password, user profile, and local state.
	cfgA := store.DefaultPlannerSettings()
	cfgA.MaxDailyFocus = 3
	cfgA.WorkdayHours = 3.5
	cfgA.Sources.RSS = false
	cfgA.Sources.Collect = false
	cfgA.NoteUnlockPassword = "secret-from-a"
	if _, err := devA.st.SavePlannerSettings(cfgA, false); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveAIUserProfile(store.AIUserProfile{
		Content:       "## 近期重心\n专注 Go 与 Rust 项目开发。",
		DigestedCount: 12,
	}); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SavePlannerLocal(store.PlannerLocal{
		AutoGenOnThisDevice: true,
		LastAutoPlanDate:    "2026-12-14",
	}); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B with SyncCredentials=false.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotB, err := devB.st.GetPlannerSettings()
	if err != nil {
		t.Fatal(err)
	}
	if gotB.MaxDailyFocus != 3 || gotB.WorkdayHours != 3.5 || gotB.Sources.RSS || gotB.Sources.Collect || !gotB.Sources.Goals {
		t.Fatalf("planner settings did not sync properly: %+v", gotB)
	}
	// Crucial: B's local secret must be preserved and NOT overwritten by A when SyncCredentials=false!
	if gotB.NoteUnlockPassword != "local-b-secret" {
		t.Fatalf("expected B local unlock password preserved, got %q", gotB.NoteUnlockPassword)
	}
	profB, err := devB.st.GetAIUserProfile()
	if err != nil || profB.DigestedCount != 12 || profB.Content == "" {
		t.Fatalf("ai_user_profile did not sync to B: %+v err=%v", profB, err)
	}
	locB, err := devB.st.GetPlannerLocal()
	if err != nil || locB.AutoGenOnThisDevice || locB.LastAutoPlanDate != "2026-12-13" {
		t.Fatalf("planner_local leaked across devices! got %+v", locB)
	}

	// Second sync uploads 0 bytes.
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes on second sync, got %d", be.UploadedBytes)
	}

	// Now turn ON SyncCredentials and verify password syncs cleanly when updated on A.
	setCreds(devA.st, true)
	setCreds(devB.st, true)
	cfgA.NoteUnlockPassword = "shared-vault-pw"
	if _, err := devA.st.SavePlannerSettings(cfgA, false); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotB2, _ := devB.st.GetPlannerSettings()
	if gotB2.NoteUnlockPassword != "shared-vault-pw" {
		t.Fatalf("expected password synced when SyncCredentials=true, got %q", gotB2.NoteUnlockPassword)
	}
}

func TestAuditRegressions_LockedDigestCycleAndSnapshotRollback(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Notes: true, Schedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewNotesAdapter(devA.st))
	devB.eng.Register(adapters.NewNotesAdapter(devB.st))
	devA.eng.Register(adapters.NewScheduleAdapter(devA.st))
	devB.eng.Register(adapters.NewScheduleAdapter(devB.st))

	// 1. SourceLocked digest must NOT sync when SyncCredentials=false.
	n1, err := devA.st.CreateNote(store.Note{Title: "私密日记", Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := devA.st.UpsertNoteDigest(store.NoteDigest{
		NoteID:        n1.ID,
		ContentHash:   "h-locked",
		Summary:       "加密笔记的摘要",
		SourceLocked:  true,
		NoteUpdatedAt: now,
		DigestedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.GetNoteDigest(n1.ID); err != store.ErrNotFound {
		t.Fatalf("expected SourceLocked digest NOT synced when SyncCredentials=false, got err=%v", err)
	}

	// 2. Snapshot rollback removes post-snapshot extra notes instead of leaving/re-pushing them.
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("expected notes snapshot, got %v %v", snaps, err)
	}
	extra, err := devA.st.CreateNote(store.Note{Title: "误导入的垃圾笔记", Content: "junk"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.GetNote(extra.ID); err != store.ErrNotFound {
		t.Fatalf("expected post-snapshot note %s removed by rollback, got err=%v", extra.ID, err)
	}
	// Wrong module key must be rejected.
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModSchedule, snaps[0].Key); err == nil {
		t.Fatal("expected RestoreModuleSnapshot to reject cross-module snapshot key")
	}

	// 3. Multi-hop cycle guard in SyncUpsertNote prevents infinite loop in NoteSubtreeIDs.
	na, _ := devA.st.CreateNote(store.Note{Title: "A"})
	nb, _ := devA.st.CreateNote(store.Note{Title: "B", ParentID: na.ID})
	if err := devA.st.SyncUpsertNote(store.NoteSyncRow{ID: na.ID, ParentID: nb.ID, Title: "A"}); err != nil {
		t.Fatal(err)
	}
	sub, err := devA.st.NoteSubtreeIDs(na.ID)
	if err != nil || len(sub) != 2 {
		t.Fatalf("expected cycle blocked and 2-node subtree, got %v err=%v", sub, err)
	}

	// 4. DailyPlan concurrent merge clears Dismissed when Adopted & preserves accepted GoalSuggestions.
	planDate := "2026-12-15"
	if _, err := devA.st.SaveDailyPlan(store.DailyPlan{
		PlanDate: planDate,
		Status:   "active",
		Items: []store.DailyPlanItem{
			{ID: "i1", Title: "任务1", Adopted: true, Dismissed: false, TodoID: "td-1", SortOrder: 1},
		},
		GoalSuggestions: []store.GoalSuggestion{
			{ID: "gs1", Kind: "new_goal", Title: "健身", Status: "accepted"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.SaveDailyPlan(store.DailyPlan{
		PlanDate: planDate,
		Status:   "draft",
		Items: []store.DailyPlanItem{
			{ID: "i1", Title: "任务1", Adopted: false, Dismissed: true, SortOrder: 1},
		},
		GoalSuggestions: []store.GoalSuggestion{
			{ID: "gs1", Kind: "new_goal", Title: "健身", Status: "pending"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	pB, err := devB.st.GetDailyPlanByDate(planDate)
	if err != nil {
		t.Fatal(err)
	}
	if len(pB.Items) != 1 || !pB.Items[0].Adopted || pB.Items[0].Dismissed {
		t.Fatalf("expected i1 Adopted=true and Dismissed=false, got %+v", pB.Items)
	}
	if len(pB.GoalSuggestions) != 1 || pB.GoalSuggestions[0].Status != "accepted" {
		t.Fatalf("expected gs1 Status=accepted preserved across merge, got %+v", pB.GoalSuggestions)
	}
}
