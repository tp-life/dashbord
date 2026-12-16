package collect

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/ai"
)

func TestCheckMessages(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG fake"))
	img := ai.ImagePart{MediaType: "image/png", Base64Data: png}
	q := func(imgs ...ai.ImagePart) ai.Message { return ai.Message{Role: "user", Content: "q", Images: imgs} }
	a := ai.Message{Role: "assistant", Content: "a"}
	bad := map[string][]ai.Message{
		"empty":             nil,
		"ends with answer":  {q(), a},
		"too many pictures": {q(img, img), a, q(img, img)},
		"svg":               {q(ai.ImagePart{MediaType: "image/svg+xml", Base64Data: png})},
		"not base64":        {q(ai.ImagePart{MediaType: "image/png", Base64Data: "%%%"})},
		"picture on answer": {q(), {Role: "assistant", Content: "a", Images: []ai.ImagePart{img}}, q()},
		"unknown role":      {{Role: "system", Content: "x"}, q()},
		"oversized picture": {q(ai.ImagePart{MediaType: "image/jpeg", Base64Data: strings.Repeat("A", (maxImageBytes/3+10)*4)})},
	}
	for name, msgs := range bad {
		if _, err := checkMessages(msgs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := checkMessages([]ai.Message{q(img), a, q(img, img)}); err != nil {
		t.Fatalf("three pictures: %v", err)
	}
	// Long histories are trimmed to start on a question.
	long := []ai.Message{}
	for i := 0; i < 40; i++ {
		long = append(long, q(), a)
	}
	long = append(long, q())
	got, err := checkMessages(long)
	if err != nil || len(got) > maxChatTurns || got[0].Role != "user" {
		t.Fatalf("trim: %d %v", len(got), err)
	}
}

// Summaries are cached against the snapshot content: a changed snapshot needs a new one, and
// cached results are served even with no model configured.
func TestItemAICache(t *testing.T) {
	m, h := newTestModule(t, nil)
	m.AI = ai.New(m.st)
	m.Pages = &fakePages{}
	out := call(t, h, http.MethodPost, "/collect/items", `{"kind":"link","url":"https://example.com/a","title":"A"}`, 200)
	id := out["item"].(map[string]any)["id"].(string)
	call(t, h, http.MethodPost, "/collect/items/"+id+"/generate/summary", "", 400) // nothing to read yet
	if err := m.st.SaveCollectSnapshot(id, "<p>first version of the article body</p>"); err != nil {
		t.Fatal(err)
	}
	call(t, h, http.MethodGet, "/collect/items/"+id+"/ai/summary", "", 404)
	call(t, h, http.MethodPost, "/collect/items/"+id+"/generate/summary", "", http.StatusPreconditionFailed)
	call(t, h, http.MethodPost, "/collect/items/"+id+"/generate/poem", "", 400)

	it, _ := m.st.GetCollectItem(id)
	_, hash := m.itemMaterial(it)
	if err := m.st.SaveCollectAI(id, "summary", hash, "要点一", "m1"); err != nil {
		t.Fatal(err)
	}
	got := call(t, h, http.MethodGet, "/collect/items/"+id+"/ai/summary", "", 200)
	if got["content"] != "要点一" {
		t.Fatalf("cached = %#v", got)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/collect/items/"+id+"/generate/summary", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "要点一") || !strings.Contains(rec.Body.String(), `"done":true`) {
		t.Fatalf("generate from cache: %d %s", rec.Code, rec.Body.String())
	}

	if err := m.st.SaveCollectSnapshot(id, "<p>second version, rewritten</p>"); err != nil {
		t.Fatal(err)
	}
	call(t, h, http.MethodGet, "/collect/items/"+id+"/ai/summary", "", 404)

	// Purging the item drops its cache.
	call(t, h, http.MethodDelete, "/collect/trash/"+id, "", 404)
	call(t, h, http.MethodDelete, "/collect/items/"+id, "", 204)
	call(t, h, http.MethodDelete, "/collect/trash/"+id, "", 204)
	if _, err := m.st.GetCollectAI(id, "summary", hash); err == nil {
		t.Fatal("cache kept after delete")
	}
}

func TestPageChatNeedsModel(t *testing.T) {
	m, h := newTestModule(t, nil)
	m.AI = ai.New(m.st)
	call(t, h, http.MethodPost, "/collect/ai/chat", `{"messages":[{"role":"user","content":"hi"}],"page":{"content":"x"}}`, http.StatusPreconditionFailed)
	got := call(t, h, http.MethodGet, "/collect/ai/status", "", 200)
	if got["configured"] != false {
		t.Fatalf("status = %#v", got)
	}
}

func TestHighlightsContext(t *testing.T) {
	m, h := newTestModule(t, nil)
	call(t, h, http.MethodPost, "/collect/items", `{"kind":"text","url":"https://example.com/p","content":"重点 一","note":"我的批注"}`, 200)
	call(t, h, http.MethodPost, "/collect/items", `{"kind":"link","url":"https://example.com/p","title":"page"}`, 200)
	got := m.highlightsContext("https://example.com/p")
	if !strings.Contains(got, "- 重点 一（批注：我的批注）") || strings.Contains(got, "page") {
		t.Fatalf("context = %q", got)
	}
	if m.highlightsContext("") != "" {
		t.Fatal("empty url")
	}
}
