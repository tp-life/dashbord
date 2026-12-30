package store_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	modcollect "dashbord/modules/collect"
	modrss "dashbord/modules/rss"
	"encoding/json"
)

func TestNormalizeCollectURL(t *testing.T) {
	cases := map[string]string{
		"https://WWW.Example.com/a/b/?utm_source=x&utm_medium=y&b=2&a=1#top": "https://example.com/a/b?a=1&b=2",
		"http://example.com/":       "https://example.com",
		"https://example.com:443/x": "https://example.com/x",
		"https://www.bilibili.com/video/BV1xx/?spm_id_from=333&vd_source=abc": "https://bilibili.com/video/BV1xx",
		"https://m.youtube.com/watch?v=abc&si=zzz":                            "https://youtube.com/watch?v=abc",
	}
	for in, want := range cases {
		if got := modcollect.NormalizeCollectURL(in); got != want {
			t.Errorf("NormalizeCollectURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeTagNameAndID(t *testing.T) {
	if got := modcollect.NormalizeTagName("  ＧＯ　Lang "); got != "go lang" {
		t.Fatalf("got %q", got)
	}
	if modcollect.CollectTagID("#Go") != modcollect.CollectTagID("go") {
		t.Fatal("tag IDs must ignore case and #")
	}
}

func TestCollectStoreLifecycle(t *testing.T) {
	st := openTestStore(t)
	// Validation: text needs provenance; note ≤ 500 chars.
	if _, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "text", Content: "无出处"}); err == nil {
		t.Fatal("text without source must fail")
	}
	if _, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: "https://x.dev", Note: strings.Repeat("字", 501)}); err == nil {
		t.Fatal("note over 500 runes must fail")
	}
	it, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: "https://x.dev/?utm_source=a", Title: "深度学习入门教程", Tags: []string{"AI"}})
	if err != nil {
		t.Fatal(err)
	}
	if dup, _ := st.CollectStore().FindCollectByURL("https://www.x.dev"); len(dup) != 1 || dup[0].ID != it.ID {
		t.Fatalf("duplicate lookup: %+v", dup)
	}
	if res, _, _ := st.CollectStore().ListCollectItems(modcollect.CollectFilter{Q: "学习入"}); len(res) != 1 {
		t.Fatalf("trigram FTS: %d", len(res))
	}
	if res, _, _ := st.CollectStore().ListCollectItems(modcollect.CollectFilter{Q: "深度"}); len(res) != 1 {
		t.Fatalf("short query LIKE fallback: %d", len(res))
	}
	var f modcollect.CollectFilter
	modcollect.ParseCollectQuery("tag:ai kind:link site:x.dev", &f)
	if res, _, _ := st.CollectStore().ListCollectItems(f); len(res) != 1 {
		t.Fatalf("prefix query: %+v %d", f, len(res))
	}
	_ = st.CollectStore().SaveCollectSnapshot(it.ID, "<p>body</p>")
	_ = st.CollectStore().AddCollectDerivedNote(it.ID, "n1")
	if err := st.CollectStore().PurgeCollectItem(it.ID); !errors.Is(err, modcollect.ErrNotFound) {
		t.Fatalf("active items must go through the bin first: %v", err)
	}
	if err := st.CollectStore().DeleteCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.CollectStore().PurgeCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if html, _ := st.CollectStore().GetCollectSnapshot(it.ID); html != "" {
		t.Fatal("snapshot not removed with item")
	}
	if links, _ := st.CollectStore().ListCollectNoteLinks(it.ID); len(links) != 0 {
		t.Fatal("note links not removed with item")
	}
	if res, _, _ := st.CollectStore().ListCollectItems(modcollect.CollectFilter{Q: "学习入"}); len(res) != 0 {
		t.Fatal("fts row not removed")
	}
	// Tags survive item deletion; renaming to an existing name conflicts.
	other, _ := st.CollectStore().CreateCollectTag("ML", "")
	name := "ai"
	if _, err := st.CollectStore().UpdateCollectTag(other.ID, modcollect.CollectTagPatch{Name: &name}); err != modcollect.ErrCollectTagTaken {
		t.Fatalf("expected ErrCollectTagTaken, got %v", err)
	}
	if _, err := st.CollectStore().MergeCollectTag(other.ID, modcollect.CollectTagID("ai")); err != nil {
		t.Fatal(err)
	}
	// Blob reference counting.
	sha := strings.Repeat("cd", 32)
	_ = st.CollectStore().RegisterCollectBlob(modcollect.CollectBlob{SHA256: sha, Name: "a.bin", Size: 3})
	f2, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "file", FileSHA256: sha})
	if err != nil || f2.Title != "a.bin" {
		t.Fatalf("file item: %+v %v", f2, err)
	}
	if !st.CollectStore().CollectBlobReferenced(sha) {
		t.Fatal("blob should be referenced")
	}
	_ = st.CollectStore().DeleteCollectItem(f2.ID)
	if !st.CollectStore().CollectBlobReferenced(sha) {
		t.Fatal("a trashed item must keep its file")
	}
	_ = st.CollectStore().PurgeCollectItem(f2.ID)
	if st.CollectStore().CollectBlobReferenced(sha) {
		t.Fatal("blob should be unreferenced")
	}
	// Embeds index.
	st.CollectStore().RebuildCollectNoteEmbeds("note-x", `a <div data-collect="abcdefgh-1234"></div>`)
	if ids := modcollect.CollectIDsInMarkdown(`<div data-collect="abcdefgh-1234"></div>`); len(ids) != 1 {
		t.Fatal("embed parse")
	}
}

