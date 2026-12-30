package adapters_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modcollect "dashbord/modules/collect"
	modrss "dashbord/modules/rss"
)

// readingPayload 接收测试上下文和提供方消息，按公开协议返回消费方类型 T。编码或解码失败时终止，禁止依赖结构体可直接赋值。
func readingPayload[T any](t *testing.T, value any) T {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// newCollectPair 接收测试上下文，返回两台隔离设备和内存后端。设备创建失败时由测试助手终止。
func newCollectPair(t *testing.T) (*testDevice, *testDevice, *syncer.MemoryBackend) {
	t.Helper()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModCollect: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newCollectAdapter(devA.st))
	devB.eng.Register(newCollectAdapter(devB.st))
	return devA, devB, be
}

func runSyncs(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		if _, err := d.eng.RunSync(context.Background(), nil); err != nil {
			t.Fatalf("sync %v", err)
		}
	}
}

func assertZeroSecondSync(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		rep, err := d.eng.RunSync(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := rep.Modules[store.SyncModCollect]; m.Pushed != 0 {
			t.Fatalf("expected 0-byte second sync, got %+v", m)
		}
	}
}

func tagNames(t *testing.T, st *store.Store, it *modcollect.CollectItem) []string {
	t.Helper()
	var out []string
	for _, id := range it.TagIDs {
		tg, err := st.CollectStore().GetCollectTag(id)
		if err != nil {
			out = append(out, "?"+id)
			continue
		}
		out = append(out, modcollect.NormalizeTagName(tg.Name))
	}
	return out
}

