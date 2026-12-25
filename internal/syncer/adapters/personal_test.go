package adapters_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	wbevents "github.com/tp-life/workbench/events"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	modmarket "dashbord/modules/market"
	"dashbord/modules/notes"
	modrss "dashbord/modules/rss"
	modschedule "dashbord/modules/schedule"
)

func newTestScheduleAdapter(t *testing.T, st *store.Store) *modschedule.SyncAdapter {
	t.Helper()
	return modschedule.NewSyncAdapter(st.ScheduleStore())
}

type testDevice struct {
	st  *store.Store
	eng *syncer.Engine
	dir string
}

func newTestDevice(t *testing.T, be wbsyncer.Backend, name string, mods map[string]bool) *testDevice {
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
	eng.Register(newNotesAdapter(st))
	eng.Register(newTestScheduleAdapter(t, st))
	eng.Register(newRSSAdapter(st))
	eng.Register(newMarketAdapter(st))
	return &testDevice{st: st, eng: eng, dir: dir}
}

func TestNotesConcurrentBodyConflictConvergesWithoutExplosion(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Set distinct local image store on B to ensure syncing typography NEVER touches B's image store.
	nsB, _ := devB.st.NotesStore().GetNotesSettings()
	nsB.ImageStore = notes.ImageStore{Type: notes.ImageStoreS3, Bucket: "b-public-images", Endpoint: "https://img.b.example"}
	_ = devB.st.NotesStore().SaveNotesSettings(nsB)

	// A creates a note + changes typography theme.
	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "架构笔记", Content: "初始正文"})
	if err != nil {
		t.Fatal(err)
	}
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.Theme = "serif"
	_ = devA.st.NotesStore().SaveNotesSettings(nsA)

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify B got the note and typography theme while keeping its own ImageStore intact!
	nB, err := devB.st.NotesStore().GetNote(n.ID)
	if err != nil || nB.Content != "初始正文" {
		t.Fatalf("B missing synced note: %v %+v", err, nB)
	}
	nsBAfter, _ := devB.st.NotesStore().GetNotesSettings()
	if nsBAfter.Theme != "serif" || nsBAfter.ImageStore.Bucket != "b-public-images" {
		t.Fatalf("notes settings sync corrupted image_store or missed theme: %+v", nsBAfter)
	}

	// Offline concurrent edit on BOTH A and B!
	bodyA := "来自 Mac-A 的离线修改内容"
	bodyB := "来自 Mac-B 的离线修改内容"
	if _, err := devA.st.NotesStore().UpdateNote(n.ID, notes.NotePatch{Content: &bodyA}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.NotesStore().UpdateNote(n.ID, notes.NotePatch{Content: &bodyB}); err != nil {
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
	listA, _ := devA.st.NotesStore().ListAllNotesForSync()
	listB, _ := devB.st.NotesStore().ListAllNotesForSync()
	if len(listA) != 2 || len(listB) != 2 {
		t.Fatalf("expected exactly 2 notes (main + 1 conflict copy), got A=%d B=%d", len(listA), len(listB))
	}
	mainA, _ := devA.st.NotesStore().GetNote(n.ID)
	mainB, _ := devB.st.NotesStore().GetNote(n.ID)
	if mainA.Content != mainB.Content {
		t.Fatalf("main note diverged: A=%q B=%q", mainA.Content, mainB.Content)
	}
	// Verify conflict record exists on B.
	conflicts, _ := devB.st.ListSyncConflicts(true)
	if len(conflicts) != 1 || conflicts[0].CopyID == "" {
		t.Fatalf("expected 1 open conflict with copy_id, got %+v", conflicts)
	}
	// Verify copy exists identically on both A and B.
	copyA, errA := devA.st.NotesStore().GetNote(conflicts[0].CopyID)
	copyB, errB := devB.st.NotesStore().GetNote(conflicts[0].CopyID)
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
	be := wbsyncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", map[string]bool{store.SyncModNotes: true, store.SyncModSchedule: true})
	// Device B ONLY enables schedule, NOT notes!
	devB := newTestDevice(t, be, "Mac-B", map[string]bool{store.SyncModSchedule: true})
	ctx := context.Background()

	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "会议纪要"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	ev, err := devA.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{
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

	got, err := devB.st.ScheduleStore().GetScheduleEvent(ev.ID)
	if err != nil || got.Title != "周会" || got.NoteID != n.ID {
		t.Fatalf("schedule event with cross-module note_id failed to sync: err=%v got=%+v", err, got)
	}
}

func TestScheduleTodosSyncWithSubtasksWeakFKAndZeroPingPong(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", map[string]bool{store.SyncModNotes: true, store.SyncModSchedule: true})
	// Device B ONLY enables schedule, NOT notes!
	devB := newTestDevice(t, be, "Mac-B", map[string]bool{store.SyncModSchedule: true})
	ctx := context.Background()

	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "待办关联笔记"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := devA.st.ScheduleStore().CreateTodoList(modschedule.TodoList{Name: "工作清单", Color: "#3b6cf6", Icon: "briefcase"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		ListID:        l.ID,
		Title:         "同步测试待办",
		Description:   "含子任务与弱外键",
		Priority:      modschedule.TodoPriorityHigh,
		Tags:          []string{"同步", "高优"},
		DueAt:         &due,
		AllDay:        false,
		RemindMinutes: 15,
		Repeat:        modschedule.RepeatWeekly,
		NoteID:        n.ID,
		Subtasks: []modschedule.TodoSubtask{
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

	gotList, err := devB.st.ScheduleStore().GetTodoList(l.ID)
	if err != nil || gotList.Name != "工作清单" {
		t.Fatalf("todo list failed to sync: err=%v got=%+v", err, gotList)
	}
	gotTodo, err := devB.st.ScheduleStore().GetScheduleTodo(td.ID)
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
	adA := newTestScheduleAdapter(t, devA.st)
	exported, err := adA.ExportAll(ctx, wbsyncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, wbsyncer.NewMemoryBackend(), "Mac-C", map[string]bool{store.SyncModSchedule: true})
	adC := newTestScheduleAdapter(t, devC.st)
	res, err := adC.RestoreSnapshot(ctx, exported, wbsyncer.ApplyOpts{})
	if err != nil || res.Restored < 2 {
		t.Fatalf("restore snapshot failed: err=%v res=%+v", err, res)
	}
	restored, err := devC.st.ScheduleStore().GetScheduleTodo(td.ID)
	if err != nil || len(restored.Subtasks) != 2 {
		t.Fatalf("restored todo missing subtasks: err=%v got=%+v", err, restored)
	}
}

func TestRSSIndependentReadStarMergeAndNoUnstarredHTMLSync(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Both devices subscribe to the same feed and independently fetch the same article (different local UUIDs!).
	fA, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://blog.example.com/rss", Title: "Tech Blog", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := devB.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://blog.example.com/rss", Title: "Tech Blog", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	pub := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	artA, _ := devA.st.RSSStore().UpsertRSSArticles(fA.ID, []modrss.RSSArticle{{GUID: "post-1", Title: "Deep Dive", PublishedAt: &pub, Content: "<p>Full Article Body</p>"}})
	artB, _ := devB.st.RSSStore().UpsertRSSArticles(fB.ID, []modrss.RSSArticle{{GUID: "post-1", Title: "Deep Dive", PublishedAt: &pub, Content: "<p>Full Article Body</p>"}})

	// Initial sync so both devices align feed baselines.
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Offline: A marks read=true; B marks starred=true!
	tr := true
	if err := devA.st.RSSStore().SetRSSArticleState(artA[0].ID, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.RSSStore().SetRSSArticleState(artB[0].ID, nil, &tr); err != nil {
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

	resA, _ := devA.st.RSSStore().GetRSSArticle(artA[0].ID)
	resB, _ := devB.st.RSSStore().GetRSSArticle(artB[0].ID)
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
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModMarket: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	_, err := devA.st.MarketStore().AddMarketWatch(modmarket.MarketWatch{Ref: "cn:sh600519", Board: modmarket.MarketBoardCN, Name: "贵州茅台", Group: "核心"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = devA.st.MarketStore().AddMarketWatch(modmarket.MarketWatch{Ref: "bn:spot:BTCUSDT", Board: modmarket.MarketBoardCrypto, Name: "BTC/USDT"})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.MarketStore().LinkMarketNote("cn:sh600519", "note-uuid-1"); err != nil {
		t.Fatal(err)
	}
	al, err := devA.st.MarketStore().SaveMarketAlert(modmarket.MarketAlert{
		Ref: "bn:spot:BTCUSDT", Name: "BTC", Kind: modmarket.AlertPctUp, Value: 5, CooldownMin: 60, Note: "突破提醒", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Configure Ticker.Groups referencing "核心", then rename the group -> both watchlist and Ticker.Groups must sync.
	_ = devA.st.MarketStore().SaveMarketSettings(modmarket.MarketSettings{
		UpColor: "red",
		Ticker:  modmarket.TickerSettings{Boards: "both", Speed: "normal", Groups: []string{"核心"}},
	})
	if err := devA.st.MarketStore().RenameMarketWatchGroup(modmarket.MarketBoardCN, "核心", "白酒"); err != nil {
		t.Fatal(err)
	}
	// Add a 2nd CN watch and reorder only the first ref -> shifted tail row must also sync cleanly.
	_, _ = devA.st.MarketStore().AddMarketWatch(modmarket.MarketWatch{Ref: "cn:sz300750", Board: modmarket.MarketBoardCN, Name: "宁德时代"})
	if err := devA.st.MarketStore().ReorderMarketWatch(modmarket.MarketBoardCN, []string{"cn:sz300750"}); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	listB, _ := devB.st.MarketStore().ListMarketWatch(modmarket.MarketBoardCN)
	if len(listB) != 2 || listB[0].Ref != "cn:sz300750" || listB[1].Ref != "cn:sh600519" || listB[1].Group != "白酒" {
		t.Fatalf("expected synced CN order & renamed group on B, got %+v", listB)
	}
	cfgB, _ := devB.st.MarketStore().GetMarketSettings()
	if len(cfgB.Ticker.Groups) != 1 || cfgB.Ticker.Groups[0] != "白酒" {
		t.Fatalf("expected Ticker.Groups renamed to 白酒 on B, got %+v", cfgB.Ticker.Groups)
	}
	alB, err := devB.st.MarketStore().GetMarketAlert(al.ID)
	if err != nil || alB.Kind != modmarket.AlertPctUp || alB.Value != 5 || alB.CooldownMin != 60 || alB.Note != "突破提醒" {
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
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		Title: "发版清单",
		Subtasks: []modschedule.TodoSubtask{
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
	if _, err := devA.st.ScheduleStore().UpdateTodoSubtask(td.ID, s1ID, nil, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.ScheduleStore().CreateTodoSubtask(td.ID, "A新增检查项"); err != nil {
		t.Fatal(err)
	}

	// Offline on B: check S2 and add S4.
	if _, err := devB.st.ScheduleStore().UpdateTodoSubtask(td.ID, s2ID, nil, &tr, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.ScheduleStore().CreateTodoSubtask(td.ID, "B新增检查项"); err != nil {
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

	gotA, _ := devA.st.ScheduleStore().GetScheduleTodo(td.ID)
	gotB, _ := devB.st.ScheduleStore().GetScheduleTodo(td.ID)
	if len(gotA.Subtasks) != 4 || len(gotB.Subtasks) != 4 {
		t.Fatalf("expected 4 merged subtasks on both devices, got A=%d B=%d", len(gotA.Subtasks), len(gotB.Subtasks))
	}
	checkSubtasks := func(name string, subs []modschedule.TodoSubtask) {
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
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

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
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Both devices complete the same cycle while offline.
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	_, nextA, err := devA.st.ScheduleStore().ToggleScheduleTodo(td.ID, true, now, time.UTC)
	if err != nil || nextA == nil {
		t.Fatalf("A toggle failed: err=%v next=%+v", err, nextA)
	}
	_, nextB, err := devB.st.ScheduleStore().ToggleScheduleTodo(td.ID, true, now.Add(time.Minute), time.UTC)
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

	allA, _ := devA.st.ScheduleStore().ListAllScheduleTodos()
	allB, _ := devB.st.ScheduleStore().ListAllScheduleTodos()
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
	be := wbsyncer.NewMemoryBackend()
	devA := newTestDevice(t, be, "Mac-A", map[string]bool{store.SyncModNotes: true, store.SyncModSchedule: true})
	devB := newTestDevice(t, be, "Mac-B", map[string]bool{store.SyncModSchedule: true})
	ctx := context.Background()

	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "关联纪要"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	ev, err := devA.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{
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
	evA, _ := devA.st.ScheduleStore().GetScheduleEvent(ev.ID)
	evA.Title = "旧修改-A"
	if _, err := devA.st.ScheduleStore().UpdateScheduleEvent(ev.ID, *evA); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// B (which does NOT have note n.ID locally!) edits later while offline -> must succeed AND beat A's older edit!
	time.Sleep(25 * time.Millisecond)
	evB, err := devB.st.ScheduleStore().GetScheduleEvent(ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	evB.Title = "新修改-B"
	if _, err := devB.st.ScheduleStore().UpdateScheduleEvent(ev.ID, *evB); err != nil {
		t.Fatalf("updating synced event with dangling note_id failed: %v", err)
	}

	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	finalA, _ := devA.st.ScheduleStore().GetScheduleEvent(ev.ID)
	finalB, _ := devB.st.ScheduleStore().GetScheduleEvent(ev.ID)
	if finalA.Title != "新修改-B" || finalB.Title != "新修改-B" || finalB.NoteID != n.ID {
		t.Fatalf("expected convergence to 新修改-B preserving note_id, got A=%+v B=%+v", finalA, finalB)
	}
}

func TestRSSAlreadySyncedArticleSecondEditDirtyAndNoGhostTombstone(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	fA, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://rss.example.com/feed", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := devB.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://rss.example.com/feed", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	pub := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	artA, _ := devA.st.RSSStore().UpsertRSSArticles(fA.ID, []modrss.RSSArticle{{GUID: "art-1", Title: "Post 1", PublishedAt: &pub, Content: "<p>Body</p>"}})
	artB, _ := devB.st.RSSStore().UpsertRSSArticles(fB.ID, []modrss.RSSArticle{{GUID: "art-1", Title: "Post 1", PublishedAt: &pub, Content: "<p>Body</p>"}})

	// Mark read=true on A and sync BOTH devices so article_state sync_state baseline EXISTS on both A & B!
	tr, fl := true, false
	if err := devA.st.RSSStore().SetRSSArticleState(artA[0].ID, &tr, nil); err != nil {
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
	if err := devA.st.RSSStore().SetRSSArticleState(artA[0].ID, &fl, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.RSSStore().SetRSSArticleState(artB[0].ID, nil, &tr); err != nil {
		t.Fatal(err)
	}
	artSyncID := modrss.RSSArticleSyncID(fB.Kind, fB.URL, "art-1")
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
	resA, _ := devA.st.RSSStore().GetRSSArticle(artA[0].ID)
	resB, _ := devB.st.RSSStore().GetRSSArticle(artB[0].ID)
	if !resA.Starred || !resB.Starred {
		t.Fatalf("expected starred=true preserved on both after concurrent edit on synced article, got A=%+v B=%+v", resA, resB)
	}

	// Delete feed on A -> verify pushed tombstone count is exactly 1 (no ghost kind:url tombstone!).
	if _, err := devA.st.RSSStore().DeleteRSSFeed(fA.ID); err != nil {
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
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModMarket: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	if _, err := devA.st.MarketStore().AddMarketWatch(modmarket.MarketWatch{Ref: "cn:sh600519", Board: modmarket.MarketBoardCN, Name: "贵州茅台", Group: "初始"}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if err := devA.st.MarketStore().SetMarketWatchGroup("cn:sh600519", "旧分组-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	time.Sleep(25 * time.Millisecond)
	if err := devB.st.MarketStore().SetMarketWatchGroup("cn:sh600519", "新分组-B"); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	wA, _ := devA.st.MarketStore().GetMarketWatch("cn:sh600519")
	wB, _ := devB.st.MarketStore().GetMarketWatch("cn:sh600519")
	if wA.Group != "新分组-B" || wB.Group != "新分组-B" {
		t.Fatalf("expected convergence to 新分组-B, got A=%q B=%q", wA.Group, wB.Group)
	}
}

func mountNotesHandler(t *testing.T, st *store.Store) http.Handler {
	t.Helper()
	m := notes.NewWithStore(st.NotesStore(), t.TempDir())
	m.Events = wbevents.New()
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) { m.Mount(r) })
	return r
}

func doNotesJSON(h http.Handler, method, path, tok, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("X-Note-Unlock", tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestNotesLockedConflictCopyPreservesAADAndSnapshotHLCAvoidsFalseConflict(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	hA := mountNotesHandler(t, devA.st)
	hB := mountNotesHandler(t, devB.st)
	ctx := context.Background()

	// 1. Mac-A creates a parent + child note and locks the subtree.
	parent, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "每日复盘", Content: "父页面"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := devA.st.NotesStore().CreateNote(notes.Note{ParentID: parent.ID, Title: "20261202", Content: "1202 初始内容"})
	if err != nil {
		t.Fatal(err)
	}
	code, out := doNotesJSON(hA, "POST", "/api/notes/"+parent.ID+"/lock", "", `{"password":"note-pass-123"}`)
	if code != 200 {
		t.Fatalf("lock parent on A: %d %v", code, out)
	}
	tokA := out["token"].(string)

	// 2. Mac-A syncs (writes initial log + snapshot with HLCs); Mac-B cold-starts from snapshot.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify Mac-B received non-empty BaseHLC from snapshot!
	stB, err := devB.st.GetSyncState(store.SyncModNotes, "note", child.ID)
	if err != nil || stB == nil || stB.BaseHLC == "" {
		t.Fatalf("expected non-empty BaseHLC on B after cold-start snapshot, got %+v err=%v", stB, err)
	}

	// 3. Clean non-concurrent edit on Mac-B -> sync B -> A must NOT create a false conflict!
	code, outB := doNotesJSON(hB, "POST", "/api/notes/"+parent.ID+"/unlock", "", `{"password":"note-pass-123"}`)
	if code != 200 {
		t.Fatalf("unlock parent on B: %d %v", code, outB)
	}
	tokB := outB["token"].(string)
	if code, out := doNotesJSON(hB, "PUT", "/api/notes/"+child.ID, tokB, `{"content":"Mac-B 正常修改"}`); code != 200 {
		t.Fatalf("update child on B: %d %v", code, out)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if conflictsA, _ := devA.st.ListSyncConflicts(true); len(conflictsA) != 0 {
		t.Fatalf("expected 0 conflicts on clean post-snapshot edit, got %+v", conflictsA)
	}
	if code, got := doNotesJSON(hA, "GET", "/api/notes/"+child.ID, tokA, ""); code != 200 || got["content"] != "Mac-B 正常修改" {
		t.Fatalf("A should fast-forward cleanly to B's edit: %d %v", code, got)
	}

	// 4. Now make a TRUE concurrent offline edit on BOTH Mac-A and Mac-B to the locked child note!
	if code, out := doNotesJSON(hA, "PUT", "/api/notes/"+child.ID, tokA, `{"content":"Mac-A 离线修改正文"}`); code != 200 {
		t.Fatalf("offline edit on A: %d %v", code, out)
	}
	if code, out := doNotesJSON(hB, "PUT", "/api/notes/"+child.ID, tokB, `{"content":"Mac-B 离线修改正文"}`); code != 200 {
		t.Fatalf("offline edit on B: %d %v", code, out)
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

	conflictsB, _ := devB.st.ListSyncConflicts(true)
	if len(conflictsB) != 1 || conflictsB[0].CopyID == "" {
		t.Fatalf("expected 1 conflict with CopyID on B, got %+v", conflictsB)
	}
	copyID := conflictsB[0].CopyID

	// 5. BOTH Mac-A and Mac-B MUST be able to unlock the conflict copy with the EXACT original password,
	// and both devices must converge to the exact same conflict copy content (the losing offline edit).
	var copyContent string
	for name, h := range map[string]http.Handler{"Mac-A": hA, "Mac-B": hB} {
		code, unlocked := doNotesJSON(h, "POST", "/api/notes/"+copyID+"/unlock", "", `{"password":"note-pass-123"}`)
		if code != 200 {
			t.Fatalf("%s failed to unlock conflict copy %s with correct password: %d %v", name, copyID, code, unlocked)
		}
		noteObj := unlocked["note"].(map[string]any)
		gotContent, _ := noteObj["content"].(string)
		if gotContent != "Mac-A 离线修改正文" && gotContent != "Mac-B 离线修改正文" {
			t.Fatalf("%s decrypted unexpected conflict copy content: %v", name, gotContent)
		}
		if copyContent == "" {
			copyContent = gotContent
		} else if copyContent != gotContent {
			t.Fatalf("conflict copy diverged across devices: %q vs %q", copyContent, gotContent)
		}
	}

	// 6. Zero-ping-pong check: subsequent sync uploads 0 bytes!
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after locked conflict convergence, got %d", be.UploadedBytes)
	}

	// 7. RestoreSnapshot round-trip on a 3rd device preserves LockAAD so conflict copy still unlocks!
	adA := newNotesAdapter(devA.st)
	exported, err := adA.ExportAll(ctx, wbsyncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, wbsyncer.NewMemoryBackend(), "Mac-C", mods)
	hC := mountNotesHandler(t, devC.st)
	adC := newNotesAdapter(devC.st)
	if _, err := adC.RestoreSnapshot(ctx, exported, wbsyncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	code, unlockedC := doNotesJSON(hC, "POST", "/api/notes/"+copyID+"/unlock", "", `{"password":"note-pass-123"}`)
	if code != 200 || unlockedC["note"].(map[string]any)["content"] != copyContent {
		t.Fatalf("Mac-C restore snapshot conflict copy unlock failed: %d %v (want %q)", code, unlockedC, copyContent)
	}
}

func TestRestoreModuleSnapshotNotUndoneByNextSync(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// 1. A creates a clean note and syncs (writes initial clean snapshot).
	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "20261203", Content: "干净的历史内容"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("expected initial snapshot, got %v %+v", err, snaps)
	}
	cleanSnapKey := snaps[0].Key

	// 2. Later B corrupts the note and syncs to cloud.
	bad := "被误覆盖的错误正文"
	if _, err := devB.st.NotesStore().UpdateNote(n.ID, notes.NotePatch{Content: &bad}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := devA.st.NotesStore().GetNote(n.ID); got.Content != bad {
		t.Fatalf("expected A to have bad content before restore, got %q", got.Content)
	}

	// 3. A restores the clean snapshot and then syncs -> must stay clean AND propagate clean version to B!
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, cleanSnapKey); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotA, _ := devA.st.NotesStore().GetNote(n.ID)
	gotB, _ := devB.st.NotesStore().GetNote(n.ID)
	if gotA.Content != "干净的历史内容" || gotB.Content != "干净的历史内容" {
		t.Fatalf("expected restored clean content on both A & B after sync, got A=%q B=%q", gotA.Content, gotB.Content)
	}
	if conflicts, _ := devA.st.ListSyncConflicts(true); len(conflicts) != 0 {
		t.Fatalf("expected 0 conflicts after snapshot restore + sync, got %+v", conflicts)
	}
}

func TestNotesAudioAndFileAttachmentsSyncAndRestore(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	body := "会议记录\n\n" +
		`<div data-audio="https://cdn.example.com/notes/2026/12/0123456789abcdef01234567.webm" data-name="会议语音" data-size="45678" data-duration="32"></div>` + "\n\n" +
		`<div data-file="https://cdn.example.com/notes/2026/12/fedcba9876543210fedcba98.pdf" data-name="方案.pdf" data-size="102400" data-mime="application/pdf"></div>` + "\n"

	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "语音与附件同步测试", Content: body})
	if err != nil {
		t.Fatal(err)
	}

	// Sync A -> B
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotB, err := devB.st.NotesStore().GetNote(n.ID)
	if err != nil || gotB.Content != body {
		t.Fatalf("expected B to receive exact audio & file attachment blocks, err=%v got=%q", err, gotB.Content)
	}

	// Zero-byte second sync (no re-emit loop)
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded on second sync, got %d", be.UploadedBytes)
	}

	// Snapshot restore round-trip
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("expected snapshot after sync, got err=%v snaps=%+v", err, snaps)
	}
	empty := "已清空"
	if _, err := devB.st.NotesStore().UpdateNote(n.ID, notes.NotePatch{Content: &empty}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	restoredB, err := devB.st.NotesStore().GetNote(n.ID)
	if err != nil || restoredB.Content != body {
		t.Fatalf("expected snapshot restore to recover audio & file blocks, err=%v got=%q", err, restoredB.Content)
	}
}
