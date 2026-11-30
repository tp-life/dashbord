package store_test

import (
	"errors"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestRSSFeedsAndArticles(t *testing.T) {
	st := openTestStore(t)
	f, err := st.CreateRSSFeed(store.RSSFeed{URL: "https://example.com/feed.xml", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRSSFeed(store.RSSFeed{URL: "https://example.com/feed.xml"}); !errors.Is(err, store.ErrFeedExists) {
		t.Fatalf("duplicate feed: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	future := time.Now().Add(240 * time.Hour)
	added, err := st.UpsertRSSArticles(f.ID, []store.RSSArticle{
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
	if err := st.SetRSSArticleState(added[0].ID, nil, ptr(true)); err != nil {
		t.Fatal(err)
	}
	// Re-fetch keeps state and does not report the entry as new.
	again, err := st.UpsertRSSArticles(f.ID, []store.RSSArticle{{GUID: "a", Title: "旧文章（改）", PublishedAt: &old}})
	if err != nil || len(again) != 0 {
		t.Fatalf("re-upsert: %v %d", err, len(again))
	}
	a, err := st.GetRSSArticle(added[0].ID)
	if err != nil || !a.Starred || a.Title != "旧文章（改）" || a.Content != "<p>A</p>" || a.FeedTitle != "" {
		t.Fatalf("get: %v %+v", err, a)
	}

	feeds, _ := st.ListRSSFeeds()
	if len(feeds) != 1 || feeds[0].Unread != 2 || feeds[0].Total != 2 {
		t.Fatalf("counts: %+v", feeds)
	}
	page1, _ := st.ListRSSArticles(store.RSSFilter{Limit: 1})
	page2, _ := st.ListRSSArticles(store.RSSFilter{Limit: 1, BeforeAt: page1[0].SortAt, BeforeID: page1[0].ID})
	if len(page1) != 1 || len(page2) != 1 || page1[0].ID == page2[0].ID {
		t.Fatalf("pagination: %+v %+v", page1, page2)
	}
	if l, _ := st.ListRSSArticles(store.RSSFilter{Folder: store.FolderNone}); len(l) != 0 {
		t.Fatal("folder none")
	}
	if l, _ := st.ListRSSArticles(store.RSSFilter{Folder: "技术", Query: "改"}); len(l) != 1 {
		t.Fatal("folder + query")
	}
	if n, _ := st.MarkRSSRead(store.RSSFilter{FeedID: f.ID}); n != 2 {
		t.Fatalf("mark read %d", n)
	}
	// Read + old + unstarred goes; starred stays.
	if n, err := st.PruneRSS(time.Hour); err != nil || n != 0 {
		t.Fatalf("prune: %v %d", err, n)
	}
	if err := st.SetRSSArticleState(added[0].ID, nil, ptr(false)); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.PruneRSS(time.Hour); n != 1 {
		t.Fatalf("prune unstarred %d", n)
	}
	if err := st.SaveRSSAI(added[1].ID, "translation", "译文", "m"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.DeleteRSSFeed(f.ID); err != nil || n != 1 {
		t.Fatalf("delete: %v %d", err, n)
	}
	if _, err := st.GetRSSAI(added[1].ID, "translation"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("AI cache must cascade")
	}
}

func ptr[T any](v T) *T { return &v }
