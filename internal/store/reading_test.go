package store_test

import (
	"testing"
	"time"

	"dashbord/internal/store"
	modrss "dashbord/modules/rss"
)

func readingArticle(t *testing.T, st *store.Store, feedURL, guid string, age time.Duration) (*modrss.RSSFeed, modrss.RSSArticle) {
	t.Helper()
	f, err := st.RSSStore().FindRSSFeed(modrss.FeedKindRSS, feedURL)
	if err != nil {
		if f, err = st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: feedURL, Folder: "技术"}); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-age)
	added, err := st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{{GUID: guid, Title: "标题 " + guid, PublishedAt: &at, Content: "<p>正文</p>"}})
	if err != nil || len(added) != 1 {
		t.Fatalf("add article: %v %d", err, len(added))
	}
	return f, added[0]
}

func TestAnnotatedAndDiscussedArticlesSurvivePrune(t *testing.T) {
	st := openTestStore(t)
	const url = "https://example.com/a.xml"
	old := 100 * 24 * time.Hour
	_, marked := readingArticle(t, st, url, "marked", old)
	_, chatted := readingArticle(t, st, url, "chatted", old)
	_, plain := readingArticle(t, st, url, "plain", old)
	yes := true
	for _, a := range []modrss.RSSArticle{marked, chatted, plain} {
		if err := st.RSSStore().SetRSSArticleState(a.ID, &yes, nil); err != nil {
			t.Fatal(err)
		}
	}
	an, err := st.RSSStore().CreateRSSAnnotation(marked.ID, modrss.RSSAnnotation{Exact: "正文", Color: "green", Version: "nonsense"})
	if err != nil || an.Version != "original" || an.Title != "标题 marked" {
		t.Fatalf("annotation: %+v %v", an, err)
	}
	if err := st.SaveReadingChat(store.RSSChatSubject(chatted.ID), []store.ReadingChatTurn{{Role: "assistant", Content: "丢掉"}, {Role: "user", Content: "问"}, {Role: "assistant", Content: "答"}}); err != nil {
		t.Fatal(err)
	}
	if turns, _ := st.GetReadingChat(store.RSSChatSubject(chatted.ID)); len(turns) != 2 || turns[0].Role != "user" {
		t.Fatalf("saved chat must start with a question: %+v", turns)
	}
	if n, err := st.RSSStore().PruneRSS(30 * 24 * time.Hour); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want only the plain article", n, err)
	}
	if _, err := st.RSSStore().GetRSSArticle(plain.ID); err == nil {
		t.Fatal("plain article kept")
	}

	// The highlight outlives its feed; the conversation goes with the article.
	if _, err := st.RSSStore().DeleteRSSFeed(marked.FeedID); err != nil {
		t.Fatal(err)
	}
	hs, err := st.RSSStore().ListArticleHighlights(modrss.HighlightFilter{Query: "正文"})
	if err != nil || len(hs) != 1 || hs[0].SourceID != "" || hs[0].Title != "标题 marked" {
		t.Fatalf("highlights after the feed is gone: %+v %v", hs, err)
	}
	if turns, _ := st.GetReadingChat(store.RSSChatSubject(chatted.ID)); len(turns) != 0 {
		t.Fatal("conversation of a deleted article kept")
	}
}

func TestReviewIsStableForADay(t *testing.T) {
	st := openTestStore(t)
	_, a := readingArticle(t, st, "https://example.com/r.xml", "1", time.Hour)
	for i := 0; i < 12; i++ {
		if _, err := st.RSSStore().CreateRSSAnnotation(a.ID, modrss.RSSAnnotation{Exact: "第" + string(rune('A'+i)) + "条"}); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(date string) string {
		all, err := st.RSSStore().ListArticleHighlights(modrss.HighlightFilter{})
		l := modrss.PickReview(all, date, 5)
		if err != nil || len(l) != 5 {
			t.Fatalf("%v %d", err, len(l))
		}
		s := ""
		for _, h := range l {
			s += h.ID
		}
		return s
	}
	if ids("2026-12-15") != ids("2026-12-15") {
		t.Fatal("review changes within a day")
	}
	if ids("2026-12-15") == ids("2026-12-16") && ids("2026-12-16") == ids("2026-12-17") {
		t.Fatal("review never changes")
	}
}

func TestRuleValidationAndFolderRename(t *testing.T) {
	st := openTestStore(t)
	f, _ := readingArticle(t, st, "https://example.com/x.xml", "1", time.Hour)
	for _, bad := range []modrss.RSSRule{{Pattern: " "}, {Pattern: "(", Match: "regex"}, {Pattern: "a", Scope: "folder"}, {Pattern: "a", Scope: "feed"}} {
		if _, err := st.RSSStore().SaveRSSRule(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	r, err := st.RSSStore().SaveRSSRule(modrss.RSSRule{Enabled: true, Scope: "folder", Folder: "技术", Pattern: "广告"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RSSStore().RenameRSSFolder("技术", "科技"); err != nil {
		t.Fatal(err)
	}
	r, _ = st.RSSStore().GetRSSRule(r.ID)
	f, _ = st.RSSStore().GetRSSFeed(f.ID)
	m, err := modrss.CompileRSSRule(*r)
	if err != nil || !m.InScope(f) {
		t.Fatalf("rule lost its renamed folder: %+v %v", r, err)
	}
	if !m.Matches(&modrss.RSSArticle{Title: "限时广告"}, nil) || m.Matches(&modrss.RSSArticle{Title: "新闻"}, nil) {
		t.Fatal("matching is wrong")
	}
}