func TestCollectBidirectionalCRUDAndZeroByteResync(t *testing.T) {
	devA, devB, _ := newCollectPair(t)

	link, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{
		Kind: "link", URL: "https://Example.com/post/?utm_source=x&b=2&a=1#frag", Title: "A post",
		Note: "值得再看", Tags: []string{"Go", "阅读"}, Meta: map[string]any{"site": "Example", "cover": "https://example.com/c.png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if link.URLNorm != "https://example.com/post?a=1&b=2" {
		t.Fatalf("url_norm = %q", link.URLNorm)
	}
	if err := devA.st.CollectStore().SaveCollectSnapshot(link.ID, "<p>正文快照</p>"); err != nil {
		t.Fatal(err)
	}
	text, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{
		Kind: "text", Content: "人生苦短", SourceLabel: "《某书》",
	})
	if err != nil {
		t.Fatal(err)
	}
	// File metadata syncs, content does not.
	sha := strings.Repeat("ab", 32)
	if err := devA.st.CollectStore().RegisterCollectBlob(modcollect.CollectBlob{SHA256: sha, Name: "paper.pdf", MIME: "application/pdf", Size: 1234}); err != nil {
		t.Fatal(err)
	}
	file, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "file", FileSHA256: sha, Meta: map[string]any{"origin_device": "Mac-A"}})
	if err != nil {
		t.Fatal(err)
	}

	runSyncs(t, devA, devB)

	gotB, err := devB.st.CollectStore().GetCollectItem(link.ID)
	if err != nil || gotB.Note != "值得再看" || len(gotB.TagIDs) != 2 || !gotB.HasSnapshot || gotB.Meta["site"] != "Example" {
		t.Fatalf("link on B: %+v err=%v", gotB, err)
	}
	if html, _ := devB.st.CollectStore().GetCollectSnapshot(link.ID); html != "<p>正文快照</p>" {
		t.Fatalf("snapshot on B: %q", html)
	}
	if _, err := devB.st.CollectStore().GetCollectItem(text.ID); err != nil {
		t.Fatalf("text on B: %v", err)
	}
	fB, err := devB.st.CollectStore().GetCollectItem(file.ID)
	if err != nil || fB.File == nil || fB.File.Name != "paper.pdf" || fB.File.Local {
		t.Fatalf("file metadata on B: %+v err=%v", fB, err)
	}
	if tags, _ := devB.st.CollectStore().ListCollectTags(); len(tags) != 2 {
		t.Fatalf("tags on B: %+v", tags)
	}
	// FTS works on B for synced data (Chinese substring).
	if res, _, _ := devB.st.CollectStore().ListCollectItems(modcollect.CollectFilter{Q: "值得再"}); len(res) != 1 || res[0].ID != link.ID {
		t.Fatalf("fts on B: %+v", res)
	}

	assertZeroSecondSync(t, devA, devB)

	// B edits and deletes; A receives.
	title := "Renamed"
	if _, err := devB.st.CollectStore().UpdateCollectItem(link.ID, modcollect.CollectItemPatch{Title: &title, RemoveTags: []string{modcollect.CollectTagID("go")}}); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.CollectStore().DeleteCollectItem(text.ID); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devB, devA)
	gotA, _ := devA.st.CollectStore().GetCollectItem(link.ID)
	if gotA.Title != "Renamed" || len(gotA.TagIDs) != 1 {
		t.Fatalf("edit on A: %+v", gotA)
	}
	if _, err := devA.st.CollectStore().GetCollectItem(text.ID); err == nil {
		t.Fatal("deleted text item still on A")
	}
	assertZeroSecondSync(t, devA, devB)

	// Tag delete removes links on both sides, keeps items.
	if err := devA.st.CollectStore().DeleteCollectTag(modcollect.CollectTagID("阅读")); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)
	if it, _ := devB.st.CollectStore().GetCollectItem(link.ID); it == nil || len(it.TagIDs) != 0 {
		t.Fatalf("tag delete on B: %+v", it)
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectFieldLevelAndTagSetMerge(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	it, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: "https://go.dev", Title: "Go", Tags: []string{"z"}})
	if err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)

	// Offline: A edits note + adds tag x; B edits title + adds y + removes z.
	note := "A 的备注"
	if _, err := devA.st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Note: &note, AddTags: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	title := "B 的标题"
	if _, err := devB.st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Title: &title, AddTags: []string{"y"}, RemoveTags: []string{modcollect.CollectTagID("z")}}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA, devB)

	for _, d := range []*testDevice{devA, devB} {
		got, _ := d.st.CollectStore().GetCollectItem(it.ID)
		names := strings.Join(tagNames(t, d.st, got), ",")
		if got.Note != note || got.Title != title || names != strings.Join(sortedNames("x", "y"), ",") {
			t.Fatalf("merged item: note=%q title=%q tags=%s", got.Note, got.Title, names)
		}
	}
	assertZeroSecondSync(t, devA, devB)

	// Both edit the same field: the larger HLC wins.
	n1, n2 := "A 先写", "B 后写"
	if _, err := devA.st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Note: &n1}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := devB.st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Note: &n2}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA, devB)
	ga, _ := devA.st.CollectStore().GetCollectItem(it.ID)
	gb, _ := devB.st.CollectStore().GetCollectItem(it.ID)
	if ga.Note != gb.Note {
		t.Fatalf("diverged: A=%q B=%q", ga.Note, gb.Note)
	}
	assertZeroSecondSync(t, devA, devB)
}

