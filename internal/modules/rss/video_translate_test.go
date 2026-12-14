package rss

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"dashbord/internal/ai"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestParseTranslationLines(t *testing.T) {
	raw := "好的：\n```json\n{\"i\": 3, \"text\": \"三\"}\n{\"i\":1,\"text\":\"一\"}\n{\"i\":1,\"text\":\"重复\"}\n{\"i\":9,\"text\":\"越界\"}\n{\"i\":2,\"text\":\"  \"}\nnot json {\"i\":\n```"
	got := parseTranslationLines(raw, []int{1, 2, 3})
	if len(got) != 2 || got[1] != "一" || got[3] != "三" {
		t.Fatalf("%v", got)
	}
}

func TestTranslationBatches(t *testing.T) {
	var segs []SubtitleSegment
	for i := 0; i < 100; i++ {
		segs = append(segs, SubtitleSegment{Start: float64(i), End: float64(i + 1), Text: "hello world"})
	}
	b := translationBatches(segs, map[int]string{0: "x", 50: "y"})
	n := 0
	for _, x := range b {
		if len(x) > translateBatchSegs {
			t.Fatalf("batch too big: %d", len(x))
		}
		n += len(x)
	}
	if n != 98 || b[0][0] != 1 {
		t.Fatalf("batches %v", b)
	}
	long := []SubtitleSegment{{Text: strings.Repeat("a", 3000)}, {Text: strings.Repeat("b", 3000)}}
	if len(translationBatches(long, map[int]string{})) != 2 {
		t.Fatal("char bound")
	}
}

// The model drops a line in the first round: the gap keeps the original, done stays false, and the
// next request translates only the missing segment. Changed subtitles invalidate the translation.
func TestTranslateResume(t *testing.T) {
	st := openStore(t)
	var calls int32
	var lastPrompt string
	inRe := regexp.MustCompile(`\{"i":(\d+),"text":"([^"]*)"\}`)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		lastPrompt = req.Messages[len(req.Messages)-1].Content
		n := atomic.AddInt32(&calls, 1)
		var out strings.Builder
		for _, m := range inRe.FindAllStringSubmatch(lastPrompt, -1) {
			if n == 1 && m[1] == "1" {
				continue // dropped
			}
			fmt.Fprintf(&out, "{\"i\":%s,\"text\":\"译:%s\"}\n", m[1], m[2])
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": out.String()}}}})
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + string(b) + "\n\ndata: [DONE]\n\n"))
	}))
	defer llm.Close()
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: llm.URL, Model: "m", APIKey: "k"}, false); err != nil {
		t.Fatal(err)
	}
	m := New(st)
	m.AI = ai.New(st)
	r := chi.NewRouter()
	m.Mount(r)
	art, err := st.UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Talk", "Speaker", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := m.savePastedSubtitles("youtube:dQw4w9WgXcQ", pastedSubtitles{SubtitleLang: "en", Subtitles: []SubtitleSegment{{0, 1, "one"}, {1, 2, "two"}, {2, 3, "three"}}}); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	outboxBefore, err := st.CountSyncOutbox()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// Translations are a regenerable cache (cache.db): nothing for sync to push.
		if after, _ := st.CountSyncOutbox(); fmt.Sprint(after) != fmt.Sprint(outboxBefore) {
			t.Errorf("translation recorded sync changes: %v → %v", outboxBefore, after)
		}
	}()
	do := func(method, q string) (int, string) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, "/rss/articles/"+art.ID+"/video/translate"+q, nil))
		return rec.Code, rec.Body.String()
	}
	get := func() translationView {
		_, body := do(http.MethodGet, "?lang=zh-CN")
		var v translationView
		_ = json.Unmarshal([]byte(body), &v)
		return v
	}
	if code, _ := do(http.MethodPost, "?lang=../x"); code != 400 {
		t.Fatalf("bad lang: %d", code)
	}
	if code, _ := do(http.MethodPost, "?lang=en"); code != 400 {
		t.Fatalf("same language should be refused: %d", code)
	}
	code, body := do(http.MethodPost, "?lang=zh-CN")
	if code != 200 || !strings.Contains(body, `"complete":false`) || !strings.Contains(body, "译:one") {
		t.Fatalf("first: %d %s", code, body)
	}
	if !strings.Contains(lastPrompt, "视频标题：Talk") {
		t.Fatalf("prompt lacks context: %s", lastPrompt)
	}
	if v := get(); v.Done || len(v.Segments) != 2 {
		t.Fatalf("after first: %+v", v)
	}
	code, body = do(http.MethodPost, "?lang=zh-CN")
	if code != 200 || !strings.Contains(body, `"complete":true`) || !strings.Contains(lastPrompt, `"i":1`) || strings.Contains(lastPrompt, `"i":0`) {
		t.Fatalf("resume: %s / prompt %s", body, lastPrompt)
	}
	if v := get(); !v.Done || len(v.Segments) != 3 || v.Segments[1].Text != "译:two" {
		t.Fatalf("after resume: %+v", v)
	}
	// Complete translations are served without calling the model.
	before := atomic.LoadInt32(&calls)
	if _, body = do(http.MethodPost, "?lang=zh-CN"); !strings.Contains(body, `"complete":true`) || atomic.LoadInt32(&calls) != before {
		t.Fatalf("cached: %s", body)
	}
	// New subtitles invalidate it.
	_, _ = m.savePastedSubtitles("youtube:dQw4w9WgXcQ", pastedSubtitles{SubtitleLang: "en", Subtitles: []SubtitleSegment{{0, 1, "changed"}}})
	if v := get(); len(v.Segments) != 0 {
		t.Fatalf("stale translation served: %+v", v)
	}
}
