package rss

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// fakeBilibili serves the view, player and subtitle APIs plus a b23.tv-style redirect.
func fakeBilibili(t *testing.T, withSubs bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == "" && strings.HasPrefix(r.URL.Path, "/x/") {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		switch r.URL.Path {
		case "/x/web-interface/view":
			_, _ = w.Write([]byte(`{"code":0,"data":{"bvid":"BV1xx411c7mD","aid":1,"cid":100,"title":"Go 调度器讲解","pic":"http://i0.hdslb.com/a.jpg","duration":600,
				"owner":{"name":"UP主"},"pages":[{"cid":100,"page":1,"part":"上","duration":300},{"cid":200,"page":2,"part":"下","duration":300}]}}`))
		case "/x/player/v2":
			if r.URL.Query().Get("cid") != "200" {
				t.Errorf("cid = %s, want the ?p=2 part", r.URL.Query().Get("cid"))
			}
			if !withSubs {
				_, _ = w.Write([]byte(`{"code":0,"data":{"subtitle":{"subtitles":[]}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"subtitle":{"subtitles":[{"lan":"en","subtitle_url":"` + srv.URL + `/sub/en.json"},{"lan":"ai-zh","subtitle_url":"` + srv.URL + `/sub/zh.json"}]}}}`))
		case "/sub/zh.json":
			_, _ = w.Write([]byte(`{"body":[{"from":3.5,"to":5,"content":"第二句"},{"from":0.5,"to":3,"content":"第一句"},{"from":6,"to":6,"content":"  "}]}`))
		case "/sub/en.json":
			_, _ = w.Write([]byte(`{"body":[{"from":0,"to":1,"content":"english"}]}`))
		case "/short":
			http.Redirect(w, r, "https://www.bilibili.com/video/BV1xx411c7mD/?p=2&share_source=copy", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := bilibiliAPI
	bilibiliAPI = srv.URL
	t.Cleanup(func() { bilibiliAPI = old })
	return srv
}

func TestBilibiliSubtitles(t *testing.T) {
	srv := fakeBilibili(t, true)
	m := New(openStore(t))
	segs, lang, err := m.fetchBilibiliSubtitles(context.Background(), "BV1xx411c7mD", "https://www.bilibili.com/video/BV1xx411c7mD/?p=2")
	if err != nil {
		t.Fatal(err)
	}
	// AI Chinese beats English; empty cues dropped; sorted by time.
	if lang != "zh" || len(segs) != 2 || segs[0].Text != "第一句" || segs[1].Start != 3.5 {
		t.Fatalf("lang=%q segs=%+v", lang, segs)
	}
	// b23.tv style short links resolve through the redirect (no automatic following).
	target, err := m.redirectTarget(context.Background(), srv.URL+"/short")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ParseVideoURL(target)
	if err != nil || ref.VideoID != "BV1xx411c7mD" || ref.URL != "https://www.bilibili.com/video/BV1xx411c7mD/?p=2" {
		t.Fatalf("redirect → %q → %+v %v", target, ref, err)
	}
}

func TestPasteBilibiliWithSubtitles(t *testing.T) {
	fakeBilibili(t, false)
	st := openStore(t)
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)
	post := func(path, body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := post("/rss/video/paste", `{"url":"https://www.bilibili.com/video/BV1xx411c7mD/?p=2","subtitle_lang":"zh",
		"subtitles":[{"start":1,"end":2,"text":"页面里的字幕"},{"start":2,"end":0,"text":"<i>第二条</i>"}]}`)
	if code != 200 {
		t.Fatalf("paste: %d %v", code, out)
	}
	art := out["article"].(map[string]any)
	if art["title"] != "Go 调度器讲解 · P2 下" || art["author"] != "UP主" || art["image"] != "https://i0.hdslb.com/a.jpg" || out["subtitles"].(float64) != 2 {
		t.Fatalf("article = %v (subs %v)", art, out["subtitles"])
	}
	id := art["id"].(string)
	a, _ := st.GetRSSArticle(id)
	segs, lang, status, err := m.loadOrFetchSubtitles(context.Background(), a, false)
	if err != nil || status != "ok" || lang != "zh" || len(segs) != 2 || segs[1].Text != "第二条" || segs[1].End <= segs[1].Start {
		t.Fatalf("cached subs: %v %s %s %+v", err, status, lang, segs)
	}
	// Re-pasting the same video converges on one entry; later uploads replace the transcript.
	code, out = post("/rss/video/paste", `{"url":"https://m.bilibili.com/video/BV1xx411c7mD?p=2"}`)
	if code != 200 || out["article"].(map[string]any)["id"] != id {
		t.Fatalf("re-paste: %d %v", code, out)
	}
	code, out = post("/rss/articles/"+id+"/video/subtitles", `{"subtitles":[{"start":0,"end":1,"text":"新字幕"}]}`)
	if code != 200 || out["segments"].(float64) != 1 {
		t.Fatalf("upload: %d %v", code, out)
	}
	if code, _ = post("/rss/articles/"+id+"/video/subtitles", `{"subtitles":[{"start":0,"end":1,"text":"  "}]}`); code != 400 {
		t.Fatalf("empty upload: %d", code)
	}
}

func TestNormalizeSegments(t *testing.T) {
	nan := 0.0
	nan = nan / nan
	got := NormalizeSegments([]SubtitleSegment{{Start: 5, End: 4, Text: "b"}, {Start: -1, Text: "x"}, {Start: nan, Text: "y"}, {Start: 1, End: 2, Text: "a\nline"}, {Start: 9, Text: "c"}})
	if len(got) != 3 || got[0].Text != "a line" || got[1].End != 9 || got[2].End != 11 {
		t.Fatalf("%+v", got)
	}
}
