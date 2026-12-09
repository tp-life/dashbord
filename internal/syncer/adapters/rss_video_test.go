package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func TestRSSSync_VideoNotesAndDedupe(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewRSSAdapter(devA.st))
	devB.eng.Register(adapters.NewRSSAdapter(devB.st))

	// 1. YouTube feed subscription syncs bidirectionally; machine-local yt_dlp_path must NOT leak!
	_, err := devA.st.CreateRSSFeed(store.RSSFeed{
		Kind:   store.FeedKindYouTube,
		URL:    "https://www.youtube.com/feeds/videos.xml?channel_id=UCx9QVEApa5BKLw9r8cnOFEA",
		Title:  "GopherCon",
		Folder: "技术视频",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = devA.st.SaveRSSLocalSettings(store.RSSLocalSettings{YtDlpPath: "/opt/dev-a/yt-dlp"})

	// 2. Both devices paste the exact same YouTube video offline -> deterministic GUID prevents duplicates!
	artA, err := devA.st.UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Go Concurrency", "GopherCon", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", 1800)
	if err != nil {
		t.Fatal(err)
	}
	_, err = devB.st.UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Go Concurrency", "GopherCon", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", 1800)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	// Verify YouTube feed arrived on B
	if _, err := devB.st.FindRSSFeed(store.FeedKindYouTube, "https://www.youtube.com/feeds/videos.xml?channel_id=UCx9QVEApa5BKLw9r8cnOFEA"); err != nil {
		t.Fatalf("YouTube feed missing on B: %v", err)
	}
	// Verify machine-local yt-dlp path did NOT leak to B
	if locB, _ := devB.st.GetRSSLocalSettings(); locB.YtDlpPath != "" {
		t.Fatalf("rss_local yt_dlp_path leaked to B: %q", locB.YtDlpPath)
	}
	// Verify pasted video deduplicated on both A and B (only 1 item in video_inbox)
	inboxB, err := devB.st.FindRSSFeed(store.FeedKindVideoInbox, store.VideoInboxURL)
	if err != nil {
		t.Fatalf("video_inbox missing on B: %v", err)
	}
	artsB, _ := devB.st.ListRSSArticles(store.RSSFilter{FeedID: inboxB.ID, Limit: 20})
	if len(artsB) != 1 || artsB[0].GUID != artA.GUID || artsB[0].MediaKind != "video" || artsB[0].VideoID != "youtube:dQw4w9WgXcQ" {
		t.Fatalf("expected 1 deduplicated video on B, got %+v", artsB)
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
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewRSSAdapter(devA.st))
	devB.eng.Register(adapters.NewRSSAdapter(devB.st))

	// Create a podcast feed + blog feed on A only (B hasn't fetched them yet).
	podFeedA, err := devA.st.CreateRSSFeed(store.RSSFeed{Kind: store.FeedKindRSS, URL: "https://pod.example.com/feed.xml", Title: "Tech Pod"})
	if err != nil {
		t.Fatal(err)
	}
	blogFeedA, err := devA.st.CreateRSSFeed(store.RSSFeed{Kind: store.FeedKindRSS, URL: "https://blog.example.com/rss.xml", Title: "Tech Blog"})
	if err != nil {
		t.Fatal(err)
	}
	podsA, err := devA.st.UpsertRSSArticles(podFeedA.ID, []store.RSSArticle{{
		GUID:  "pod-ep-1",
		URL:   "https://pod.example.com/ep1",
		Title: "Episode 1: Distributed Consensus",
		Audio: "https://cdn.example.com/ep1.mp3",
	}})
	if err != nil {
		t.Fatal(err)
	}
	postsA, err := devA.st.UpsertRSSArticles(blogFeedA.ID, []store.RSSArticle{{
		GUID:  "blog-post-1",
		URL:   "https://blog.example.com/p1",
		Title: "Deep Dive into SQLite WAL",
	}})
	if err != nil {
		t.Fatal(err)
	}
	vidA, err := devA.st.UpsertPastedVideo("youtube", "abc12345678", "https://www.youtube.com/watch?v=abc12345678", "Systems Talk", "Conf", "https://i.ytimg.com/vi/abc12345678/hqdefault.jpg", 900)
	if err != nil {
		t.Fatal(err)
	}

	tr, fl := true, false
	// 1. Add podcast + video to "稍后查看" on A; sync to B.
	if err := devA.st.SetRSSArticleFlags(podsA[0].ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SetRSSArticleFlags(vidA.ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	laterB, err := devB.st.ListRSSArticles(store.RSSFilter{Later: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(laterB) != 2 {
		t.Fatalf("expected 2 view-later items on B, got %d: %+v", len(laterB), laterB)
	}
	podOnB, err := devB.st.FindRSSArticleByNaturalKey(store.FeedKindRSS, "https://pod.example.com/feed.xml", "pod-ep-1")
	if err != nil || !podOnB.Later || podOnB.Audio != "https://cdn.example.com/ep1.mp3" {
		t.Fatalf("podcast later metadata/audio missing on B: %+v err=%v", podOnB, err)
	}

	// 2. Remove podcast from "稍后查看" on B (read=false, starred=false, later=false) -> propagates to A!
	if err := devB.st.SetRSSArticleFlags(podOnB.ID, nil, nil, &fl); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	podOnA, err := devA.st.GetRSSArticle(podsA[0].ID)
	if err != nil || podOnA.Later {
		t.Fatalf("expected podcast later=false propagated back to A, got %+v err=%v", podOnA, err)
	}

	// 3. Offline concurrent edit on blog-post-1: A marks read=true while B marks later=true -> both survive!
	blogFeedB, _ := devB.st.FindRSSFeed(store.FeedKindRSS, "https://blog.example.com/rss.xml")
	postsB, _ := devB.st.UpsertRSSArticles(blogFeedB.ID, []store.RSSArticle{{
		GUID:  "blog-post-1",
		URL:   "https://blog.example.com/p1",
		Title: "Deep Dive into SQLite WAL",
	}})
	if err := devA.st.SetRSSArticleFlags(postsA[0].ID, &tr, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.SetRSSArticleFlags(postsB[0].ID, nil, nil, &tr); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	postCheckA, _ := devA.st.GetRSSArticle(postsA[0].ID)
	postCheckB, _ := devB.st.GetRSSArticle(postsB[0].ID)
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
	recs, err := adapters.NewRSSAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", mods)
	if _, err := adapters.NewRSSAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	laterC, err := devC.st.ListRSSArticles(store.RSSFilter{Later: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(laterC) != 2 {
		t.Fatalf("expected 2 view-later items restored on C, got %d: %+v", len(laterC), laterC)
	}
}
