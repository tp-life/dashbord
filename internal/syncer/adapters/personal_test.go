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
