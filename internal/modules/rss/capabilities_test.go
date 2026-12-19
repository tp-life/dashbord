package rss

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dashbord/internal/broker"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

func TestRSSArticleMarkdownCapability(t *testing.T) {
	st := openStore(t)
	m := New(st)

	b := broker.New(nil, nil, nil)
	m.RegisterCapabilities(b)

	feed, err := st.CreateRSSFeed(store.RSSFeed{URL: "https://blog.example.com/atom.xml", Title: "架构周刊"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.UpsertRSSArticles(feed.ID, []store.RSSArticle{{
		GUID:    "issue-10",
		URL:     "https://blog.example.com/posts/issue-10",
		Title:   "第 10 期：模块能力总线",
		Content: `<p>阅读器与笔记共享 <b>统一底座</b>，详见 <a href="/docs/bus">架构说明</a>。</p>`,
	}})
	if err != nil || len(added) != 1 {
		t.Fatalf("UpsertRSSArticles: %v %d", err, len(added))
	}
	aid := added[0].ID

	pluginCaller := broker.Caller{
		ID:     "digest-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:rss.article_markdown.v1"},
	}

	rawRes, err := b.Call(context.Background(), pluginCaller, "rss.article_markdown.v1", json.RawMessage(`{
		"article_id": "`+aid+`",
		"version": "original"
	}`))
	if err != nil {
		t.Fatalf("rss.article_markdown.v1 failed: %v", err)
	}
	artMD, ok := rawRes.(*ArticleMarkdown)
	if !ok || artMD == nil {
		t.Fatalf("expected *ArticleMarkdown, got %#v", rawRes)
	}
	if artMD.ID != aid || artMD.Title != "第 10 期：模块能力总线" || artMD.FeedTitle != "架构周刊" {
		t.Fatalf("unexpected ArticleMarkdown metadata: %+v", artMD)
	}
	for _, want := range []string{"**统一底座**", "[架构说明](https://blog.example.com/docs/bus)", "https://blog.example.com/posts/issue-10"} {
		if !strings.Contains(artMD.Markdown, want) {
			t.Fatalf("missing %q in exported markdown:\n%s", want, artMD.Markdown)
		}
	}

	listCaller := broker.Caller{
		ID:     "digest-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:rss.list_articles.v1"},
	}
	listRaw, err := b.Call(context.Background(), listCaller, "rss.list_articles.v1", json.RawMessage(`{
		"view": "unread",
		"include_feeds": true
	}`))
	if err != nil {
		t.Fatalf("rss.list_articles.v1 failed: %v", err)
	}
	listMap := listRaw.(map[string]any)
	if len(listMap["articles"].([]store.RSSArticle)) != 1 || len(listMap["feeds"].([]store.RSSFeed)) != 1 {
		t.Fatalf("unexpected rss.list_articles.v1 result: %#v", listMap)
	}
}
