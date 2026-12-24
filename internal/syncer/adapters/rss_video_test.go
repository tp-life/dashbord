package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modrss "dashbord/modules/rss"
)

func TestRSSSync_VideoNotesAndDedupe(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	// 1. YouTube & Bilibili channel subscriptions sync bidirectionally; machine-local yt_dlp_path must NOT leak!
	_, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{
		Kind:   modrss.FeedKindYouTube,
		URL:    "https://www.youtube.com/feeds/videos.xml?channel_id=UCx9QVEApa5BKLw9r8cnOFEA",
		Title:  "GopherCon",
		Folder: "技术视频",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{
		Kind:   modrss.FeedKindBilibili,
		URL:    "https://space.bilibili.com/123456",
		Title:  "硬核Go教程",
		Folder: "技术视频",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = devA.st.RSSStore().SaveRSSLocalSettings(modrss.RSSLocalSettings{YtDlpPath: "/opt/dev-a/yt-dlp"})

	// 2. Both devices paste/add the exact same YouTube & Bilibili videos offline -> deterministic GUID prevents duplicates!
	artA, err := devA.st.RSSStore().UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Go Concurrency", "GopherCon", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", 1800)
	if err != nil {
		t.Fatal(err)
	}
	_, err = devB.st.RSSStore().UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Go Concurrency", "GopherCon", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", 1800)
	if err != nil {
		t.Fatal(err)
	}
	_, err = devA.st.RSSStore().UpsertPastedVideo("bilibili", "BV1xx411c7mD", "https://www.bilibili.com/video/BV1xx411c7mD", "深入理解 Go 并发", "硬核Go教程", "https://i0.hdslb.com/cover.jpg", 920)
	if err != nil {
		t.Fatal(err)
	}
	_, err = devB.st.RSSStore().UpsertPastedVideo("bilibili", "BV1xx411c7mD", "https://www.bilibili.com/video/BV1xx411c7mD", "深入理解 Go 并发", "硬核Go教程", "https://i0.hdslb.com/cover.jpg", 920)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	// Verify YouTube & Bilibili feeds arrived on B
	if _, err := devB.st.RSSStore().FindRSSFeed(modrss.FeedKindYouTube, "https://www.youtube.com/feeds/videos.xml?channel_id=UCx9QVEApa5BKLw9r8cnOFEA"); err != nil {
		t.Fatalf("YouTube feed missing on B: %v", err)
	}
	if _, err := devB.st.RSSStore().FindRSSFeed(modrss.FeedKindBilibili, "https://space.bilibili.com/123456"); err != nil {
		t.Fatalf("Bilibili channel feed missing on B: %v", err)
	}
	// Verify machine-local yt-dlp path did NOT leak to B
	if locB, _ := devB.st.RSSStore().GetRSSLocalSettings(); locB.YtDlpPath != "" {
		t.Fatalf("rss_local yt_dlp_path leaked to B: %q", locB.YtDlpPath)
	}
	// Verify pasted videos deduplicated on both A and B (2 distinct videos in video_inbox: 1 YT + 1 Bilibili)
	inboxB, err := devB.st.RSSStore().FindRSSFeed(modrss.FeedKindVideoInbox, modrss.VideoInboxURL)
	if err != nil {
		t.Fatalf("video_inbox missing on B: %v", err)
	}
	artsB, _ := devB.st.RSSStore().ListRSSArticles(modrss.RSSFilter{FeedID: inboxB.ID, Limit: 20})
	if len(artsB) != 2 {
		t.Fatalf("expected 2 deduplicated videos on B, got %d: %+v", len(artsB), artsB)
	}
	foundYT, foundBili := false, false
	for _, a := range artsB {
		if a.GUID == artA.GUID && a.MediaKind == "video" && a.VideoID == "youtube:dQw4w9WgXcQ" {
			foundYT = true
		}
		if a.MediaKind == "video" && a.VideoID == "bilibili:BV1xx411c7mD" {
			foundBili = true
		}
	}
	if !foundYT || !foundBili {
		t.Fatalf("expected both YT and Bilibili videos on B, got %+v", artsB)
	}

	// 3. Second sync uploads 0 records (No Re-Emit)
	repB, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := repB.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on B, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}
}

