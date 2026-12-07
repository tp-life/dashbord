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
