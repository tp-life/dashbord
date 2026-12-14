package rss

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

const pickerFeed = `<?xml version="1.0"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel>
<title>Test Cast</title><link>https://cast.example/</link>
<item><title>Ep 2</title><link>https://cast.example/2</link><guid>ep2</guid><pubDate>Mon, 07 Dec 2026 08:00:00 GMT</pubDate>
<enclosure url="https://cdn.example/ep2.mp3" type="audio/mpeg" length="1"/><itunes:duration>12:30</itunes:duration></item>
<item><title>Show notes only</title><link>https://cast.example/notes</link><guid>notes</guid></item>
<item><title>Ep 1</title><link>https://cast.example/1</link><guid>ep1</guid><pubDate>Mon, 30 Nov 2026 08:00:00 GMT</pubDate>
<enclosure url="https://cdn.example/ep1.mp3" type="audio/mpeg" length="1"/></item>
</channel></rss>`

func TestMediaPodcastPicker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pod.xml" {
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(pickerFeed))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	feedURL := srv.URL + "/pod.xml"

	st := openStore(t)
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)
	do := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	episodes := func(q string) []any {
		t.Helper()
		code, out := do(http.MethodGet, "/rss/media/episodes?"+q, "")
		if code != 200 {
			t.Fatalf("episodes %s: %d %v", q, code, out)
		}
		eps, _ := out["episodes"].([]any)
		return eps
	}

	// Catalogue podcasts are listed; none subscribed yet.
	code, out := do(http.MethodGet, "/rss/media/podcasts", "")
	if code != 200 || len(out["catalog"].([]any)) == 0 || len(out["subscribed"].([]any)) != 0 {
		t.Fatalf("podcasts: %d %v", code, out)
	}

	// An unsubscribed feed is fetched on demand; only episodes with audio are offered.
	eps := episodes("url=" + feedURL)
	if len(eps) != 2 {
		t.Fatalf("want 2 episodes, got %v", eps)
	}
	ep := eps[0].(map[string]any)
	if ep["title"] != "Ep 2" || ep["audio"] != "https://cdn.example/ep2.mp3" || ep["duration_s"] != float64(750) || ep["article_id"] != nil || ep["study_id"] != nil {
		t.Fatalf("episode = %v", ep)
	}

	// Studying it keeps the episode details and marks it as studied in the picker.
	code, out = do(http.MethodPost, "/rss/media/study", `{"url":"https://cdn.example/ep2.mp3","title":"Ep 2","author":"Test Cast","duration_s":750,"page":"https://cast.example/2","image":"javascript:x"}`)
	if code != 200 {
		t.Fatalf("study: %d %v", code, out)
	}
	art := out["article"].(map[string]any)
	if art["author"] != "Test Cast" || art["url"] != "https://cast.example/2" || art["duration_s"] != float64(750) || art["image"] != nil || art["media_kind"] != "audio" {
		t.Fatalf("study entry = %v", art)
	}
	if got := episodes("url=" + feedURL)[0].(map[string]any)["study_id"]; got != art["id"] {
		t.Fatalf("study_id = %v, want %v", got, art["id"])
	}

	// Once subscribed it is listed under 已订阅 and read locally (with article IDs).
	if code, out := do(http.MethodPost, "/rss/feeds", `{"url":"`+feedURL+`"}`); code != 200 && code != 201 {
		t.Fatalf("subscribe: %d %v", code, out)
	}
	code, out = do(http.MethodGet, "/rss/media/podcasts?q=test", "")
	subs := out["subscribed"].([]any)
	if code != 200 || len(subs) != 1 || subs[0].(map[string]any)["episodes"] != float64(2) {
		t.Fatalf("subscribed podcasts: %d %v", code, out)
	}
	fid := subs[0].(map[string]any)["feed_id"].(string)
	for _, q := range []string{"feed_id=" + fid, "url=" + feedURL} {
		eps := episodes(q)
		if len(eps) != 2 || eps[0].(map[string]any)["article_id"] == nil || eps[0].(map[string]any)["study_id"] != art["id"] {
			t.Fatalf("%s: %v", q, eps)
		}
	}
	// Studying the subscribed episode by article reuses the same entry.
	aid := episodes("feed_id=" + fid)[0].(map[string]any)["article_id"].(string)
	if _, out := do(http.MethodPost, "/rss/media/study", `{"article_id":"`+aid+`"}`); out["article"].(map[string]any)["id"] != art["id"] {
		t.Fatalf("by article: %v", out)
	}

	if code, _ := do(http.MethodGet, "/rss/media/episodes", ""); code == 200 {
		t.Fatal("episodes without feed should fail")
	}
}