func TestRSSSync_ViewLaterQueueAndConflictAndSnapshot(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	// Create a podcast feed + blog feed on A only (B hasn't fetched them yet).
	podFeedA, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{Kind: modrss.FeedKindRSS, URL: "https://pod.example.com/feed.xml", Title: "Tech Pod"})
	if err != nil {
		t.Fatal(err)
	}
	blogFeedA, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{Kind: modrss.FeedKindRSS, URL: "https://blog.example.com/rss.xml", Title: "Tech Blog"})
	if err != nil {
		t.Fatal(err)
	}
	podsA, err := devA.st.RSSStore().UpsertRSSArticles(podFeedA.ID, []modrss.RSSArticle{{
		GUID:  "pod-ep-1",
		URL:   "https://pod.example.com/ep1",
		Title: "Episode 1: Distributed Consensus",
		Audio: "https://cdn.example.com/ep1.mp3",
	}})
	if err != nil {
		t.Fatal(err)
	}
	postsA, err := devA.st.RSSStore().UpsertRSSArticles(blogFeedA.ID, []modrss.RSSArticle{{
		GUID:  "blog-post-1",
		URL:   "https://blog.example.com/p1",
		Title: "Deep Dive into SQLite WAL",
	}})
	if err != nil {
		t.Fatal(err)
	}
	vidA, err := devA.st.RSSStore().UpsertPastedVideo("youtube", "abc12345678", "https://www.youtube.com/watch?v=abc12345678", "Systems Talk", "Conf", "https://i.ytimg.com/vi/abc12345678/hqdefault.jpg", 900)
	if err != nil {
		t.Fatal(err)
	}

	tr, fl := true, false
	// 1. Add podcast + video to "稍后查看" on A; sync to B.
	if err := devA.st.RSSStore().SetRSSArticleFlags(podsA[0].ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.RSSStore().SetRSSArticleFlags(vidA.ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	laterB, err := devB.st.RSSStore().ListRSSArticles(modrss.RSSFilter{Later: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(laterB) != 2 {
		t.Fatalf("expected 2 view-later items on B, got %d: %+v", len(laterB), laterB)
	}
	podOnB, err := devB.st.RSSStore().FindRSSArticleByNaturalKey(modrss.FeedKindRSS, "https://pod.example.com/feed.xml", "pod-ep-1")
	if err != nil || !podOnB.Later || podOnB.Audio != "https://cdn.example.com/ep1.mp3" {
		t.Fatalf("podcast later metadata/audio missing on B: %+v err=%v", podOnB, err)
	}

	// 2. Remove podcast from "稍后查看" on B (read=false, starred=false, later=false) -> propagates to A!
	if err := devB.st.RSSStore().SetRSSArticleFlags(podOnB.ID, nil, nil, &fl); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	podOnA, err := devA.st.RSSStore().GetRSSArticle(podsA[0].ID)
	if err != nil || podOnA.Later {
		t.Fatalf("expected podcast later=false propagated back to A, got %+v err=%v", podOnA, err)
	}

	// 3. Offline concurrent edit on blog-post-1: A marks read=true while B marks later=true -> both survive!
	blogFeedB, _ := devB.st.RSSStore().FindRSSFeed(modrss.FeedKindRSS, "https://blog.example.com/rss.xml")
	postsB, _ := devB.st.RSSStore().UpsertRSSArticles(blogFeedB.ID, []modrss.RSSArticle{{
		GUID:  "blog-post-1",
		URL:   "https://blog.example.com/p1",
		Title: "Deep Dive into SQLite WAL",
	}})
	if err := devA.st.RSSStore().SetRSSArticleFlags(postsA[0].ID, &tr, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.RSSStore().SetRSSArticleFlags(postsB[0].ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	postCheckA, _ := devA.st.RSSStore().GetRSSArticle(postsA[0].ID)
	postCheckB, _ := devB.st.RSSStore().GetRSSArticle(postsB[0].ID)
	if !postCheckA.Read || !postCheckA.Later || !postCheckB.Read || !postCheckB.Later {
		t.Fatalf("expected read=true & later=true merged on both, got A=(read=%v,later=%v) B=(read=%v,later=%v)",
			postCheckA.Read, postCheckA.Later, postCheckB.Read, postCheckB.Later)
	}

	// 4. Second sync uploads 0 bytes (No Re-Emit) on both A and B.
	if repA, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	} else if s, ok := repA.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on A, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}
	if repB, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	} else if s, ok := repB.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on B, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}

	// 5. Snapshot backup & restore round-trip onto a fresh device C preserves later items.
	recs, err := newRSSAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", mods)
	if _, err := newRSSAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	laterC, err := devC.st.RSSStore().ListRSSArticles(modrss.RSSFilter{Later: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(laterC) != 2 {
		t.Fatalf("expected 2 view-later items restored on C, got %d: %+v", len(laterC), laterC)
	}
}

// Two devices that fetched the same undated article in different seconds hold different sort_at
// values. Merging a concurrent flag edit must converge on one sort_at, otherwise both sides keep
// re-pushing the state (sort_at is part of the payload hash) and the second sync is never empty.
func TestRSSSync_ArticleStateConvergesAcrossDifferentSortAt(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	const feedURL = "https://undated.example.com/rss.xml"
	article := []modrss.RSSArticle{{GUID: "undated-1", URL: "https://undated.example.com/1", Title: "No pubDate"}}
	setup := func(d *testDevice, sortAt string) string {
		t.Helper()
		f, err := d.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{Kind: modrss.FeedKindRSS, URL: feedURL, Title: "Undated"})
		if err != nil {
			t.Fatal(err)
		}
		arts, err := d.st.RSSStore().UpsertRSSArticles(f.ID, article)
		if err != nil {
			t.Fatal(err)
		}
		wb, err := d.st.WorkbenchStore()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wb.DB().Exec(`UPDATE rss_articles SET sort_at=? WHERE id=?`, sortAt, arts[0].ID); err != nil {
			t.Fatal(err)
		}
		return arts[0].ID
	}
	idA := setup(devA, "2026-12-01T08:00:00Z")
	idB := setup(devB, "2026-12-01T08:00:07Z")

	tr := true
	if err := devA.st.RSSStore().SetRSSArticleFlags(idA, &tr, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.RSSStore().SetRSSArticleFlags(idB, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := devA.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := devB.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	a, _ := devA.st.RSSStore().GetRSSArticle(idA)
	b, _ := devB.st.RSSStore().GetRSSArticle(idB)
	if !a.Read || !a.Later || !b.Read || !b.Later {
		t.Fatalf("flags not merged: A=(read=%v,later=%v) B=(read=%v,later=%v)", a.Read, a.Later, b.Read, b.Later)
	}
	if !a.SortAt.Equal(b.SortAt) {
		t.Fatalf("sort_at did not converge: A=%s B=%s", a.SortAt, b.SortAt)
	}
	for _, d := range []*testDevice{devA, devB} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := rep.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
			t.Fatalf("expected 0-byte second sync, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
		}
	}
}
