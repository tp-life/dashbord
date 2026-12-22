package store_test

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/store"
	modrss "github.com/tp-life/dashbord/modules/rss"
)

func TestRSSFeedsAndArticles(t *testing.T) {
	st := openTestStore(t)
	f, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/feed.xml", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/feed.xml"}); !errors.Is(err, modrss.ErrFeedExists) {
		t.Fatalf("duplicate feed: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	future := time.Now().Add(240 * time.Hour)
	added, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{
		{GUID: "a", Title: "旧文章", PublishedAt: &old, Content: "<p>A</p>"},
		{GUID: "b", Title: "未来日期", PublishedAt: &future},
		{GUID: "", Title: "no guid is skipped"},
	})
	if err != nil || len(added) != 2 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	if !added[1].SortAt.Before(future) {
		t.Fatal("future publish dates must not sort above everything")
	}
	if err := st.RSSStore().SetRSSArticleState(added[0].ID, nil, ptr(true)); err != nil {
		t.Fatal(err)
	}
	// Re-fetch keeps state and does not report the entry as new.
	again, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{{GUID: "a", Title: "旧文章（改）", PublishedAt: &old}})
	if err != nil || len(again) != 0 {
		t.Fatalf("re-upsert: %v %d", err, len(again))
	}
	a, err := st.RSSStore().GetRSSArticle(added[0].ID)
	if err != nil || !a.Starred || a.Title != "旧文章（改）" || a.Content != "<p>A</p>" || a.FeedTitle != "" {
		t.Fatalf("get: %v %+v", err, a)
	}

	feeds, _ := st.RSSStore().ListRSSFeeds()
	if len(feeds) != 1 || feeds[0].Unread != 2 || feeds[0].Total != 2 {
		t.Fatalf("counts: %+v", feeds)
	}
	page1, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Limit: 1})
	page2, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Limit: 1, BeforeAt: page1[0].SortAt, BeforeID: page1[0].ID})
	if len(page1) != 1 || len(page2) != 1 || page1[0].ID == page2[0].ID {
		t.Fatalf("pagination: %+v %+v", page1, page2)
	}
	if l, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Folder: modrss.FolderNone}); len(l) != 0 {
		t.Fatal("folder none")
	}
	if l, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Folder: "技术", Query: "改"}); len(l) != 1 {
		t.Fatal("folder + query")
	}
	if ids, _ := st.RSSStore().MarkRSSRead(modrss.RSSFilter{FeedID: f.ID}); len(ids) != 2 {
		t.Fatalf("mark read %v", ids)
	}
	// Read + old + unstarred goes; starred stays.
	if n, err := st.RSSStore().PruneRSS(time.Hour); err != nil || n != 0 {
		t.Fatalf("prune: %v %d", err, n)
	}
	if err := st.RSSStore().SetRSSArticleState(added[0].ID, nil, ptr(false)); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.RSSStore().PruneRSS(time.Hour); n != 1 {
		t.Fatalf("prune unstarred %d", n)
	}
	if err := st.RSSStore().SaveRSSAI(added[1].ID, "translation", "译文", "m"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.RSSStore().DeleteRSSFeed(f.ID); err != nil || n != 1 {
		t.Fatalf("delete: %v %d", err, n)
	}
	if _, err := st.RSSStore().GetRSSAI(added[1].ID, "translation"); !errors.Is(err, modrss.ErrNotFound) {
		t.Fatal("AI cache must cascade")
	}
}

func ptr[T any](v T) *T { return &v }

