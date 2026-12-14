package notes

import (
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestRenderFlashNote(t *testing.T) {
	f := FlashNote{Date: "2026-12-14", Time: "17:05", Title: "Go [调度]", URL: "https://example.com/a", Quote: "第一行\n第二行", Note: "我的理解"}
	got := RenderFlashNote(store.DefaultClipTemplate, f)
	want := "### 17:05 · [Go \\[调度\\]](https://example.com/a)\n> 第一行\n> 第二行\n\n我的理解"
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	// No source, no quote: the link collapses and blank lines do not pile up.
	got = RenderFlashNote(store.DefaultClipTemplate, FlashNote{Time: "08:00", Note: "随便记"})
	if got != "### 08:00 · 随手闪记\n\n随便记" {
		t.Fatalf("bare: %q", got)
	}
	if RenderFlashNote("x", FlashNote{Markdown: "  raw  "}) != "raw" {
		t.Fatal("markdown passthrough")
	}
}

func TestDailyAppend(t *testing.T) {
	_, st, h := newTestModule(t)
	c := apiClient{t, h}
	if code, _ := c.do("POST", "/api/notes/daily/append", "", `{"date":"2026-02-30","note":"x"}`); code != 400 {
		t.Fatalf("bad date: %d", code)
	}
	if code, _ := c.do("POST", "/api/notes/daily/append", "", `{"date":"2026-12-14"}`); code != 400 {
		t.Fatalf("empty: %d", code)
	}
	code, out := c.do("GET", "/api/notes/daily/status?date=2026-12-14", "", "")
	if code != 200 || out["exists"] != false || out["note_id"] != store.DailyNoteID("2026-12-14") || out["folder_title"] != "每日笔记" {
		t.Fatalf("status before: %d %v", code, out)
	}
	for _, body := range []string{
		`{"date":"2026-12-14","time":"09:00","title":"A","url":"https://a.example","quote":"q1","note":"n1"}`,
		`{"date":"2026-12-14","time":"10:30","note":"n2"}`,
	} {
		if code, out := c.do("POST", "/api/notes/daily/append", "", body); code != 200 || out["note_id"] != store.DailyNoteID("2026-12-14") {
			t.Fatalf("append: %d %v", code, out)
		}
	}
	n, err := st.GetNote(store.DailyNoteID("2026-12-14"))
	if err != nil || n.Title != "2026-12-14" || n.ParentID != store.DailyNotesRootID() {
		t.Fatalf("daily note: %+v %v", n, err)
	}
	if !strings.Contains(n.Content, "### 09:00 · [A](https://a.example)\n> q1\n\nn1\n\n### 10:30 · 随手闪记\n\nn2\n") {
		t.Fatalf("content: %q", n.Content)
	}
	root, _ := st.GetNote(store.DailyNotesRootID())
	if root.Title != "每日笔记" {
		t.Fatalf("root: %+v", root)
	}
	// Deleting the daily note then appending again restores it instead of failing.
	if _, _, err := st.TrashNote(n.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if code, out := c.do("POST", "/api/notes/daily/append", "", `{"date":"2026-12-14","note":"n3"}`); code != 200 {
		t.Fatalf("append after delete: %d %v", code, out)
	}
	n, _ = st.GetNote(n.ID)
	if n.DeletedAt != nil || !strings.HasSuffix(n.Content, "n3\n") {
		t.Fatalf("restored: %+v", n)
	}
	// Custom folder title and template from the settings.
	ns, _ := st.GetNotesSettings()
	ns.ClipTemplate = "- {{time}} {{note}}"
	_ = st.SaveNotesSettings(ns)
	c.do("POST", "/api/notes/daily/append", "", `{"date":"2026-12-15","time":"07:00","note":"早"}`)
	n2, _ := st.GetNote(store.DailyNoteID("2026-12-15"))
	if n2.Content != "- 07:00 早\n" {
		t.Fatalf("custom template: %q", n2.Content)
	}
}
