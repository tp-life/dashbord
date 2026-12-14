package rss

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/ai"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// fakeYtDlp answers --dump-single-json from a fixed table, writes an English VTT for
// --write-subs on vimeo.example and an audio file for -f. Every call is logged to log.
const fakeYtDlpScript = `#!/bin/sh
log="$(dirname "$0")/calls.log"
echo "$*" >> "$log"
out=""; url=""; prev=""
for a in "$@"; do
  [ "$prev" = "-o" ] && out="$a"
  prev="$a"; url="$a"
done
case "$*" in
*--dump-single-json*)
  case "$url" in
  *vimeo.example/123*) echo '{"_type":"video","id":"123","extractor_key":"Vimeo","title":"Clean Code Talk","uploader":"Ann","thumbnail":"https://i.vimeocdn.example/x.jpg","webpage_url":"https://vimeo.example/123","duration":95.4}' ;;
  *://vimeo.com/*) echo "ERROR: [vimeo] 777: The web client only works when logged-in." >&2; exit 1 ;;
  *player.vimeo.com/video/777*) echo '{"id":"777","extractor_key":"Vimeo","title":"Player page","webpage_url":"https://player.vimeo.com/video/777","duration":30}' ;;
  *ted.example*) echo '{"id":"9001","extractor_key":"TedTalk","title":"Ideas","uploader":"Bob","thumbnail":"javascript:alert(1)","webpage_url":"https://ted.example/talks/ideas_worth","duration":600}' ;;
  *live.example*) echo '{"id":"l1","extractor_key":"Twitch","is_live":true}' ;;
  *list.example*) echo '{"_type":"playlist","id":"p1","extractor_key":"Vimeo"}' ;;
  *mirror.example*) echo '{"id":"dQw4w9WgXcQ","extractor_key":"Youtube","title":"Mirrored","webpage_url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","duration":212}' ;;
  *) echo "ERROR: Unsupported URL: $url" >&2; exit 1 ;;
  esac ;;
*--write-subs*)
  case "$url" in
  *vimeo.example*) d="$(dirname "$out")"; printf 'WEBVTT\n\n00:00:01.000 --> 00:00:03.000\nHello web.\n\n00:00:03.000 --> 00:00:05.000\nSecond line.\n' > "$d/sub.en.vtt" ;;
  esac ;;
*" -f "*)
  d="$(dirname "$out")"; printf 'fake audio bytes' > "$d/audio.m4a" ;;
esac
`

