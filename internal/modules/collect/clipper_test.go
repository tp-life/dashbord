package collect

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

type fakeNotes struct {
	title, md string
}

func (f *fakeNotes) CreateFromMarkdown(_, title, md string) (*store.Note, error) {
	f.title, f.md = title, md
	return &store.Note{ID: "note-1", Title: title, Content: md}, nil
}

func call(t *testing.T, h http.Handler, method, path, body string, want int) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

// A site extractor's body is stored as is; a body that is too thin falls back to readability.
func TestSnapshotFromExtractedHTML(t *testing.T) {
	m, h := newTestModule(t, nil)
	pages := &fakePages{}
	m.Pages = pages
	out := call(t, h, http.MethodPost, "/collect/items", `{"kind":"link","url":"https://x.com/a/status/1","source":"extension","snapshot":true,
		"page_html":"<html>full</html>","extracted_html":"<p>a long enough tweet thread body text here</p>"}`, 200)
	id := out["item"].(map[string]any)["id"].(string)
	if body, _ := m.st.GetCollectSnapshot(id); !strings.Contains(body, "tweet thread") || pages.fromHTML != 0 {
		t.Fatalf("extracted body not used: %q fromHTML=%d", body, pages.fromHTML)
	}
	call(t, h, http.MethodPost, "/collect/items/"+id+"/snapshot", `{"page_html":"<html>v2</html>","extracted_html":"<p>tiny</p>"}`, 200)
	if body, _ := m.st.GetCollectSnapshot(id); !strings.Contains(body, "captured:") || pages.fromHTML != 1 {
		t.Fatalf("thin extracted body should fall back: %q", body)
	}
	call(t, h, http.MethodPost, "/collect/items/"+id+"/snapshot", `{"extracted_html":"<p><img src=\"https://pbs.twimg.com/a.jpg\"></p>"}`, 200)
	if body, _ := m.st.GetCollectSnapshot(id); !strings.Contains(body, "twimg") || pages.fetched != 0 {
		t.Fatalf("image-only extracted body should be kept without downloading: %q fetched=%d", body, pages.fetched)
	}
}

// Highlight anchors are normalized so both devices store identical meta.
func TestHighlightMetaNormalized(t *testing.T) {
	m, h := newTestModule(t, nil)
	frame := strings.Repeat("ab", 32)
	out := call(t, h, http.MethodPost, "/collect/items", `{"kind":"text","url":"https://example.com/p","content":"hello","source":"extension",
		"meta":{"highlight":{"exact":"  hello ","prefix":"`+strings.Repeat("前", 40)+`","suffix":"after","color":"pink","timestamp_s":12.7,"frame_sha256":"`+strings.ToUpper(frame)+`","tab":3}}}`, 200)
	id := out["item"].(map[string]any)["id"].(string)
	it, _ := m.st.GetCollectItem(id)
	hl := it.Meta["highlight"].(map[string]any)
	if hl["exact"] != "hello" || hl["color"] != "yellow" || hl["frame_sha256"] != frame || hl["tab"] != nil || len([]rune(hl["prefix"].(string))) != 32 {
		t.Fatalf("highlight = %#v", hl)
	}
	if ts, _ := hl["timestamp_s"].(float64); ts != 12 {
		t.Fatalf("timestamp = %#v", hl["timestamp_s"])
	}
	// The frame is protected from GC and pullable on this device.
	if !m.st.CollectBlobReferenced(frame) {
		t.Fatal("frame blob not referenced")
	}
	// Recolor via meta_merge keeps it canonical.
	call(t, h, http.MethodPatch, "/collect/items/"+id, `{"meta_merge":{"highlight":{"exact":"hello","color":"green"}}}`, 200)
	it, _ = m.st.GetCollectItem(id)
	if it.Meta["highlight"].(map[string]any)["color"] != "green" {
		t.Fatalf("recolor: %#v", it.Meta["highlight"])
	}
	// An excerpt embedding a frame image keeps the blob referenced too.
	frame2 := strings.Repeat("cd", 32)
	call(t, h, http.MethodPost, "/collect/items", `{"kind":"text","url":"https://example.com/v","content":"![](/api/collect/blobs/`+frame2+`)","source":"extension"}`, 200)
	if !m.st.CollectBlobReferenced(frame2) {
		t.Fatal("inline frame not referenced")
	}
}