func sortedNames(v ...string) []string {
	out := append([]string(nil), v...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if modcollect.CollectTagID(out[j]) < modcollect.CollectTagID(out[i]) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestCollectDeterministicIDsConvergeOffline(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	src := "rss:" + modrss.RSSArticleSyncID("rss", "https://blog.example/feed", "guid-1")
	in := modcollect.CollectItemInput{Kind: "link", URL: "https://blog.example/p/1", Title: "Post 1", Source: src, SourceLabel: "Blog"}
	a, _, err := devA.st.CollectStore().CreateCollectItem(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := devB.st.CollectStore().CreateCollectItem(in)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatal("source items must share a deterministic ID")
	}
	// Second click returns the existing item.
	if _, existed, _ := devA.st.CollectStore().CreateCollectItem(in); !existed {
		t.Fatal("expected existed=true for repeated source collect")
	}
	if _, err := devA.st.CollectStore().CreateCollectTag("机器学习", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.CollectStore().CreateCollectTag("机器学习 ", ""); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		items, _, _ := d.st.CollectStore().ListCollectItems(modcollect.CollectFilter{})
		tags, _ := d.st.CollectStore().ListCollectTags()
		if len(items) != 1 || len(tags) != 1 {
			t.Fatalf("expected 1 item + 1 tag, got %d items %d tags", len(items), len(tags))
		}
		if cs, _ := d.st.ListSyncConflictsFiltered(true, store.SyncModCollect); len(cs) != 0 {
			t.Fatalf("unexpected conflicts: %+v", cs)
		}
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectDeleteVsEditKeepsEditWithConflict(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	it, _, _ := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: "https://a.example", Title: "x"})
	runSyncs(t, devA, devB)
	if err := devA.st.CollectStore().DeleteCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.CollectStore().PurgeCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	note := "B 离线修改"
	if _, err := devB.st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		got, err := d.st.CollectStore().GetCollectItem(it.ID)
		if err != nil || got.Note != note {
			t.Fatalf("edit must win over delete: %+v err=%v", got, err)
		}
	}
	cs, _ := devB.st.ListSyncConflictsFiltered(true, store.SyncModCollect)
	if len(cs) == 0 {
		t.Fatal("expected a delete_vs_edit conflict record on B")
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectWeakReferences(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	// Source points at an article / note that does not exist on B; derived link to a missing note.
	it, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "text", Content: "摘抄", Source: "note:missing-note-id", Title: "从笔记"})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.CollectStore().AddCollectDerivedNote(it.ID, "missing-derived-note"); err != nil {
		t.Fatal(err)
	}
	// A note on B embeds an item that does not exist anywhere.
	devB.st.CollectStore().RebuildCollectNoteEmbeds("note-b", `<div data-collect="00000000-dead-beef-0000-000000000000"></div>`)
	runSyncs(t, devA, devB)
	got, err := devB.st.CollectStore().GetCollectItem(it.ID)
	if err != nil || got.Source != "note:missing-note-id" || len(got.NoteLinks) != 1 || got.NoteLinks[0].NoteTitle != "" {
		t.Fatalf("weak refs on B: %+v err=%v", got, err)
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectSnapshotRestoreAndDeviceBackup(t *testing.T) {
	devA, _, be := newCollectPair(t)
	ctx := context.Background()
	it, _, _ := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: "https://restore.example", Title: "恢复测试条目", Tags: []string{"备份"}})
	_ = devA.st.CollectStore().SaveCollectSnapshot(it.ID, "<p>快照</p>")
	_ = devA.st.CollectStore().AddCollectDerivedNote(it.ID, "note-1")
	runSyncs(t, devA)

	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModCollect)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no collect snapshot: %v", err)
	}
	_ = devA.st.CollectStore().DeleteCollectItem(it.ID)
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModCollect, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	got, err := devA.st.CollectStore().GetCollectItem(it.ID)
	if err != nil || !got.HasSnapshot || len(got.TagIDs) != 1 || len(got.NoteLinks) != 1 {
		t.Fatalf("snapshot rollback: %+v err=%v", got, err)
	}
	if res, _, _ := devA.st.CollectStore().ListCollectItems(modcollect.CollectFilter{Q: "恢复测试"}); len(res) != 1 {
		t.Fatalf("FTS not rebuilt after restore: %d", len(res))
	}

	bk, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", map[string]bool{store.SyncModCollect: true})
	devC.eng.Register(newCollectAdapter(devC.st))
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModCollect}); err != nil {
		t.Fatal(err)
	}
	gotC, err := devC.st.CollectStore().GetCollectItem(it.ID)
	if err != nil || !gotC.HasSnapshot || len(gotC.TagIDs) != 1 {
		t.Fatalf("device backup restore: %+v err=%v", gotC, err)
	}
	if res, _, _ := devC.st.CollectStore().ListCollectItems(modcollect.CollectFilter{TagName: "备份"}); len(res) != 1 {
		t.Fatalf("tag filter after restore: %d", len(res))
	}
}

