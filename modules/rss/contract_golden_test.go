package rss

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/rss/contract"
)

// The wire shape of every typed rss capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	page := contract.PageReq{URL: "https://e.com/a", HTML: "<p>x</p>"}
	golden(contract.ExtractPageV1.ID+".req", contract.PageReq{URL: "https://e.com/a"})
	golden(contract.ExtractPageV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.ExtractHTMLV1.ID+".req", page)
	golden(contract.ExtractHTMLV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.HTMLToMarkdownV1.ID+".req", page)
	golden(contract.HTMLToMarkdownV1.ID+".res", contract.MarkdownRes{Markdown: "x"})
	golden(contract.SanitizeHTMLV1.ID+".req", page)
	golden(contract.SanitizeHTMLV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.ArticleMarkdownV1.ID+".req", contract.ArticleMarkdownReq{ArticleID: "a1", Version: "zh"})
	golden(contract.ArticleMarkdownV1.ID+".res", contract.ArticleMarkdown{ID: "a1", Title: "标题", URL: "https://e.com/a", FeedTitle: "Example", Version: "original", Markdown: "> 来源\n\nx"})
	golden(contract.ListArticlesV1.ID+".req", contract.ListArticlesReq{FeedID: "f1", Folder: "tech", View: "later", Query: "go", Limit: 20, IncludeFeeds: true})
	art, feed := sampleArticle(), sampleFeed()
	golden(contract.ListArticlesV1.ID+".res", contract.ListArticlesRes{Articles: []contract.Article{contractArticle(art)}, Feeds: []contract.Feed{contractFeed(feed)}})
	pub := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	ref := contract.ArticleRef{
		ID: "a1", SyncID: "s1", FeedKind: "rss", FeedURL: "https://e.com/feed", FeedTitle: "Ex", GUID: "g1",
		URL: "https://e.com/a", Title: "T", TitleZh: "标题", Author: "A", PublishedAt: &pub, SortAt: pub,
		Image: "https://e.com/i.png", Audio: "https://e.com/a.mp3", MediaKind: "video", VideoID: "youtube:x",
		DurationS: 60, Summary: "s", CreatedAt: pub, Body: "<p>x</p>",
	}
	golden(contract.ArticleRefV1.ID+".req", contract.ArticleRefReq{ID: "a1", IncludeBody: true})
	golden(contract.ArticleRefV1.ID+".res", contract.ArticleRefRes{Found: true, Article: &ref})
	golden(contract.FindArticleV1.ID+".req", contract.FindArticleReq{SyncID: "s1", URL: "https://e.com/a", Title: "T"})
	golden(contract.FindArticleV1.ID+".res", contract.FindArticleRes{Found: true, ID: "a1"})
	golden(contract.StarredArticlesV1.ID+".req", contract.StarredArticlesReq{})
	golden(contract.StarredArticlesV1.ID+".res", contract.StarredArticlesRes{Articles: []contract.StarredArticle{{Article: ref, Snapshot: "<p>x</p>"}}})
	golden(contract.ClearLaterV1.ID+".req", contract.ClearLaterReq{ID: "a1"})
	golden(contract.ClearLaterV1.ID+".res", contract.ClearLaterRes{})
	golden(contract.GetChatV1.ID+".req", contract.GetChatReq{Subject: "book:b1"})
	golden(contract.GetChatV1.ID+".res", contract.Chat{Subject: "book:b1", Turns: []contract.ChatTurn{{Role: "user", Content: "问", Quote: "引文"}, {Role: "assistant", Content: "答"}}})
	golden(contract.SaveChatV1.ID+".req", contract.Chat{Subject: "book:b1", Turns: []contract.ChatTurn{{Role: "user", Content: "问"}}})
	golden(contract.SaveChatV1.ID+".res", contract.SaveChatRes{})
}

func sampleArticle() RSSArticle {
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	return RSSArticle{
		ID: "a1", FeedID: "f1", GUID: "g1", URL: "https://e.com/a", Title: "Title", TitleZh: "标题", Author: "me",
		PublishedAt: &at, SortAt: at, Image: "https://e.com/i.png", Audio: "https://e.com/a.mp3", MediaKind: "video",
		VideoID: "youtube:x", DurationS: 61, Summary: "摘要", Content: "<p>x</p>", FullContent: "<p>full</p>",
		FullError: "e", Read: true, Starred: true, Later: true, LaterAt: &at, CreatedAt: at, FeedTitle: "Example", FeedKind: "rss",
	}
}

func sampleFeed() RSSFeed {
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	return RSSFeed{
		ID: "f1", Kind: "rss", URL: "https://e.com/feed", Title: "Example", SiteURL: "https://e.com", Folder: "tech",
		FullText: "auto", ETag: "etag", LastModified: "lm", LastFetchedAt: &at, LastError: "e", ErrorCount: 1,
		NextFetchAt: &at, SortOrder: 2, CreatedAt: at, Unread: 3, Total: 9,
	}
}

// rss.list_articles.v1 answers with exactly the article and feed JSON rss served before the contract.
func TestContractArticleMatchesJSON(t *testing.T) {
	same := func(native, mirrored any) {
		t.Helper()
		want, _ := json.Marshal(native)
		got, _ := json.Marshal(mirrored)
		if string(got) != string(want) {
			t.Fatalf("contract JSON differs:\nwant %s\ngot  %s", want, got)
		}
	}
	for _, a := range []RSSArticle{sampleArticle(), {ID: "a2"}} {
		same(a, contractArticle(a))
	}
	for _, f := range []RSSFeed{sampleFeed(), {ID: "f2"}} {
		same(f, contractFeed(f))
	}
}