// articleSource 接收测试上下文、宿主仓储和文章号，按协议序列化后返回收藏来源键及消费方消息。读取或解码失败时终止。
func articleSource(t *testing.T, st *store.Store, aid string) (string, *modcollect.ReadingArticle) {
	t.Helper()
	ref, err := st.RSSStore().ArticleRef(aid, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	var article modcollect.ReadingArticle
	if err = json.Unmarshal(raw, &article); err != nil {
		t.Fatal(err)
	}
	return modcollect.CollectRSSSource(article.FeedKind, article.FeedURL, article.GUID), &article
}

// findArticle resolves an "rss:<natural id>" collect source to the local article like collect does
// through rss.find_article.v1.
func findArticle(st *store.Store, src, link, title string) (string, error) {
	syncID, ok := strings.CutPrefix(src, "rss:")
	if !ok || syncID == "" {
		return "", modcollect.ErrNotFound
	}
	id, err := st.RSSStore().FindArticleBySyncID(syncID, link, title)
	if err == nil && id == "" {
		err = modcollect.ErrNotFound
	}
	return id, err
}

func TestRSSArticleForCollectSource(t *testing.T) {
	st := openTestStore(t)
	f, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/feed.xml", Title: "Ex"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{
		{GUID: "a", URL: "https://example.com/a", Title: "文章A"},
		{GUID: "b", URL: "https://example.com/b", Title: "文章B"},
	})
	if err != nil || len(added) != 2 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	var aid string
	for _, a := range added {
		if a.GUID == "b" {
			aid = a.ID
		}
	}
	src, ref := articleSource(t, st, aid)
	if src != "rss:"+ref.SyncID {
		t.Fatalf("collect source %q does not carry the article's sync ID %q", src, ref.SyncID)
	}
	// By URL / title candidates.
	if got, err := findArticle(st, src, "https://example.com/b", ""); err != nil || got != aid {
		t.Fatalf("by url: %q %v", got, err)
	}
	// Edited title and missing URL fall back to the full scan.
	if got, err := findArticle(st, src, "", "改过的标题"); err != nil || got != aid {
		t.Fatalf("full scan: %q %v", got, err)
	}
	if _, err := findArticle(st, "rss:00000000-0000-0000-0000-000000000000", "", ""); err == nil {
		t.Fatal("unknown source must be ErrNotFound")
	}
	if _, err := findArticle(st, "note:x", "", ""); err == nil {
		t.Fatal("non-rss source must be ErrNotFound")
	}
}

