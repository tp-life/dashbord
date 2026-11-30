package notes

import (
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestAppend(t *testing.T) {
	_, st, h := newTestModule(t)
	c := apiClient{t, h}
	n, _ := st.CreateNote(store.Note{Title: "读书", Content: "已有内容\n\n\n"})
	if code, out := c.do("POST", "/api/notes/"+n.ID+"/append", "", `{"markdown":"> 引用\n\n— [文章](https://x.example)"}`); code != 200 {
		t.Fatalf("append: %d %v", code, out)
	}
	got, _ := st.GetNote(n.ID)
	if got.Content != "已有内容\n\n> 引用\n\n— [文章](https://x.example)\n" {
		t.Fatalf("content: %q", got.Content)
	}
	if code, _ := c.do("POST", "/api/notes/"+n.ID+"/append", "", `{"markdown":"  "}`); code != 400 {
		t.Fatal("empty append must fail")
	}
	if code, _ := c.do("POST", "/api/notes/nope/append", "", `{"markdown":"x"}`); code != 404 {
		t.Fatalf("missing note: %d", code)
	}

	// Locked notes need the tab's unlock session, and stay sealed.
	code, out := c.do("POST", "/api/notes/"+n.ID+"/lock", "", `{"password":"s3cret"}`)
	if code != 200 {
		t.Fatalf("lock: %d %v", code, out)
	}
	tok := out["token"].(string)
	if code, _ := c.do("POST", "/api/notes/"+n.ID+"/append", "", `{"markdown":"第二段"}`); code != 423 {
		t.Fatalf("locked append without session: %d", code)
	}
	code, out = c.do("POST", "/api/notes/"+n.ID+"/append", tok, `{"markdown":"第二段"}`)
	if code != 200 || !strings.HasSuffix(out["content"].(string), "\n\n第二段\n") {
		t.Fatalf("locked append: %d %v", code, out)
	}
	raw, _ := st.GetNote(n.ID)
	l, _ := st.GetNoteLock(n.ID)
	if raw.Content != "" || strings.Contains(string(l.Sealed), "第二段") {
		t.Fatal("appended content must be sealed")
	}
	_, out = c.do("GET", "/api/notes/"+n.ID, tok, "")
	if !strings.Contains(out["content"].(string), "引用") || !strings.HasSuffix(out["content"].(string), "第二段\n") {
		t.Fatalf("read back: %v", out["content"])
	}
}