func TestRSSColdHotLegacyMigrationAndStarredSnapshot(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "dashbord.db")
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}

	// Build a legacy dashbord.db containing inline HTML bodies and rss_article_ai rows.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE rss_feeds (
			id TEXT PRIMARY KEY, kind TEXT NOT NULL DEFAULT 'rss', url TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '', site_url TEXT NOT NULL DEFAULT '', folder TEXT NOT NULL DEFAULT '',
			full_text TEXT NOT NULL DEFAULT 'auto', etag TEXT NOT NULL DEFAULT '', last_modified TEXT NOT NULL DEFAULT '',
			last_fetched_at DATETIME, last_error TEXT NOT NULL DEFAULT '', error_count INTEGER NOT NULL DEFAULT 0,
			next_fetch_at DATETIME, sort_order INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, UNIQUE(kind, url)
		);
		CREATE TABLE rss_articles (
			id TEXT PRIMARY KEY, feed_id TEXT NOT NULL, guid TEXT NOT NULL, url TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '', title_zh TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '',
			published_at DATETIME, sort_at DATETIME NOT NULL, image TEXT NOT NULL DEFAULT '', audio TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '', content TEXT NOT NULL DEFAULT '', full_content TEXT NOT NULL DEFAULT '',
			full_error TEXT NOT NULL DEFAULT '', read INTEGER NOT NULL DEFAULT 0, starred INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL, UNIQUE(feed_id, guid)
		);
		CREATE TABLE rss_article_ai (
			article_id TEXT NOT NULL, kind TEXT NOT NULL, content TEXT NOT NULL,
			model TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, PRIMARY KEY(article_id, kind)
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	bigHTML := "<article><p>" + strings.Repeat("Legacy RSS HTML body content for migration test. ", 24000) + "</p></article>"
	bigFull := "<article><p>" + strings.Repeat("Extracted full web article body content. ", 24000) + "</p></article>"
	bigAI := "## 译文\n" + strings.Repeat("这是一段旧库中的 AI 翻译缓存内容。", 12000)

	_, err = rawDB.Exec(`INSERT INTO rss_feeds (id, url, title, created_at) VALUES ('f1', 'https://example.com/rss', 'Feed 1', ?)`, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO rss_articles (id, feed_id, guid, title, sort_at, content, full_content, starred, created_at) VALUES ('a1', 'f1', 'g1', 'Starred Legacy', ?, ?, ?, 1, ?)`, now, bigHTML, bigFull, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO rss_articles (id, feed_id, guid, title, sort_at, content, starred, created_at) VALUES ('a2', 'f1', 'g2', 'Normal Legacy', ?, ?, 0, ?)`, now, bigHTML, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO rss_article_ai (article_id, kind, content, model, created_at) VALUES ('a1', 'translation', ?, 'gpt-5', ?)`, bigAI, now)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// Open with Store -> should migrate to cache.db and VACUUM dashbord.db.
	st, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	a1, err := st.RSSStore().GetRSSArticle("a1")
	if err != nil || a1.Content != bigHTML || a1.FullContent != bigFull {
		t.Fatalf("starred legacy article lost data: err=%v len(content)=%d len(full)=%d", err, len(a1.Content), len(a1.FullContent))
	}
	a2, err := st.RSSStore().GetRSSArticle("a2")
	if err != nil || a2.Content != bigHTML {
		t.Fatalf("normal legacy article lost data: err=%v len(content)=%d", err, len(a2.Content))
	}
	aiRes, err := st.RSSStore().GetRSSAI("a1", "translation")
	if err != nil || aiRes.Content != bigAI || aiRes.Model != "gpt-5" {
		t.Fatalf("legacy AI cache lost data: err=%v res=%+v", err, aiRes)
	}
	cachePath := st.CacheDBPath()
	_ = st.Close()

	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Size() >= beforeInfo.Size()/2 {
		t.Fatalf("expected dashbord.db to shrink significantly after migration: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}

	// Even if cache.db is completely deleted, starred article content must survive via rss_starred_snapshots.
	_ = os.Remove(cachePath)
	_ = os.Remove(cachePath + "-wal")
	_ = os.Remove(cachePath + "-shm")

	st2, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	a1Again, err := st2.RSSStore().GetRSSArticle("a1")
	if err != nil || a1Again.Content != bigHTML || a1Again.FullContent != bigFull {
		t.Fatalf("starred article must survive cache.db wipe: err=%v len(c)=%d len(f)=%d", err, len(a1Again.Content), len(a1Again.FullContent))
	}
	a2Again, err := st2.RSSStore().GetRSSArticle("a2")
	if err != nil || a2Again.Content != "" {
		t.Fatalf("unstarred article body should be gone after cache.db wipe, metadata kept: err=%v title=%q len(c)=%d", err, a2Again.Title, len(a2Again.Content))
	}
}

func TestRSSPruneDeletesOnlyOldReadAndReclaimsCacheSpace(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "dashbord.db")
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	feed, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/big.xml", Title: "Big"})
	if err != nil {
		t.Fatal(err)
	}

	// Generate incompressible random payloads so cache.db grows clearly on disk.
	makePayload := func(n int) string {
		buf := make([]byte, n)
		_, _ = rand.Read(buf)
		return "<p>" + base64.StdEncoding.EncodeToString(buf) + "</p>"
	}

	oldRead := time.Now().Add(-48 * time.Hour)
	oldUnread := time.Now().Add(-36 * time.Hour)
	oldStarred := time.Now().Add(-96 * time.Hour)
	fresh := time.Now().Add(-5 * time.Minute)

	const readCount = 30
	const unreadCount = 5
	var batch []modrss.RSSArticle
	for i := 0; i < readCount; i++ {
		batch = append(batch, modrss.RSSArticle{
			GUID:        "old-read-" + time.Duration(i).String(),
			Title:       "Old Read",
			PublishedAt: &oldRead,
			Content:     makePayload(24 * 1024),
		})
	}
	for i := 0; i < unreadCount; i++ {
		batch = append(batch, modrss.RSSArticle{
			GUID:        "old-unread-" + time.Duration(i).String(),
			Title:       "Old Unread",
			PublishedAt: &oldUnread,
			Content:     "<p>unread body</p>",
		})
	}
	batch = append(batch,
		modrss.RSSArticle{GUID: "old-starred-read", Title: "Old Starred Read", PublishedAt: &oldStarred, Content: "<p>starred body</p>"},
		modrss.RSSArticle{GUID: "fresh", Title: "Fresh", PublishedAt: &fresh, Content: "<p>fresh body</p>"},
	)
	added, err := st.RSSStore().UpsertRSSArticles(feed.ID, batch)
	if err != nil {
		t.Fatal(err)
	}
	// Mark the first readCount as read; leave the next unreadCount as unread; mark old-starred-read as read+starred.
	for i := 0; i < readCount; i++ {
		if err := st.RSSStore().SetRSSArticleState(added[i].ID, ptr(true), nil); err != nil {
			t.Fatal(err)
		}
	}
	oldReadID := added[0].ID
	oldUnreadID := added[readCount].ID
	oldStarredID := added[readCount+unreadCount].ID
	freshID := added[readCount+unreadCount+1].ID
	if err := st.RSSStore().SetRSSArticleState(oldStarredID, ptr(true), ptr(true)); err != nil {
		t.Fatal(err)
	}
	// Create an orphaned AI cache entry with no corresponding rss_articles row.
	if err := st.RSSStore().SaveRSSAI("nonexistent-article-id", "translation", "orphan", "m"); err != nil {
		t.Fatal(err)
	}

	totalCacheBytes := func(base string) int64 {
		var sum int64
		for _, suffix := range []string{"", "-wal"} {
			if fi, err := os.Stat(base + suffix); err == nil {
				sum += fi.Size()
			}
		}
		return sum
	}
	beforeSize := totalCacheBytes(st.CacheDBPath())

	pruned, err := st.RSSStore().PruneRSS(24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != readCount {
		t.Fatalf("expected %d pruned read articles, got %d", readCount, pruned)
	}

	afterSize := totalCacheBytes(st.CacheDBPath())
	if afterSize >= beforeSize/2 {
		t.Fatalf("expected cache.db (+wal) to shrink via incremental_vacuum: before=%d after=%d", beforeSize, afterSize)
	}

	// Old read unstarred articles must be completely deleted.
	if _, err := st.RSSStore().GetRSSArticle(oldReadID); !errors.Is(err, modrss.ErrNotFound) {
		t.Fatalf("expected old read article deleted, got err=%v", err)
	}

	// Old unread unstarred articles must remain intact with their body.
	unreadArt, err := st.RSSStore().GetRSSArticle(oldUnreadID)
	if err != nil || unreadArt.Read || unreadArt.Content != "<p>unread body</p>" {
		t.Fatalf("expected old unread article kept intact: err=%v art=%+v", err, unreadArt)
	}

	// Orphaned cache row must be removed as well.
	if _, err := st.RSSStore().GetRSSAI("nonexistent-article-id", "translation"); !errors.Is(err, modrss.ErrNotFound) {
		t.Fatalf("expected orphaned AI cache removed, got err=%v", err)
	}

	// Old starred read article must remain intact with its body.
	starredArt, err := st.RSSStore().GetRSSArticle(oldStarredID)
	if err != nil || !starredArt.Starred || !starredArt.Read || starredArt.Content != "<p>starred body</p>" {
		t.Fatalf("old starred read article should remain intact: err=%v art=%+v", err, starredArt)
	}

	// Fresh unread article keeps its body intact.
	freshArt, err := st.RSSStore().GetRSSArticle(freshID)
	if err != nil || freshArt.Content != "<p>fresh body</p>" {
		t.Fatalf("fresh article body should remain intact: err=%v art=%+v", err, freshArt)
	}
}

func TestRSSPruneFeedCapKeepsUnreadAndPrunesRead(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	feed, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/cap.xml", Title: "Cap"})
	if err != nil {
		t.Fatal(err)
	}

	// Insert MaxArticlesFeed+10 recent articles: oldest 5 are unread, next 5 are read, rest are unread.
	total := modrss.MaxArticlesFeed + 10
	base := time.Now().UTC().Add(-time.Hour)
	batch := make([]modrss.RSSArticle, 0, total)
	for i := 0; i < total; i++ {
		pub := base.Add(time.Duration(i) * time.Second)
		batch = append(batch, modrss.RSSArticle{
			GUID:        "cap-" + time.Duration(i).String(),
			Title:       "Cap",
			PublishedAt: &pub,
		})
	}
	added, err := st.RSSStore().UpsertRSSArticles(feed.ID, batch)
	if err != nil {
		t.Fatal(err)
	}
	// Mark indices 5..9 (still ranked > MaxArticlesFeed) as read; leave 0..4 as unread.
	for i := 5; i < 10; i++ {
		if err := st.RSSStore().SetRSSArticleState(added[i].ID, ptr(true), nil); err != nil {
			t.Fatal(err)
		}
	}

	pruned, err := st.RSSStore().PruneRSS(30 * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 5 {
		t.Fatalf("expected only the 5 excess read articles pruned, got %d", pruned)
	}
	for i := 0; i < 5; i++ {
		if _, err := st.RSSStore().GetRSSArticle(added[i].ID); err != nil {
			t.Fatalf("excess unread article %d should not be pruned: %v", i, err)
		}
	}
	for i := 5; i < 10; i++ {
		if _, err := st.RSSStore().GetRSSArticle(added[i].ID); !errors.Is(err, modrss.ErrNotFound) {
			t.Fatalf("excess read article %d should be pruned, got err=%v", i, err)
		}
	}
}

func TestMarkReadMatchesTheListAndUndo(t *testing.T) {
	st := openTestStore(t)
	f, err := st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/mark.xml"})
	if err != nil {
		t.Fatal(err)
	}
	older, newer := time.Now().Add(-72*time.Hour), time.Now().Add(-time.Hour)
	added, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{
		{GUID: "1", Title: "Go 发布", PublishedAt: &older},
		{GUID: "2", Title: "Rust 发布", PublishedAt: &newer},
	})
	if err != nil || len(added) != 2 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	// A search narrows what is marked.
	ids, err := st.RSSStore().MarkRSSRead(modrss.RSSFilter{Query: "Go"})
	if err != nil || len(ids) != 1 || ids[0] != added[0].ID {
		t.Fatalf("search scope: %v %v", err, ids)
	}
	if err := st.RSSStore().SetRSSReadBulk(ids, false); err != nil {
		t.Fatal(err)
	}
	if l, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Unread: true}); len(l) != 2 {
		t.Fatalf("undo: %d unread", len(l))
	}
	// 稍后查看: the first row is the last one added, here the older article; both must be marked.
	for _, id := range []string{added[1].ID, added[0].ID} {
		if err := st.RSSStore().SetRSSArticleFlags(id, nil, nil, ptr(true)); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := st.RSSStore().ListRSSArticles(modrss.RSSFilter{Later: true})
	if ids, _ := st.RSSStore().MarkRSSRead(modrss.RSSFilter{Later: true, BeforeAt: *l[0].LaterAt}); len(ids) != 2 {
		t.Fatalf("later: marked %d", len(ids))
	}
}