func TestRSSArticleExcerptCollect(t *testing.T) {
	st := openTestStore(t)
	f, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/feed.xml", Title: "示例周刊"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{
		{GUID: "g1", URL: "https://example.com/p1", Title: "Original Title", TitleZh: "中文标题", Author: "Alice"},
	})
	if err != nil || len(added) != 1 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	aid := added[0].ID
	src, ref := articleSource(t, st, aid)
	if _, err := modcollect.RSSExcerptInput(*ref, "   "); err == nil {
		t.Fatal("blank excerpt must fail")
	}

	in1, err := modcollect.RSSExcerptInput(*ref, "第一段摘抄")
	if err != nil {
		t.Fatal(err)
	}
	ex1, existed, err := st.CollectStore().CreateCollectItem(in1)
	if err != nil || existed {
		t.Fatalf("create ex1: %v existed=%v", err, existed)
	}
	if ex1.Kind != modcollect.CollectKindText || ex1.Source != src || ex1.Title != "中文标题" || ex1.SourceLabel != "中文标题 · 示例周刊" || ex1.URL != "https://example.com/p1" {
		t.Fatalf("ex1 fields: %+v", ex1)
	}

	in2, err := modcollect.RSSExcerptInput(*ref, "第二段摘抄")
	if err != nil {
		t.Fatal(err)
	}
	ex2, existed, err := st.CollectStore().CreateCollectItem(in2)
	if err != nil || existed {
		t.Fatalf("create ex2: %v existed=%v", err, existed)
	}
	if ex1.ID == ex2.ID || ex1.ID == modcollect.CollectSourceItemID(src) || ex2.ID == modcollect.CollectSourceItemID(src) {
		t.Fatalf("excerpts must have distinct random IDs: ex1=%s ex2=%s det=%s", ex1.ID, ex2.ID, modcollect.CollectSourceItemID(src))
	}

	// Only excerpts exist: whole-article lookup must still report uncollected.
	if found, err := st.CollectStore().LookupCollectSources([]string{src}); err != nil || len(found) != 0 {
		t.Fatalf("excerpts must not mark article collected: %+v err=%v", found, err)
	}
	// Back-navigation to the local article still resolves from the excerpt.
	if got, err := findArticle(st, ex1.Source, ex1.URL, ex1.Title); err != nil || got != aid {
		t.Fatalf("resolve article from excerpt: %q err=%v", got, err)
	}

	// Collecting the whole article afterwards must succeed without colliding with excerpts.
	artIn := modcollect.RSSArticleInput(*ref)
	artItem, existed, err := st.CollectStore().CreateCollectItem(artIn)
	if err != nil || existed {
		t.Fatalf("collect whole article: %v existed=%v", err, existed)
	}
	if artItem.ID != modcollect.CollectSourceItemID(src) {
		t.Fatalf("whole article ID = %s, want %s", artItem.ID, modcollect.CollectSourceItemID(src))
	}
	if found, err := st.CollectStore().LookupCollectSources([]string{src}); err != nil || found[src] != artItem.ID {
		t.Fatalf("lookup after article collect: %+v err=%v", found, err)
	}
	if items, _, err := st.CollectStore().ListCollectItems(modcollect.CollectFilter{Source: "rss"}); err != nil || len(items) != 3 {
		t.Fatalf("rss collect items: len=%d err=%v", len(items), err)
	}
}

func TestCollectSearchQueries(t *testing.T) {
	st := openTestStore(t)
	add := func(url, title string, tags ...string) {
		t.Helper()
		if _, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: url, Title: title, Tags: tags}); err != nil {
			t.Fatal(err)
		}
	}
	add("https://react.dev/hooks", "React state and Hooks")
	add("https://github.com/facebook/react", "React hooks source", "Machine Learning")
	add("https://gist.github.com/x", "Gist Go 教程", "ML")
	add("https://github.com.cn/x", `C:\temp 100%`)
	add("https://other.dev/go?u=a.github.com", "Other")
	for q, want := range map[string]int{
		"react hooks":              2, // words need not be adjacent
		`"react hooks"`:            1, // a quoted phrase does
		"hooks react source":       1,
		"gist go":                  1, // long + short word
		"go 教程":                    1,
		"0%":                       1,
		`:\`:                       1,
		`"unclosed`:                0,
		"site:github.com":          2, // not github.com.cn, not a query string
		"site:www.github.com":      2,
		"site:github.com/face":     1,
		"site:github.com react":    1,
		`tag:"machine learning"`:   1,
		`tag:ml`:                   1,
		`tag:"machine learning" x`: 0,
	} {
		var f modcollect.CollectFilter
		modcollect.ParseCollectQuery(q, &f)
		res, _, err := st.CollectStore().ListCollectItems(f)
		if err != nil || len(res) != want {
			t.Errorf("%s: got %d want %d (%v)", q, len(res), want, err)
		}
	}
}

