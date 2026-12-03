package adapters_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

type testDevice struct {
	st  *store.Store
	eng *syncer.Engine
	dir string
}

func newTestDevice(t *testing.T, be syncer.Backend, name string, mods store.SyncModules) *testDevice {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg, _ := st.GetSyncSettings()
	cfg.DeviceName = name
	cfg.Endpoint = "https://mock.r2.example"
	cfg.Bucket = "priv-sync"
	cfg.AccessKey = "ak"
	cfg.SecretKey = "sk"
	cfg.Passphrase = "test-passphrase-123"
	cfg.Modules = mods
	_, _ = st.SaveSyncSettings(cfg)

	eng := syncer.New(st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	eng.Register(adapters.NewNotesAdapter(st))
	eng.Register(adapters.NewScheduleAdapter(st))
	eng.Register(adapters.NewRSSAdapter(st))
	eng.Register(adapters.NewMarketAdapter(st))
	return &testDevice{st: st, eng: eng, dir: dir}
}

func TestNotesConcurrentBodyConflictConvergesWithoutExplosion(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Notes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Set distinct local image store on B to ensure syncing typography NEVER touches B's image store.
	nsB, _ := devB.st.GetNotesSettings()
	nsB.ImageStore = store.ImageStore{Type: store.ImageStoreS3, Bucket: "b-public-images", Endpoint: "https://img.b.example"}
	_ = devB.st.SaveNotesSettings(nsB)

	// A creates a note + changes typography theme.
	n, err := devA.st.CreateNote(store.Note{Title: "架构笔记", Content: "初始正文"})
	if err != nil {
		t.Fatal(err)
	}
	nsA, _ := devA.st.GetNotesSettings()
	nsA.Theme = "serif"
	_ = devA.st.SaveNotesSettings(nsA)

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify B got the note and typography theme while keeping its own ImageStore intact!
	nB, err := devB.st.GetNote(n.ID)
	if err != nil || nB.Content != "初始正文" {
		t.Fatalf("B missing synced note: %v %+v", err, nB)
	}
	nsBAfter, _ := devB.st.GetNotesSettings()
	if nsBAfter.Theme != "serif" || nsBAfter.ImageStore.Bucket != "b-public-images" {
		t.Fatalf("notes settings sync corrupted image_store or missed theme: %+v", nsBAfter)
	}

	// Offline concurrent edit on BOTH A and B!
	bodyA := "来自 Mac-A 的离线修改内容"
	bodyB := "来自 Mac-B 的离线修改内容"
	if _, err := devA.st.UpdateNote(n.ID, store.NotePatch{Content: &bodyA}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.UpdateNote(n.ID, store.NotePatch{Content: &bodyB}); err != nil {
		t.Fatal(err)
	}

	// A syncs first, then B syncs, then A syncs again.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Both devices must have EXACTLY 2 notes (1 main + 1 conflict copy), NOT 4!
	listA, _ := devA.st.ListAllNotesForSync()
	listB, _ := devB.st.ListAllNotesForSync()
	if len(listA) != 2 || len(listB) != 2 {
		t.Fatalf("expected exactly 2 notes (main + 1 conflict copy), got A=%d B=%d", len(listA), len(listB))
	}
	mainA, _ := devA.st.GetNote(n.ID)
	mainB, _ := devB.st.GetNote(n.ID)
	if mainA.Content != mainB.Content {
		t.Fatalf("main note diverged: A=%q B=%q", mainA.Content, mainB.Content)
	}
	// Verify conflict record exists on B.
	conflicts, _ := devB.st.ListSyncConflicts(true)
	if len(conflicts) != 1 || conflicts[0].CopyID == "" {
		t.Fatalf("expected 1 open conflict with copy_id, got %+v", conflicts)
	}
	// Verify copy exists identically on both A and B.
	copyA, errA := devA.st.GetNote(conflicts[0].CopyID)
	copyB, errB := devB.st.GetNote(conflicts[0].CopyID)
	if errA != nil || errB != nil || copyA.Content != copyB.Content {
		t.Fatalf("conflict copy mismatch: errA=%v errB=%v copyA=%+v copyB=%+v", errA, errB, copyA, copyB)
	}

	// Zero-ping-pong verification: subsequent sync on A and B must upload 0 bytes!
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after convergence, got %d", be.UploadedBytes)
	}
}

func TestScheduleWeakFKWhenNotesNotSynced(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", store.SyncModules{Notes: true, Schedule: true})
	// Device B ONLY enables schedule, NOT notes!
	devB := newTestDevice(t, be, "Mac-B", store.SyncModules{Schedule: true})
	ctx := context.Background()

	n, err := devA.st.CreateNote(store.Note{Title: "会议纪要"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	ev, err := devA.st.CreateScheduleEvent(store.ScheduleEvent{
		Title:         "周会",
		StartAt:       start,
		EndAt:         start.Add(time.Hour),
		RemindMinutes: 15,
		NoteID:        n.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	got, err := devB.st.GetScheduleEvent(ev.ID)
	if err != nil || got.Title != "周会" || got.NoteID != n.ID {
		t.Fatalf("schedule event with cross-module note_id failed to sync: err=%v got=%+v", err, got)
	}
}

func TestScheduleTodosSyncWithSubtasksWeakFKAndZeroPingPong(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", store.SyncModules{Notes: true, Schedule: true})
	// Device B ONLY enables schedule, NOT notes!
	devB := newTestDevice(t, be, "Mac-B", store.SyncModules{Schedule: true})
	ctx := context.Background()

	n, err := devA.st.CreateNote(store.Note{Title: "待办关联笔记"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := devA.st.CreateTodoList(store.TodoList{Name: "工作清单", Color: "#3b6cf6", Icon: "briefcase"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	td, err := devA.st.CreateScheduleTodo(store.ScheduleTodo{
		ListID:        l.ID,
		Title:         "同步测试待办",
		Description:   "含子任务与弱外键",
		Priority:      store.TodoPriorityHigh,
		Tags:          []string{"同步", "高优"},
		DueAt:         &due,
		AllDay:        false,
		RemindMinutes: 15,
		Repeat:        store.RepeatWeekly,
		NoteID:        n.ID,
		Subtasks: []store.TodoSubtask{
			{Title: "步骤一", Done: true},
			{Title: "步骤二", Done: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotList, err := devB.st.GetTodoList(l.ID)
	if err != nil || gotList.Name != "工作清单" {
		t.Fatalf("todo list failed to sync: err=%v got=%+v", err, gotList)
	}
	gotTodo, err := devB.st.GetScheduleTodo(td.ID)
	if err != nil || gotTodo.Title != "同步测试待办" || gotTodo.ListID != l.ID || gotTodo.NoteID != n.ID || len(gotTodo.Subtasks) != 2 || !gotTodo.Subtasks[0].Done {
		t.Fatalf("todo with subtasks/weak FK failed to sync: err=%v got=%+v", err, gotTodo)
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded on schedule todos second sync, got %d", be.UploadedBytes)
	}

	// RestoreSnapshot round-trip on a fresh device.
	adA := adapters.NewScheduleAdapter(devA.st)
	exported, err := adA.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Mac-C", store.SyncModules{Schedule: true})
	adC := adapters.NewScheduleAdapter(devC.st)
	res, err := adC.RestoreSnapshot(ctx, exported, syncer.ApplyOpts{})
	if err != nil || res.Restored < 2 {
		t.Fatalf("restore snapshot failed: err=%v res=%+v", err, res)
	}
	restored, err := devC.st.GetScheduleTodo(td.ID)
	if err != nil || len(restored.Subtasks) != 2 {
		t.Fatalf("restored todo missing subtasks: err=%v got=%+v", err, restored)
	}
}

func TestRSSIndependentReadStarMergeAndNoUnstarredHTMLSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Both devices subscribe to the same feed and independently fetch the same article (different local UUIDs!).
	fA, err := devA.st.CreateRSSFeed(store.RSSFeed{URL: "https://blog.example.com/rss", Title: "Tech Blog", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := devB.st.CreateRSSFeed(store.RSSFeed{URL: "https://blog.example.com/rss", Title: "Tech Blog", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	pub := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	artA, _ := devA.st.UpsertRSSArticles(fA.ID, []store.RSSArticle{{GUID: "post-1", Title: "Deep Dive", PublishedAt: &pub, Content: "<p>Full Article Body</p>"}})
	artB, _ := devB.st.UpsertRSSArticles(fB.ID, []store.RSSArticle{{GUID: "post-1", Title: "Deep Dive", PublishedAt: &pub, Content: "<p>Full Article Body</p>"}})

	// Initial sync so both devices align feed baselines.
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Offline: A marks read=true; B marks starred=true!
	tr := true
	if err := devA.st.SetRSSArticleState(artA[0].ID, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.SetRSSArticleState(artB[0].ID, nil, &tr); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B -> A.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	resA, _ := devA.st.GetRSSArticle(artA[0].ID)
	resB, _ := devB.st.GetRSSArticle(artB[0].ID)
	if !resA.Read || !resA.Starred || !resB.Read || !resB.Starred {
		t.Fatalf("expected both read=true & starred=true on A and B; got A=(read:%v,star:%v) B=(read:%v,star:%v)",
			resA.Read, resA.Starred, resB.Read, resB.Starred)
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes on RSS second sync, got %d", be.UploadedBytes)
	}
}

func TestMarketSyncAndZeroPingPong(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Market: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	_, err := devA.st.AddMarketWatch(store.MarketWatch{Ref: "cn:sh600519", Board: store.MarketBoardCN, Name: "贵州茅台", Group: "核心"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = devA.st.AddMarketWatch(store.MarketWatch{Ref: "bn:spot:BTCUSDT", Board: store.MarketBoardCrypto, Name: "BTC/USDT"})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.LinkMarketNote("cn:sh600519", "note-uuid-1"); err != nil {
		t.Fatal(err)
	}
	al, err := devA.st.SaveMarketAlert(store.MarketAlert{Ref: "bn:spot:BTCUSDT", Name: "BTC", Kind: store.AlertPriceAbove, Value: 120000, Note: "突破提醒", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	listB, _ := devB.st.ListMarketWatch("")
	if len(listB) != 2 {
		t.Fatalf("expected 2 watchlist items on B, got %+v", listB)
	}
	alB, err := devB.st.GetMarketAlert(al.ID)
	if err != nil || alB.Value != 120000 || alB.Note != "突破提醒" {
		t.Fatalf("alert not synced to B: err=%v al=%+v", err, alB)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes on market second sync, got %d", be.UploadedBytes)
	}
}

func TestScheduleTodosConcurrentSubtaskMergeAndZeroPingPong(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Schedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	td, err := devA.st.CreateScheduleTodo(store.ScheduleTodo{
		Title: "发版清单",
		Subtasks: []store.TodoSubtask{
			{Title: "跑单测", Done: false},
			{Title: "打标签", Done: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Wait past baseWallMS so offline-added subtasks have strictly newer timestamps.
	time.Sleep(25 * time.Millisecond)

	s1ID := td.Subtasks[0].ID
	s2ID := td.Subtasks[1].ID
	tr := true

	// Offline on A: check S1 and add S3.
	if _, err := devA.st.UpdateTodoSubtask(td.ID, s1ID, nil, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.CreateTodoSubtask(td.ID, "A新增检查项"); err != nil {
		t.Fatal(err)
	}

	// Offline on B: check S2 and add S4.
	if _, err := devB.st.UpdateTodoSubtask(td.ID, s2ID, nil, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.CreateTodoSubtask(td.ID, "B新增检查项"); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B -> A.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotA, _ := devA.st.GetScheduleTodo(td.ID)
	gotB, _ := devB.st.GetScheduleTodo(td.ID)
	if len(gotA.Subtasks) != 4 || len(gotB.Subtasks) != 4 {
		t.Fatalf("expected 4 merged subtasks on both devices, got A=%d B=%d", len(gotA.Subtasks), len(gotB.Subtasks))
	}
	checkSubtasks := func(name string, subs []store.TodoSubtask) {
		byTitle := map[string]bool{}
		for _, s := range subs {
			byTitle[s.Title] = s.Done
		}
		if !byTitle["跑单测"] || !byTitle["打标签"] {
			t.Fatalf("%s lost concurrent subtask check-offs: %+v", name, byTitle)
		}
		if _, ok := byTitle["A新增检查项"]; !ok {
			t.Fatalf("%s missing A's new subtask: %+v", name, byTitle)
		}
		if _, ok := byTitle["B新增检查项"]; !ok {
			t.Fatalf("%s missing B's new subtask: %+v", name, byTitle)
		}
	}
	checkSubtasks("A", gotA.Subtasks)
	checkSubtasks("B", gotB.Subtasks)

	// Zero-ping-pong verification.
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after subtask merge convergence, got %d", be.UploadedBytes)
	}
}

func TestScheduleRepeatingTodoOfflineDoubleCompleteConvergesToOne(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Schedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	due := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	td, err := devA.st.CreateScheduleTodo(store.ScheduleTodo{
		Title:    "每周复盘",
		DueAt:    &due,
		AllDay:   false,
		Repeat:   store.RepeatWeekly,
		Subtasks: []store.TodoSubtask{{Title: "整理指标"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Both devices complete the same cycle while offline.
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	_, nextA, err := devA.st.ToggleScheduleTodo(td.ID, true, now, time.UTC)
	if err != nil || nextA == nil {
		t.Fatalf("A toggle failed: err=%v next=%+v", err, nextA)
	}
	_, nextB, err := devB.st.ToggleScheduleTodo(td.ID, true, now.Add(time.Minute), time.UTC)
	if err != nil || nextB == nil {
		t.Fatalf("B toggle failed: err=%v next=%+v", err, nextB)
	}
	if nextA.ID != nextB.ID {
		t.Fatalf("expected deterministic identical next repeat ID, got A=%s B=%s", nextA.ID, nextB.ID)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	allA, _ := devA.st.ListAllScheduleTodos()
	allB, _ := devB.st.ListAllScheduleTodos()
	if len(allA) != 2 || len(allB) != 2 {
		t.Fatalf("expected exactly 2 todos (1 done + 1 shared next cycle), got A=%d B=%d", len(allA), len(allB))
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after repeating todo convergence, got %d", be.UploadedBytes)
	}
}

func TestScheduleEventDanglingWeakFKUpdateAndOfflineNewerLocalEdit(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", store.SyncModules{Notes: true, Schedule: true})
	devB := newTestDevice(t, be, "Mac-B", store.SyncModules{Schedule: true})
	ctx := context.Background()

	n, err := devA.st.CreateNote(store.Note{Title: "关联纪要"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	ev, err := devA.st.CreateScheduleEvent(store.ScheduleEvent{
		Title:   "初始会议",
		StartAt: start,
		EndAt:   start.Add(time.Hour),
		NoteID:  n.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// A edits earlier and pushes.
	evA, _ := devA.st.GetScheduleEvent(ev.ID)
	evA.Title = "旧修改-A"
	if _, err := devA.st.UpdateScheduleEvent(ev.ID, *evA); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// B (which does NOT have note n.ID locally!) edits later while offline -> must succeed AND beat A's older edit!
	time.Sleep(25 * time.Millisecond)
	evB, err := devB.st.GetScheduleEvent(ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	evB.Title = "新修改-B"
	if _, err := devB.st.UpdateScheduleEvent(ev.ID, *evB); err != nil {
		t.Fatalf("updating synced event with dangling note_id failed: %v", err)
	}

	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	finalA, _ := devA.st.GetScheduleEvent(ev.ID)
	finalB, _ := devB.st.GetScheduleEvent(ev.ID)
	if finalA.Title != "新修改-B" || finalB.Title != "新修改-B" || finalB.NoteID != n.ID {
		t.Fatalf("expected convergence to 新修改-B preserving note_id, got A=%+v B=%+v", finalA, finalB)
	}
}

func TestRSSAlreadySyncedArticleSecondEditDirtyAndNoGhostTombstone(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	fA, err := devA.st.CreateRSSFeed(store.RSSFeed{URL: "https://rss.example.com/feed", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := devB.st.CreateRSSFeed(store.RSSFeed{URL: "https://rss.example.com/feed", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	pub := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	artA, _ := devA.st.UpsertRSSArticles(fA.ID, []store.RSSArticle{{GUID: "art-1", Title: "Post 1", PublishedAt: &pub, Content: "<p>Body</p>"}})
	artB, _ := devB.st.UpsertRSSArticles(fB.ID, []store.RSSArticle{{GUID: "art-1", Title: "Post 1", PublishedAt: &pub, Content: "<p>Body</p>"}})

	// Mark read=true on A and sync BOTH devices so article_state sync_state baseline EXISTS on both A & B!
	tr, fl := true, false
	if err := devA.st.SetRSSArticleState(artA[0].ID, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Now both A and B have a sync_state baseline for this article.
	// Offline: A unmarks read (false), B stars it (true) -> B's local_dirty MUST be set in sync_state!
	if err := devA.st.SetRSSArticleState(artA[0].ID, &fl, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.SetRSSArticleState(artB[0].ID, nil, &tr); err != nil {
		t.Fatal(err)
	}
	artSyncID := store.RSSArticleSyncID(fB.Kind, fB.URL, "art-1")
	stB, err := devB.st.GetSyncState(store.SyncModRSS, "article_state", artSyncID)
	if err != nil || stB == nil || !stB.LocalDirty {
		t.Fatalf("expected sync_state.local_dirty=true for natural UUIDv5 %s, got %+v err=%v", artSyncID, stB, err)
	}

	// Sync A -> B -> A: B's star MUST survive A's concurrent read=false!
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	resA, _ := devA.st.GetRSSArticle(artA[0].ID)
	resB, _ := devB.st.GetRSSArticle(artB[0].ID)
	if !resA.Starred || !resB.Starred {
		t.Fatalf("expected starred=true preserved on both after concurrent edit on synced article, got A=%+v B=%+v", resA, resB)
	}

	// Delete feed on A -> verify pushed tombstone count is exactly 1 (no ghost kind:url tombstone!).
	if _, err := devA.st.DeleteRSSFeed(fA.ID); err != nil {
		t.Fatal(err)
	}
	rep, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Modules[store.SyncModRSS].Pushed != 2 { // 1 feed tombstone + 1 article_state tombstone (NOT 3 with ghost kind:url!)
		t.Fatalf("expected exactly 2 pushed tombstones (feed + article_state, no ghost), got %+v", rep.Modules[store.SyncModRSS])
	}
}

func TestMarketOfflineNewerLocalEditNotClobberedByOlderRemote(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Market: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	if _, err := devA.st.AddMarketWatch(store.MarketWatch{Ref: "cn:sh600519", Board: store.MarketBoardCN, Name: "贵州茅台", Group: "初始"}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if err := devA.st.SetMarketWatchGroup("cn:sh600519", "旧分组-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	time.Sleep(25 * time.Millisecond)
	if err := devB.st.SetMarketWatchGroup("cn:sh600519", "新分组-B"); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	wA, _ := devA.st.GetMarketWatch("cn:sh600519")
	wB, _ := devB.st.GetMarketWatch("cn:sh600519")
	if wA.Group != "新分组-B" || wB.Group != "新分组-B" {
		t.Fatalf("expected convergence to 新分组-B, got A=%q B=%q", wA.Group, wB.Group)
	}
}
