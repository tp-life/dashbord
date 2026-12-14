package rss

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/ai"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type fakeCollectFiles map[string]string

func (f fakeCollectFiles) LocalFile(sha string) (string, bool) {
	p, ok := f[sha]
	return p, ok
}

func TestMediaStudy(t *testing.T) {
	var asrCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ep/talk.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3 fake audio"))
		case "/stream":
			w.Header().Set("Content-Type", "audio/aac")
		case "/v1/audio/transcriptions":
			asrCalls++
			if r.Header.Get("Authorization") != "Bearer asr-key" {
				t.Errorf("auth = %q", r.Header.Get("Authorization"))
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			if r.FormValue("model") != "whisper-large" || r.FormValue("response_format") != "verbose_json" {
				t.Errorf("form = %v", r.Form)
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
			} else {
				f.Close()
			}
			_, _ = w.Write([]byte(`{"language":"english","segments":[{"start":0,"end":2.5,"text":" Hello there. "},{"start":2.5,"end":4,"text":"General Kenobi."}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st := openStore(t)
	installFakeYtDlp(t, st) // plain pages go to yt-dlp last; never run the real one in tests
	m := New(st)
	m.AI = ai.New(st)
	r := chi.NewRouter()
	m.Mount(r)
	call := func(path, body string, viaToken bool) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if viaToken {
			req = req.WithContext(httpx.MarkViaToken(req.Context()))
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// A direct audio link (by extension, and by Content-Type) → stable audio:<sha1> entries.
	code, out := call("/rss/media/study", `{"url":"`+srv.URL+`/ep/talk.mp3"}`, true)
	if code != 200 {
		t.Fatalf("study audio: %d %v", code, out)
	}
	art := out["article"].(map[string]any)
	if art["media_kind"] != "audio" || art["audio"] != srv.URL+"/ep/talk.mp3" || art["title"] != "talk" ||
		art["video_id"] != "audio:"+audioMediaID(srv.URL+"/ep/talk.mp3") {
		t.Fatalf("audio entry = %v", art)
	}
	id := art["id"].(string)
	if _, out2 := call("/rss/media/study", `{"url":"`+srv.URL+`/ep/talk.mp3"}`, false); out2["article"].(map[string]any)["id"] != id {
		t.Fatal("the same link must converge on one entry")
	}
	if code, out = call("/rss/media/study", `{"url":"`+srv.URL+`/stream","title":"直播回放"}`, false); code != 200 || out["article"].(map[string]any)["title"] != "直播回放" {
		t.Fatalf("content-type probe: %d %v", code, out)
	}
	if code, _ = call("/rss/media/study", `{"url":"`+srv.URL+`/page.html"}`, false); code != 400 {
		t.Fatalf("plain page: %d", code)
	}
	// Tokens can only send links.
	if code, _ = call("/rss/media/study", `{"collect_item_id":"x"}`, true); code != 403 {
		t.Fatalf("token with an item id: %d", code)
	}

	// No platform subtitles for audio; a refresh keeps an existing transcript.
	a, _ := st.GetRSSArticle(id)
	if _, _, status, err := m.loadOrFetchSubtitles(context.Background(), a, true); status != "none" || err != nil {
		t.Fatalf("audio subtitles: %s %v", status, err)
	}

	// Speech-to-text needs configuration…
	if code, _ = call("/rss/articles/"+id+"/video/transcribe", ``, false); code != http.StatusPreconditionFailed {
		t.Fatalf("unconfigured transcribe: %d", code)
	}
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: srv.URL + "/v1", Model: "m", APIKey: "chat-key",
		ASRBaseURL: srv.URL + "/v1/", ASRModel: "whisper-large", ASRAPIKey: "asr-key"}, false); err != nil {
		t.Fatal(err)
	}
	code, out = call("/rss/articles/"+id+"/video/transcribe", ``, false)
	if code != 200 || out["status"] != "ok" || out["lang"] != "en" || len(out["segments"].([]any)) != 2 || asrCalls != 1 {
		t.Fatalf("transcribe: %d %v (calls %d)", code, out, asrCalls)
	}
	if _, _, status, _ := m.loadOrFetchSubtitles(context.Background(), a, true); status != "ok" {
		t.Fatalf("forced refresh dropped the transcript: %s", status)
	}

	// A podcast episode → audio entry keeping the episode page; a 收藏 audio file → collect:<id>.
	feed, err := st.CreateRSSFeed(store.RSSFeed{Kind: "rss", URL: "https://pod.example/feed.xml", Title: "播客"})
	if err != nil {
		t.Fatal(err)
	}
	eps, err := st.UpsertRSSArticles(feed.ID, []store.RSSArticle{{GUID: "ep1", URL: "https://pod.example/ep1", Title: "第一期", Audio: srv.URL + "/ep/talk.mp3"}})
	if err != nil {
		t.Fatal(err)
	}
	code, out = call("/rss/media/study", `{"article_id":"`+eps[0].ID+`"}`, false)
	if code != 200 || out["article"].(map[string]any)["id"] != id {
		t.Fatalf("episode with an already studied audio link should reuse it: %d %v", code, out)
	}

	sha := strings.Repeat("ab", 32)
	if err := st.RegisterCollectBlob(store.CollectBlob{SHA256: sha, Name: "lecture.m4a", MIME: "audio/mp4", Size: 10, Local: true}); err != nil {
		t.Fatal(err)
	}
	it, _, err := st.CreateCollectItem(store.CollectItemInput{Kind: "file", Title: "讲座录音", FileSHA256: sha})
	if err != nil {
		t.Fatal(err)
	}
	code, out = call("/rss/media/study", `{"collect_item_id":"`+it.ID+`"}`, false)
	if code != 200 {
		t.Fatalf("collect file: %d %v", code, out)
	}
	ca := out["article"].(map[string]any)
	if ca["video_id"] != "collect:"+it.ID || ca["audio"] != "/api/collect/blobs/"+sha || ca["media_kind"] != "audio" {
		t.Fatalf("collect entry = %v", ca)
	}
	// The file is read locally for speech-to-text.
	local := filepath.Join(t.TempDir(), "lecture.m4a")
	_ = os.WriteFile(local, []byte("audio"), 0o600)
	cid := ca["id"].(string)
	if code, _ = call("/rss/articles/"+cid+"/video/transcribe", ``, false); code != 400 {
		t.Fatalf("collect off: %d", code)
	}
	m.CollectFiles = fakeCollectFiles{sha: local}
	if code, out = call("/rss/articles/"+cid+"/video/transcribe", ``, false); code != 200 || asrCalls != 2 {
		t.Fatalf("collect transcribe: %d %v", code, out)
	}
}