func TestSynthesizeNote(t *testing.T) {
	m, h := newTestModule(t, nil)
	call(t, h, http.MethodPost, "/collect/synthesize-note", `{"url":"https://example.com/a"}`, http.StatusConflict)
	notes := &fakeNotes{}
	m.Notes = notes
	call(t, h, http.MethodPost, "/collect/synthesize-note", `{"url":"https://example.com/a"}`, http.StatusBadRequest)

	page := call(t, h, http.MethodPost, "/collect/items", `{"kind":"link","url":"https://www.youtube.com/watch?v=abc","title":"Talk","source":"extension","meta":{"site":"YouTube"}}`, 200)
	add := func(body string) {
		call(t, h, http.MethodPost, "/collect/items", body, 200)
		time.Sleep(5 * time.Millisecond)
	}
	add(`{"kind":"text","url":"https://www.youtube.com/watch?v=abc","content":"plain highlight","note":"my thought","source":"extension","meta":{"highlight":{"exact":"plain highlight"}}}`)
	add(`{"kind":"text","url":"https://www.youtube.com/watch?v=abc","content":"later scene","source":"extension","meta":{"highlight":{"timestamp_s":754}}}`)
	add(`{"kind":"text","url":"https://www.youtube.com/watch?v=abc","content":"early scene","source":"extension","meta":{"highlight":{"timestamp_s":5,"frame_sha256":"` + strings.Repeat("ef", 32) + `"}}}`)

	// A time point from the extension's 视频 tab: meta.video, frame stored as the item's file.
	vframe := strings.Repeat("a1", 32)
	if err := m.st.RegisterCollectBlob(store.CollectBlob{SHA256: vframe, Size: 4, MIME: "image/webp", Name: "frame.webp", Local: true}); err != nil {
		t.Fatal(err)
	}
	add(`{"kind":"text","url":"https://www.youtube.com/watch?v=abc","content":"[06:40] middle scene","file_sha256":"` + vframe + `","source":"extension","meta":{"video":{"timestamp_s":400.4,"url":"https://www.youtube.com/watch?v=abc&t=400s","platform":"youtube","frame_sha256":"` + vframe + `"}}}`)

	out := call(t, h, http.MethodPost, "/collect/synthesize-note", `{"url":"https://youtube.com/watch?v=abc"}`, 200)
	if out["count"].(float64) != 4 {
		t.Fatalf("count = %v", out["count"])
	}
	md := notes.md
	if notes.title != "读书笔记 · Talk" || !strings.Contains(md, "来源：[Talk](https://www.youtube.com/watch?v=abc) · YouTube") {
		t.Fatalf("header:\n%s", md)
	}
	pageID := page["item"].(map[string]any)["id"].(string)
	if !strings.Contains(md, `data-collect="`+pageID+`"`) || !strings.Contains(md, "共 4 处") {
		t.Fatalf("page card / count:\n%s", md)
	}
	early, middle, late, plain := strings.Index(md, "early scene"), strings.Index(md, "middle scene"), strings.Index(md, "later scene"), strings.Index(md, "plain highlight")
	if !(early < middle && middle < late && late < plain) {
		t.Fatalf("order early=%d middle=%d late=%d plain=%d:\n%s", early, middle, late, plain, md)
	}
	if !strings.Contains(md, "> **[6:40](https://www.youtube.com/watch?t=400s&v=abc)**\n> middle scene\n> ![](/api/collect/blobs/"+vframe+")") {
		t.Fatalf("video time point:\n%s", md)
	}
	if !m.st.CollectBlobReferenced(vframe) {
		t.Fatal("time point frame must stay referenced (not GC'd)")
	}
	if !strings.Contains(md, "> **[12:34](https://www.youtube.com/watch?t=754s&v=abc)**") || !strings.Contains(md, "> ![](/api/collect/blobs/"+strings.Repeat("ef", 32)+")") {
		t.Fatalf("time marks:\n%s", md)
	}
	if !strings.Contains(md, "> plain highlight\n\nmy thought\n") {
		t.Fatalf("remark:\n%s", md)
	}
	it, _ := m.st.GetCollectItem(pageID)
	if len(it.NoteLinks) == 0 {
		t.Fatal("page item has no derived note link")
	}
}

func TestWithTimestamp(t *testing.T) {
	cases := map[string]string{
		"https://www.bilibili.com/video/BV1xx?p=2": "https://www.bilibili.com/video/BV1xx?p=2&t=90",
		"https://youtu.be/abc":                     "https://youtu.be/abc?t=90s",
		"https://example.com/talk.mp4":             "https://example.com/talk.mp4#t=90",
	}
	for in, want := range cases {
		if got := WithTimestamp(in, 90); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
	if FormatTimestamp(3725) != "1:02:05" || FormatTimestamp(65) != "1:05" {
		t.Fatal("format")
	}
}