func TestCollectRSSMigrationConverges(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	star := func(d *testDevice, guids ...string) {
		f, err := d.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{Kind: "rss", URL: "https://blog.example/feed", Title: "Blog"})
		if err != nil {
			t.Fatal(err)
		}
		var arts []modrss.RSSArticle
		for _, g := range guids {
			arts = append(arts, modrss.RSSArticle{GUID: g, URL: "https://blog.example/" + g, Title: "Post " + g, SortAt: time.Now()})
		}
		if _, err := d.st.RSSStore().UpsertRSSArticles(f.ID, arts); err != nil {
			t.Fatal(err)
		}
		list, _ := d.st.RSSStore().ListRSSArticles(modrss.RSSFilter{FeedID: f.ID})
		yes := true
		for _, a := range list {
			if err := d.st.RSSStore().SetRSSArticleFlags(a.ID, nil, &yes, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	star(devA, "g1", "g2")
	star(devB, "g2", "g3")
	for _, d := range []*testDevice{devA, devB} {
		// What collect does on start through rss.starred_articles.v1.
		for i := 0; i < 2; i++ {
			list, err := d.st.RSSStore().StarredArticles()
			if err != nil {
				t.Fatal(err)
			}
			n, err := d.st.CollectStore().ImportRSSStars(readingPayload[[]modcollect.ReadingStar](t, list))
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 && n != 0 {
				t.Fatal("migration must be idempotent")
			}
		}
		if !d.st.CollectStore().RSSStarsMigrated() {
			t.Fatal("migration not marked done")
		}
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		items, _, _ := d.st.CollectStore().ListCollectItems(modcollect.CollectFilter{Source: "rss"})
		if len(items) != 3 {
			t.Fatalf("expected 3 deduplicated rss collects, got %d", len(items))
		}
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectRSSExcerptSyncAndCoexistence(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	ctx := context.Background()

	// Device A has the RSS feed and article; Device B does not (cross-module weak reference).
	f, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{Kind: "rss", URL: "https://blog.example/feed", Title: "Blog"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := devA.st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{
		{GUID: "excerpt-g1", URL: "https://blog.example/p/excerpt", Title: "深度阅读文章", SortAt: time.Now()},
	})
	if err != nil || len(added) != 1 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	aid := added[0].ID

	// Create two excerpts and also collect the whole article on Device A.
	message, err := devA.st.RSSStore().ArticleRef(aid, false)
	if err != nil {
		t.Fatal(err)
	}
	ref := readingPayload[*modcollect.ReadingArticle](t, message)
	in1, err := modcollect.RSSExcerptInput(*ref, "第一段划词摘抄")
	if err != nil {
		t.Fatal(err)
	}
	ex1, _, err := devA.st.CollectStore().CreateCollectItem(in1)
	if err != nil {
		t.Fatal(err)
	}
	in2, err := modcollect.RSSExcerptInput(*ref, "第二段划词摘抄")
	if err != nil {
		t.Fatal(err)
	}
	ex2, _, err := devA.st.CollectStore().CreateCollectItem(in2)
	if err != nil {
		t.Fatal(err)
	}
	artIn := modcollect.RSSArticleInput(*ref)
	art, _, err := devA.st.CollectStore().CreateCollectItem(artIn)
	if err != nil {
		t.Fatal(err)
	}

	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		items, _, err := d.st.CollectStore().ListCollectItems(modcollect.CollectFilter{Source: "rss"})
		if err != nil || len(items) != 3 {
			t.Fatalf("expected 3 rss items (1 article + 2 excerpts), got %d err=%v", len(items), err)
		}
		got1, err := d.st.CollectStore().GetCollectItem(ex1.ID)
		if err != nil || got1.Kind != modcollect.CollectKindText || got1.Content != "第一段划词摘抄" || got1.Source != art.Source {
			t.Fatalf("ex1 on device: %+v err=%v", got1, err)
		}
		got2, err := d.st.CollectStore().GetCollectItem(ex2.ID)
		if err != nil || got2.Kind != modcollect.CollectKindText || got2.Content != "第二段划词摘抄" {
			t.Fatalf("ex2 on device: %+v err=%v", got2, err)
		}
		if cs, _ := d.st.ListSyncConflictsFiltered(true, store.SyncModCollect); len(cs) != 0 {
			t.Fatalf("unexpected conflicts: %+v", cs)
		}
	}
	assertZeroSecondSync(t, devA, devB)

	// Offline concurrent edits on excerpt 1 (note on B, tags on A) must merge without conflict.
	note := "B 补充的读后感"
	if _, err := devB.st.CollectStore().UpdateCollectItem(ex1.ID, modcollect.CollectItemPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.CollectStore().UpdateCollectItem(ex1.ID, modcollect.CollectItemPatch{AddTags: []string{"金句"}}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		got, err := d.st.CollectStore().GetCollectItem(ex1.ID)
		if err != nil || got.Note != note || len(got.TagIDs) != 1 {
			t.Fatalf("merged excerpt: %+v err=%v", got, err)
		}
	}
	assertZeroSecondSync(t, devA, devB)

	// Snapshot restore preserves all excerpts and the whole article.
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModCollect)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no snapshot: %v", err)
	}
	_ = devA.st.CollectStore().DeleteCollectItem(ex2.ID)
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModCollect, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if got, err := devA.st.CollectStore().GetCollectItem(ex2.ID); err != nil || got.Content != "第二段划词摘抄" {
		t.Fatalf("restored excerpt: %+v err=%v", got, err)
	}
}

func TestCollectTrashSync(t *testing.T) {
	devA, devB, be := newCollectPair(t)
	ctx := context.Background()
	mk := func(u string) string {
		it, _, err := devA.st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: u, Title: u, Tags: []string{"t"}})
		if err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	moved, edited := mk("https://a.example/1"), mk("https://a.example/2")
	_ = devA.st.CollectStore().SaveCollectSnapshot(moved, "<p>正文</p>")
	runSyncs(t, devA, devB)
	trashed := func(d *testDevice) map[string]modcollect.CollectItem {
		t.Helper()
		res, _, err := d.st.CollectStore().ListCollectTrash("", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]modcollect.CollectItem{}
		for _, it := range res {
			out[it.ID] = it
		}
		return out
	}

	// Trash on A reaches B; an offline edit on B is kept inside the bin.
	_ = devA.st.CollectStore().DeleteCollectItem(moved)
	_ = devA.st.CollectStore().DeleteCollectItem(edited)
	note := "B 离线修改"
	if _, err := devB.st.CollectStore().UpdateCollectItem(edited, modcollect.CollectItemPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		got := trashed(d)
		if len(got) != 2 || got[edited].Note != note || !got[moved].HasSnapshot {
			t.Fatalf("trash: %+v", got)
		}
	}
	assertZeroSecondSync(t, devA, devB)

	// The bin survives a module rollback (export → change → restore) and a device backup.
	ad := newCollectAdapter(devA.st)
	records, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_ = devA.st.CollectStore().RestoreCollectItem(moved)
	if _, err := ad.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if len(trashed(devA)) != 2 {
		t.Fatal("rollback lost the recycle bin state")
	}
	bk, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", map[string]bool{store.SyncModCollect: true})
	devC.eng.Register(newCollectAdapter(devC.st))
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModCollect}); err != nil {
		t.Fatal(err)
	}
	if len(trashed(devC)) != 2 {
		t.Fatal("device backup lost the recycle bin state")
	}
	runSyncs(t, devA, devB, devA)

	// Restore on B and purge on A propagate.
	if err := devB.st.CollectStore().RestoreCollectItem(moved); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.CollectStore().PurgeCollectItem(edited); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA)
	for _, d := range []*testDevice{devA, devB} {
		if it, err := d.st.CollectStore().GetCollectItem(moved); err != nil || !it.HasSnapshot || len(it.TagIDs) != 1 {
			t.Fatalf("restored item: %+v %v", it, err)
		}
		if n := len(trashed(d)); n != 0 {
			t.Fatalf("purged item left: %d", n)
		}
	}
	assertZeroSecondSync(t, devA, devB)
}

func TestCollectImportConvergesOffline(t *testing.T) {
	devA, devB, _ := newCollectPair(t)
	in := []modcollect.CollectImportItem{
		{URL: "https://a.example/1", Title: "一", Tags: []string{"开发"}, CreatedAt: time.Unix(1600000000, 0)},
		{URL: "https://a.example/2", Title: "二"}, // no date: each device falls back to its own clock
	}
	for _, d := range []*testDevice{devA, devB} {
		if res, err := d.st.CollectStore().ImportCollectItems(in, false); err != nil || res.Imported != 2 {
			t.Fatalf("import: %+v %v", res, err)
		}
	}
	runSyncs(t, devA, devB, devA, devB)
	for _, d := range []*testDevice{devA, devB} {
		res, _, _ := d.st.CollectStore().ListCollectItems(modcollect.CollectFilter{})
		if len(res) != 2 {
			t.Fatalf("items after sync: %d", len(res))
		}
	}
	assertZeroSecondSync(t, devA, devB)
}