func TestCollectTrash(t *testing.T) {
	st := openTestStore(t)
	in := modcollect.CollectItemInput{Kind: "link", URL: "https://t.dev/a", Title: "回收站条目", Source: "hot:1", Tags: []string{"x"}}
	it, _, err := st.CollectStore().CreateCollectItem(in)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.CollectStore().SaveCollectSnapshot(it.ID, "<p>body</p>")
	if err := st.CollectStore().DeleteCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	// Hidden from every ordinary read, and read-only.
	if _, err := st.CollectStore().GetCollectItem(it.ID); !errors.Is(err, modcollect.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	for _, f := range []modcollect.CollectFilter{{}, {Archived: "all"}, {Q: "回收站"}, {TagName: "x"}} {
		if res, _, _ := st.CollectStore().ListCollectItems(f); len(res) != 0 {
			t.Fatalf("listed with %+v", f)
		}
	}
	title := "y"
	if _, err := st.CollectStore().UpdateCollectItem(it.ID, modcollect.CollectItemPatch{Title: &title}); !errors.Is(err, modcollect.ErrNotFound) {
		t.Fatalf("update: %v", err)
	}
	if d, _ := st.CollectStore().FindCollectByURL(in.URL); len(d) != 0 {
		t.Fatal("duplicate lookup sees the bin")
	}
	if l, _ := st.CollectStore().LookupCollectSources([]string{"hot:1"}); len(l) != 0 {
		t.Fatal("source lookup sees the bin")
	}
	if ids, _ := st.CollectStore().CollectReviewIDs(time.Now()); len(ids) != 0 {
		t.Fatal("review sees the bin")
	}
	if tags, _ := st.CollectStore().ListCollectTags(); len(tags) != 1 || tags[0].Count != 0 {
		t.Fatalf("tag count: %+v", tags)
	}
	if c, _ := st.CollectStore().CountCollect(); c.All != 0 || c.Trash != 1 {
		t.Fatalf("counts: %+v", c)
	}
	if res, _, _ := st.CollectStore().ListCollectTrash("回收站", "", 0); len(res) != 1 || res[0].DeletedAt == nil || !res[0].HasSnapshot {
		t.Fatalf("trash: %+v", res)
	}
	// Restore brings everything back.
	if err := st.CollectStore().RestoreCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := st.CollectStore().GetCollectItem(it.ID); err != nil || !got.HasSnapshot || len(got.TagIDs) != 1 {
		t.Fatalf("restored: %+v %v", got, err)
	}
	// Collecting the same source again restores it and adds the new tags.
	_ = st.CollectStore().DeleteCollectItem(it.ID)
	in.Tags, in.Note = []string{"z"}, "再次收藏"
	got, existed, err := st.CollectStore().CreateCollectItem(in)
	if err != nil || existed || got.ID != it.ID || len(got.TagIDs) != 2 || got.Note != "再次收藏" {
		t.Fatalf("recollect: %+v %v %v", got, existed, err)
	}
	// Only expired items are purged automatically.
	_ = st.CollectStore().DeleteCollectItem(it.ID)
	if n, _ := st.CollectStore().PurgeCollectTrash(time.Now().AddDate(0, 0, -30)); n != 0 {
		t.Fatal("purged too early")
	}
	if n, _ := st.CollectStore().PurgeCollectTrash(time.Now().Add(time.Minute)); n != 1 {
		t.Fatal("expired item kept")
	}
}

func TestCollectSnapshotSearchAndFilters(t *testing.T) {
	st := openTestStore(t)
	mk := func(u, title string) string {
		it, _, err := st.CollectStore().CreateCollectItem(modcollect.CollectItemInput{Kind: "link", URL: u, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	a, b := mk("https://s.dev/a", "第一篇"), mk("https://s.dev/b", "第二篇")
	count := func(f modcollect.CollectFilter) int {
		t.Helper()
		res, _, err := st.CollectStore().ListCollectItems(f)
		if err != nil {
			t.Fatal(err)
		}
		return len(res)
	}
	if err := st.CollectStore().SaveCollectSnapshot(a, "<h1>分布式</h1><p>Con<b>sensus</b> 与共识算法</p><script>secretword</script>"); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		"consensus": 1, "共识": 1, "共识算法": 1, "第一篇 consensus": 1, "第二篇 consensus": 0, "secretword": 0, "分布式Con": 0,
	} {
		if n := count(modcollect.CollectFilter{Q: q}); n != want {
			t.Errorf("%s: %d want %d", q, n, want)
		}
	}
	// Re-saving replaces the old text; removing the snapshot removes it.
	_ = st.CollectStore().SaveCollectSnapshot(a, "<p>paxos</p>")
	if count(modcollect.CollectFilter{Q: "consensus"}) != 0 || count(modcollect.CollectFilter{Q: "paxos"}) != 1 {
		t.Fatal("index not updated")
	}
	if count(modcollect.CollectFilter{NoSnap: true}) != 1 {
		t.Fatal("no-snapshot filter")
	}
	_ = st.CollectStore().SaveCollectSnapshot(a, "")
	if count(modcollect.CollectFilter{Q: "paxos"}) != 0 || count(modcollect.CollectFilter{Q: "ax"}) != 0 {
		t.Fatal("text kept after removing the snapshot")
	}

	// Link results follow the link they were made for.
	targets, err := st.CollectStore().CollectLinkTargets()
	if err != nil || len(targets) != 2 {
		t.Fatalf("targets: %+v %v", targets, err)
	}
	for _, x := range targets {
		_ = st.CollectStore().SaveCollectLinkCheck(x, modcollect.CollectLinkDead, 404)
	}
	if count(modcollect.CollectFilter{Link: "dead"}) != 2 {
		t.Fatal("dead filter")
	}
	u := "https://s.dev/moved"
	if it, err := st.CollectStore().UpdateCollectItem(b, modcollect.CollectItemPatch{URL: &u}); err != nil || it.LinkStatus != "" {
		t.Fatalf("stale result kept: %+v %v", it, err)
	}
	if sum, _ := st.CollectStore().CollectLinkSummary(); sum.Dead != 1 || count(modcollect.CollectFilter{Link: "dead"}) != 1 {
		t.Fatalf("summary: %+v", sum)
	}
}
