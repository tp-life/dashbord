package adapters_test

import (
	"context"
	"strings"
	"testing"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func pushOne(t *testing.T, st *store.Store, feedID, guid, title, content string) store.PushResult {
	t.Helper()
	res, err := st.UpsertPushItems(feedID, []store.PushItem{{GUID: guid, Title: title, Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	return res[0]
}

func zeroSync(t *testing.T, d *testDevice, name string) {
	t.Helper()
	rep, err := d.eng.RunSync(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := rep.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on %s, got pushed=%d pulled=%d", name, s.Pushed, s.Pulled)
	}
}

func TestRSSSync_PushFeeds(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Server-B", mods)
	devA.eng.Register(adapters.NewRSSAdapter(devA.st))
	devB.eng.Register(adapters.NewRSSAdapter(devB.st))
	sync := func() {
		for _, d := range []*testDevice{devA, devB, devA, devB} {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1. Feed + pushed article created on A arrive on B with the full body; tokens stay local.
	feedA, err := devA.st.CreatePushFeed("ai-daily", "AI 每日要闻", "资讯")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := devA.st.CreateAPIToken("job", []string{"inbound:ai-daily"}); err != nil {
		t.Fatal(err)
	}
	r1 := pushOne(t, devA.st, feedA.ID, "2026-12-14", "要闻 12-14", "<p>第一版</p>")
	sync()

	feedB, err := devB.st.FindRSSFeed(store.FeedKindPush, store.PushFeedURL("ai-daily"))
	if err != nil || feedB.Title != "AI 每日要闻" || feedB.Folder != "资讯" || feedB.FullText != store.FullTextNever {
		t.Fatalf("push feed on B: %+v err=%v", feedB, err)
	}
	artB, err := devB.st.FindRSSArticleByNaturalKey(store.FeedKindPush, feedB.URL, "2026-12-14")
	if err != nil {
		t.Fatal(err)
	}
	fullB, _ := devB.st.GetRSSArticle(artB.ID)
	if fullB.Content != "<p>第一版</p>" || fullB.Title != "要闻 12-14" {
		t.Fatalf("pushed body missing on B: %+v", fullB)
	}
	if toks, _ := devB.st.ListAPITokens(); len(toks) != 0 {
		t.Fatalf("API tokens leaked to B: %+v", toks)
	}
	zeroSync(t, devA, "A")
	zeroSync(t, devB, "B")

	// 2. The same job pushes the same external id to both devices (desktop + server): one article.
	pushOne(t, devA.st, feedA.ID, "2026-12-15", "要闻 12-15", "<p>同一篇</p>")
	pushOne(t, devB.st, feedB.ID, "2026-12-15", "要闻 12-15", "<p>同一篇</p>")
	sync()
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		f, _ := d.st.FindRSSFeed(store.FeedKindPush, store.PushFeedURL("ai-daily"))
		arts, _ := d.st.ListRSSArticles(store.RSSFilter{FeedID: f.ID})
		if len(arts) != 2 {
			t.Fatalf("%s: expected 2 deduplicated articles, got %d", name, len(arts))
		}
	}

	// 3. Offline concurrency: A re-pushes a correction while B marks the article read — both survive.
	tr := true
	if err := devB.st.SetRSSArticleFlags(artB.ID, &tr, nil, nil); err != nil {
		t.Fatal(err)
	}
	pushOne(t, devA.st, feedA.ID, "2026-12-14", "要闻 12-14（更正）", "<p>第二版</p>")
	sync()
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		a, err := d.st.FindRSSArticleByNaturalKey(store.FeedKindPush, store.PushFeedURL("ai-daily"), "2026-12-14")
		if err != nil {
			t.Fatal(err)
		}
		full, _ := d.st.GetRSSArticle(a.ID)
		if !full.Read || full.Content != "<p>第二版</p>" || !strings.Contains(full.Title, "更正") {
			t.Fatalf("%s: expected read + corrected body, got read=%v title=%q content=%q", name, full.Read, full.Title, full.Content)
		}
	}
	zeroSync(t, devA, "A")
	zeroSync(t, devB, "B")

	// 4. Deleting a pushed article on B removes it on A.
	if err := devB.st.DeletePushItem(artB.ID); err != nil {
		t.Fatal(err)
	}
	sync()
	if _, err := devA.st.GetRSSArticle(r1.ID); err == nil {
		t.Fatal("deleted pushed article still on A")
	}

	// 5. Snapshot round-trip onto a fresh device keeps pushed bodies.
	recs, err := adapters.NewRSSAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", mods)
	if _, err := adapters.NewRSSAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	c, err := devC.st.FindRSSArticleByNaturalKey(store.FeedKindPush, store.PushFeedURL("ai-daily"), "2026-12-15")
	if err != nil {
		t.Fatal(err)
	}
	if full, _ := devC.st.GetRSSArticle(c.ID); full.Content != "<p>同一篇</p>" {
		t.Fatalf("restored body: %q", full.Content)
	}
}