func installFakeYtDlp(t *testing.T, st *store.Store) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(bin, []byte(fakeYtDlpScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRSSLocalSettings(store.RSSLocalSettings{YtDlpPath: bin}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "calls.log")
}

func TestMediaStudyWeb(t *testing.T) {
	asr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"language":"en","segments":[{"start":0,"end":2,"text":"Transcribed."}]}`))
	}))
	defer asr.Close()

	st := openStore(t)
	logPath := installFakeYtDlp(t, st)
	m := New(st)
	m.AI = ai.New(st)
	r := chi.NewRouter()
	m.Mount(r)
	call := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	study := func(body string) (int, map[string]any) { return call(http.MethodPost, "/rss/media/study", body) }

	// A Vimeo page → platform=web entry with yt-dlp's details, deterministic.
	code, out := study(`{"url":"https://vimeo.example/123?share=copy"}`)
	if code != 200 {
		t.Fatalf("vimeo: %d %v", code, out)
	}
	art := out["article"].(map[string]any)
	if art["video_id"] != "web:vimeo:123" || art["title"] != "Clean Code Talk" || art["author"] != "Ann" || art["duration_s"] != float64(95) ||
		art["url"] != "https://vimeo.example/123" || art["media_kind"] != "video" || art["image"] != "https://i.vimeocdn.example/x.jpg" {
		t.Fatalf("vimeo entry = %v", art)
	}
	id := art["id"].(string)
	if _, again := study(`{"url":"https://vimeo.example/123"}`); again["article"].(map[string]any)["id"] != id {
		t.Fatal("same media must converge on one entry")
	}
	if got, err := st.GetRSSArticle(id); err != nil || got.GUID != store.VideoGUID("web", "vimeo:123") {
		t.Fatalf("guid = %v %v", got, err)
	}

	// vimeo.com wants a login: the player page is tried next.
	if code, out := study(`{"url":"https://vimeo.com/777"}`); code != 200 || out["article"].(map[string]any)["video_id"] != "web:vimeo:777" ||
		out["article"].(map[string]any)["url"] != "https://player.vimeo.com/video/777" {
		t.Fatalf("vimeo fallback: %d %v", code, out)
	}
	if code, out := study(`{"url":"https://vimeo.com/channels/staff/888"}`); code != 400 || !strings.Contains(out["error"].(string), "logged-in") {
		t.Fatalf("vimeo fallback error kept: %d %v", code, out)
	}

	// Official subtitles through yt-dlp.
	code, out = call(http.MethodGet, "/rss/articles/"+id+"/video/subtitles", "")
	segs, _ := out["segments"].([]any)
	if code != 200 || out["status"] != "ok" || len(segs) != 2 || out["lang"] != "en" {
		t.Fatalf("web subtitles: %d %v", code, out)
	}

	// No subtitles → speech-to-text on the audio yt-dlp downloads.
	code, out = study(`{"url":"https://ted.example/talks/ideas_worth"}`)
	if code != 200 {
		t.Fatalf("ted: %d %v", code, out)
	}
	ted := out["article"].(map[string]any)
	if ted["video_id"] != "web:tedtalk:9001" || ted["image"] != nil {
		t.Fatalf("ted entry (unsafe thumbnail must be dropped) = %v", ted)
	}
	tid := ted["id"].(string)
	if _, out = call(http.MethodGet, "/rss/articles/"+tid+"/video/subtitles", ""); out["status"] != "none" {
		t.Fatalf("ted subtitles: %v", out)
	}
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: asr.URL + "/v1", Model: "m", APIKey: "k", ASRBaseURL: asr.URL + "/v1"}, false); err != nil {
		t.Fatal(err)
	}
	code, out = call(http.MethodPost, "/rss/articles/"+tid+"/video/transcribe", "")
	if code != 200 || out["status"] != "ok" {
		t.Fatalf("ted transcribe: %d %v", code, out)
	}
	if _, out = call(http.MethodGet, "/rss/articles/"+tid+"/video/subtitles", ""); out["status"] != "ok" {
		t.Fatalf("transcript kept: %v", out)
	}

	// Subtitles sent by the extension are kept for web entries too.
	code, out = study(`{"url":"https://vimeo.example/123","subtitles":[{"start":0,"end":1,"text":"From the page."}],"subtitle_lang":"en"}`)
	if code != 200 {
		t.Fatalf("with subtitles: %d %v", code, out)
	}
	if _, out = call(http.MethodGet, "/rss/articles/"+id+"/video/subtitles", ""); len(out["segments"].([]any)) != 1 {
		t.Fatalf("page subtitles: %v", out)
	}

	// A link yt-dlp resolves to YouTube becomes the YouTube entry.
	if _, out = study(`{"url":"https://mirror.example/v/1"}`); out["article"] == nil || out["article"].(map[string]any)["video_id"] != "youtube:dQw4w9WgXcQ" {
		t.Fatalf("mirror: %v", out)
	}

	// Refused: live, playlists, unsupported pages.
	for _, c := range []struct{ url, want string }{
		{"https://live.example/x", "直播"},
		{"https://list.example/x", "播放列表"},
		{"https://plain.example/page", "yt-dlp 也不支持"},
		{"ftp://files.example/a", "http(s)"},
	} {
		code, out := study(`{"url":"` + c.url + `"}`)
		if code != 400 || !strings.Contains(out["error"].(string), c.want) {
			t.Fatalf("%s: %d %v", c.url, code, out)
		}
	}

	// Server mode: no loopback / private hosts, and yt-dlp is not even started.
	m.PublicOnly = func() bool { return true }
	before, _ := os.ReadFile(logPath)
	for _, u := range []string{"http://127.0.0.1:8080/v", "http://10.1.2.3/v", "http://[::1]/v"} {
		code, out := study(`{"url":"` + u + `"}`)
		if code != 400 || !strings.Contains(out["error"].(string), "内网") {
			t.Fatalf("%s: %d %v", u, code, out)
		}
	}
	if after, _ := os.ReadFile(logPath); len(after) != len(before) {
		t.Fatal("yt-dlp must not run for blocked hosts")
	}

	// Without yt-dlp the error says how to get it.
	if err := st.SaveRSSLocalSettings(store.RSSLocalSettings{YtDlpPath: "/nonexistent/yt-dlp"}); err != nil {
		t.Fatal(err)
	}
	m.PublicOnly = nil
	if code, out := study(`{"url":"https://vimeo.example/456"}`); code != 400 || !strings.Contains(out["error"].(string), "yt-dlp") {
		t.Fatalf("no yt-dlp: %d %v", code, out)
	}
}
