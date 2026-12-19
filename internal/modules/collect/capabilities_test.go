package collect

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dashbord/internal/broker"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

func TestCollectCapabilitiesFullFidelity(t *testing.T) {
	m, _ := newTestModule(t, nil)
	pages := &fakePages{}
	m.Pages = pages

	b := broker.New(nil, nil, nil)
	m.RegisterCapabilities(b)

	// Verify static demo slot contributions were removed while extension slot remains registered.
	slots := b.ListSlotTopology()
	foundSlot := false
	for _, s := range slots {
		if s.ID == "collect.item.actions" {
			foundSlot = true
		}
		if len(s.Contributions) != 0 {
			t.Fatalf("expected no hardcoded demo slot contributions on %s, got %+v", s.ID, s.Contributions)
		}
	}
	if !foundSlot {
		t.Fatal("expected collect.item.actions slot to be registered")
	}

	pluginCaller := broker.Caller{
		ID:     "clipper-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:collect.quick_save.v1", "cap:collect.lookup_sources.v1"},
	}

	// 1. Save link with captured page_html + snapshot:true -> persists readable HTML snapshot & deduplicates normalized URL.
	rawRes, err := b.Call(context.Background(), pluginCaller, "collect.quick_save.v1", json.RawMessage(`{
		"url": "https://www.example.com/articles/1?utm_source=rss",
		"title": "深度架构笔记",
		"snapshot": true,
		"page_html": "<article>hello world</article>",
		"tags": ["架构"]
	}`))
	if err != nil {
		t.Fatalf("quick_save link with page_html failed: %v", err)
	}
	res := rawRes.(broker.CollectQuickSaveResult)
	if res.Existed || res.Item == nil || !res.Item.HasSnapshot {
		t.Fatalf("expected new item with HasSnapshot=true, got %+v", res)
	}
	snap, err := m.st.GetCollectSnapshot(res.Item.ID)
	if err != nil || !strings.Contains(snap, "captured:<article>hello world</article>") {
		t.Fatalf("expected persisted captured snapshot, got %q (err=%v)", snap, err)
	}

	// Re-saving same normalized URL without allow_dup returns existed=true instead of creating duplicates.
	dupRaw, err := b.Call(context.Background(), pluginCaller, "collect.quick_save.v1", json.RawMessage(`{
		"url": "http://example.com/articles/1",
		"title": "重复保存测试"
	}`))
	if err != nil {
		t.Fatalf("quick_save duplicate check failed: %v", err)
	}
	dupRes := dupRaw.(broker.CollectQuickSaveResult)
	if !dupRes.Existed || dupRes.Item == nil || dupRes.Item.ID != res.Item.ID {
		t.Fatalf("expected idempotent dedup returning %s, got %+v", res.Item.ID, dupRes)
	}

	// 2. Formatted excerpt content_html -> converted to Markdown with meta.format="markdown".
	excRaw, err := b.Call(context.Background(), pluginCaller, "collect.quick_save.v1", json.RawMessage(`{
		"url": "https://example.com/articles/1",
		"content_html": "<b>关键结论</b>"
	}`))
	if err != nil {
		t.Fatalf("quick_save formatted excerpt failed: %v", err)
	}
	excRes := excRaw.(broker.CollectQuickSaveResult)
	if excRes.Existed || excRes.Item.Kind != store.CollectKindText || excRes.Item.Content != "md:<b>关键结论</b>" || excRes.Item.Meta["format"] != "markdown" {
		t.Fatalf("unexpected formatted excerpt item: %+v", excRes.Item)
	}

	// 3. RSS article deterministic collect + body snapshot + remove_later + lookup_sources.v1.
	feed, err := m.st.CreateRSSFeed(store.RSSFeed{URL: "https://blog.example.com/feed.xml", Title: "Example Blog"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := m.st.UpsertRSSArticles(feed.ID, []store.RSSArticle{{
		GUID:    "post-42",
		URL:     "https://blog.example.com/post-42",
		Title:   "RSS 原生快照测试",
		Content: "<p>订阅正文快照内容</p>",
	}})
	if err != nil || len(added) != 1 {
		t.Fatalf("UpsertRSSArticles: %v %d", err, len(added))
	}
	aid := added[0].ID
	yes := true
	_ = m.st.SetRSSArticleFlags(aid, nil, nil, &yes)

	rssRaw, err := b.Call(context.Background(), pluginCaller, "collect.quick_save.v1", json.RawMessage(`{
		"rss_article_id": "`+aid+`",
		"note": "精读留存",
		"remove_later": true
	}`))
	if err != nil {
		t.Fatalf("quick_save rss_article_id failed: %v", err)
	}
	rssRes := rssRaw.(broker.CollectQuickSaveResult)
	if rssRes.Existed || rssRes.Item == nil || !rssRes.Item.HasSnapshot {
		t.Fatalf("expected RSS collect with snapshot, got %+v", rssRes)
	}
	rssSnap, err := m.st.GetCollectSnapshot(rssRes.Item.ID)
	if err != nil || !strings.Contains(rssSnap, "订阅正文快照内容") {
		t.Fatalf("expected RSS body snapshot, got %q (%v)", rssSnap, err)
	}
	laterList, _ := m.st.ListRSSArticles(store.RSSFilter{FeedID: feed.ID, Later: true})
	if len(laterList) != 0 {
		t.Fatal("expected remove_later=true to clear RSS Later flag")
	}

	// Lookup by rss_article_ids, deterministic source, and normalized URL via collect.lookup_sources.v1.
	lookupRaw, err := b.Call(context.Background(), pluginCaller, "collect.lookup_sources.v1", json.RawMessage(`{
		"rss_article_ids": ["`+aid+`"],
		"sources": ["`+rssRes.Item.Source+`"],
		"url": "https://example.com/articles/1"
	}`))
	if err != nil {
		t.Fatalf("collect.lookup_sources.v1 failed: %v", err)
	}
	lookupRes := lookupRaw.(broker.CollectLookupResult)
	if lookupRes.RSSFound[aid] != rssRes.Item.ID || lookupRes.Found[rssRes.Item.Source] != rssRes.Item.ID || len(lookupRes.URLItems) == 0 {
		t.Fatalf("unexpected lookup result: %+v", lookupRes)
	}

	// 4. Server-mode PublicOnly SSRF guard blocks loopback remote snapshot fetch while keeping link metadata.
	m.PublicOnly = func() bool { return true }
	ssrfRaw, err := b.Call(context.Background(), pluginCaller, "collect.quick_save.v1", json.RawMessage(`{
		"url": "http://127.0.0.1:8080/internal",
		"snapshot": true,
		"allow_dup": true
	}`))
	if err != nil {
		t.Fatalf("quick_save with loopback snapshot should report snapshot_error, got err: %v", err)
	}
	ssrfRes := ssrfRaw.(broker.CollectQuickSaveResult)
	if ssrfRes.SnapshotError == "" {
		t.Fatalf("expected PublicOnly SSRF guard to populate snapshot_error, got %+v", ssrfRes)
	}

	// 5. collect.search.v1 supports native tag:/kind: query syntax and optional tag catalog.
	searchCaller := broker.Caller{
		ID:     "clipper-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:collect.search.v1"},
	}
	searchRaw, err := b.Call(context.Background(), searchCaller, "collect.search.v1", json.RawMessage(`{
		"query": "tag:架构",
		"include_tags": true
	}`))
	if err != nil {
		t.Fatalf("collect.search.v1 failed: %v", err)
	}
	searchMap := searchRaw.(map[string]any)
	foundItems := searchMap["items"].([]store.CollectItem)
	if len(foundItems) != 1 || foundItems[0].ID != res.Item.ID || searchMap["tags"] == nil {
		t.Fatalf("unexpected collect.search.v1 result: %#v", searchMap)
	}
}
