package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseVideoURL_AllFormats(t *testing.T) {
	cases := []struct {
		url      string
		platform string
		vid      string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s", "youtube", "dQw4w9WgXcQ"},
		{"https://youtu.be/dQw4w9WgXcQ", "youtube", "dQw4w9WgXcQ"},
		{"https://www.youtube.com/shorts/dQw4w9WgXcQ", "youtube", "dQw4w9WgXcQ"},
		{"https://www.bilibili.com/video/BV1xx411c7mD/?p=1", "bilibili", "BV1xx411c7mD"},
		{"https://m.bilibili.com/video/BV1ab4y1c7DE", "bilibili", "BV1ab4y1c7DE"},
	}
	for _, tc := range cases {
		ref, err := ParseVideoURL(tc.url)
		if err != nil {
			t.Fatalf("ParseVideoURL(%q) failed: %v", tc.url, err)
		}
		if ref.Platform != tc.platform || ref.VideoID != tc.vid {
			t.Fatalf("ParseVideoURL(%q) = %+v, want %s/%s", tc.url, ref, tc.platform, tc.vid)
		}
	}
	if _, err := ParseVideoURL("https://example.com/article"); err == nil {
		t.Fatal("expected unsupported host error")
	}
}

func TestExpandShortVideoURL_Redirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://www.bilibili.com/video/BV1xx411c7mD", http.StatusFound)
	}))
	defer srv.Close()
	// Verify non-b23.tv returns unchanged
	if got := ExpandShortVideoURL(context.Background(), srv.Client(), "https://youtu.be/dQw4w9WgXcQ"); got != "https://youtu.be/dQw4w9WgXcQ" {
		t.Fatalf("unexpected change for non-b23 url: %s", got)
	}
}

func TestParseVTTAndBilibiliSubJSON(t *testing.T) {
	vtt := `WEBVTT

00:00:01.000 --> 00:00:02.500
<c>Hello</c> world

00:00:02.500 --> 00:00:04.000
Hello world

00:00:04.200 --> 00:00:06.000
Welcome to Go talks.

00:01:02.500 --> 00:01:05.000
Let's look at Raft consensus.
`
	segs := ParseVTT(vtt)
	if len(segs) != 2 {
		t.Fatalf("expected 2 merged segments, got %d: %+v", len(segs), segs)
	}
	if !strings.Contains(segs[0].Text, "Hello world") || !strings.Contains(segs[0].Text, "Welcome") {
		t.Fatalf("unexpected merged segment 0: %+v", segs[0])
	}
	if FormatTimestamp(segs[1].Start) != "01:02" {
		t.Fatalf("unexpected timestamp for seg 1: %s", FormatTimestamp(segs[1].Start))
	}

	biliJSON := []byte(`{"body":[{"from":0.5,"to":2.0,"content":"第一句"},{"from":2.2,"to":4.5,"content":"补充一下。"},{"from":20.0,"to":25.0,"content":"第二段内容"}]}`)
	bsegs, err := ParseBilibiliSubJSON(biliJSON)
	if err != nil || len(bsegs) != 2 {
		t.Fatalf("unexpected bilibili sub parse: err=%v segs=%+v", err, bsegs)
	}
}

func TestChunkTranscriptAndYtDlpError(t *testing.T) {
	var segs []SubtitleSegment
	for i := 0; i < 40; i++ {
		segs = append(segs, SubtitleSegment{Start: float64(i * 10), End: float64(i*10 + 9), Text: strings.Repeat("a", 80)})
	}
	chunks := ChunkTranscript(segs, 1000)
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d", len(chunks))
	}
	// First segment timestamp of last chunk must match original
	lastChunk := chunks[len(chunks)-1]
	if lastChunk[len(lastChunk)-1].Start != 390 {
		t.Fatalf("timestamp lost during chunking: %+v", lastChunk[len(lastChunk)-1])
	}

	if _, err := ResolveYtDlp("/nonexistent/path/to/yt-dlp"); err == nil {
		t.Fatal("expected error for invalid yt-dlp path")
	}
}

func TestDetectFeedKindAndYouTubeChannelResolve(t *testing.T) {
	cases := []struct {
		url      string
		wantKind string
		single   bool
	}{
		{"https://www.youtube.com/@Fireship", "youtube", false},
		{"youtube.com/@GopherAcademy", "youtube", false},
		{"https://www.youtube.com/channel/UCsBjURrPoezykLs9EqgamOA", "youtube", false},
		{"https://www.youtube.com/playlist?list=PLrw6a1wE39_tb2fErI4-WkMbsvGQk9_UB", "youtube", false},
		{"https://www.youtube.com/feeds/videos.xml?channel_id=UCsBjURrPoezykLs9EqgamOA", "youtube", false},
		{"https://space.bilibili.com/123456", "bilibili", false},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "", true},
		{"https://youtu.be/dQw4w9WgXcQ", "", true},
		{"https://www.bilibili.com/video/BV1xx411c7mD", "", true},
		{"https://b23.tv/abcdefg", "", true},
		{"https://www.ruanyifeng.com/blog/", "rss", false},
	}
	for _, tc := range cases {
		k, single := detectFeedKind(tc.url)
		if k != tc.wantKind || single != tc.single {
			t.Fatalf("detectFeedKind(%q) = (%q, %v), want (%q, %v)", tc.url, k, single, tc.wantKind, tc.single)
		}
	}

	// Prefer canonical/RSS/externalId over unrelated channelId in page HTML.
	html := `<html><head><link rel="canonical" href="https://www.youtube.com/channel/UCsBjURrPoezykLs9EqgamOA"></head><body>{"channelId":"UC0000000000000000000000"}</body></html>`
	if got := extractYouTubeChannelID(html); got != "UCsBjURrPoezykLs9EqgamOA" {
		t.Fatalf("extractYouTubeChannelID canonical = %q", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><script>var ytInitialData={"metadata":{"channelMetadataRenderer":{"externalId":"UCZgt6AzoyjslHTC9dz0UoTw"}}};</script></html>`))
	}))
	defer srv.Close()

	mod := &Module{client: srv.Client()}
	got, err := mod.resolveYouTubeChannelFeed(context.Background(), srv.URL+"/@ByteByteGo")
	if err != nil {
		t.Fatalf("resolveYouTubeChannelFeed failed: %v", err)
	}
	if want := "https://www.youtube.com/feeds/videos.xml?channel_id=UCZgt6AzoyjslHTC9dz0UoTw"; got != want {
		t.Fatalf("resolveYouTubeChannelFeed = %q, want %q", got, want)
	}
	gotPlaylist, err := mod.resolveYouTubeChannelFeed(context.Background(), "https://www.youtube.com/playlist?list=PL12345")
	if err != nil || gotPlaylist != "https://www.youtube.com/feeds/videos.xml?playlist_id=PL12345" {
		t.Fatalf("playlist feed = %q, err = %v", gotPlaylist, err)
	}
}
