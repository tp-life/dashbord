package store

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNoteLinksIndex(t *testing.T) {
	s := openTodoTestStore(t)
	dst, _ := s.CreateNote(Note{Title: "目标"})
	src, _ := s.CreateNote(Note{Title: "来源", Content: "# 题\n\n参考 [旧\\]名](#notes/" + dst.ID + ") 的**第二节**。\n"})
	backs := func() []NoteBacklink {
		t.Helper()
		l, err := s.ListNoteBacklinks(dst.ID)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if l := backs(); len(l) != 1 || l[0].ID != src.ID || !strings.Contains(l[0].Context, "参考 旧") || !strings.Contains(l[0].Context, "第二节") {
		t.Fatalf("backlinks = %+v", l)
	}
	// Removing the link, adding it back, trash and restore.
	none, again := "无链接", "[x](#notes/"+dst.ID+")"
	_, _ = s.UpdateNote(src.ID, NotePatch{Content: &none})
	if l := backs(); len(l) != 0 {
		t.Fatalf("after removing the link: %+v", l)
	}
	_, _ = s.UpdateNote(src.ID, NotePatch{Content: &again})
	batch, _, _ := s.TrashNote(src.ID, "d")
	if l := backs(); len(l) != 0 {
		t.Fatalf("trashed note listed: %+v", l)
	}
	_, _ = s.RestoreTrashBatch(batch)
	if l := backs(); len(l) != 1 {
		t.Fatalf("restored note missing: %+v", l)
	}
	// A title change keeps the index; locking drops it, unlocking brings it back.
	title := "新标题"
	_, _ = s.UpdateNote(src.ID, NotePatch{Title: &title})
	if l := backs(); len(l) != 1 || l[0].Title != title {
		t.Fatalf("after rename: %+v", l)
	}
	count := func() (n int) {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM note_links`).Scan(&n)
		return n
	}
	if err := s.SetNoteLock(src.ID, NoteLock{Salt: []byte("s"), Iter: 1, Sealed: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Fatal("links of a locked note stay in plain text")
	}
	if err := s.ClearNoteLock(src.ID, again); err != nil {
		t.Fatal(err)
	}
	// Sync writes and a full rebuild agree.
	if err := s.SyncUpsertNote(NoteSyncRow{ID: "synced-note-1", Title: "同步", Content: again}); err != nil {
		t.Fatal(err)
	}
	if count() != 2 {
		t.Fatalf("links = %d, want 2", count())
	}
	if err := s.RebuildAllNoteLinks(); err != nil || count() != 2 {
		t.Fatalf("rebuild: %v, links = %d", err, count())
	}
	if l, err := s.ListNoteLinks(); err != nil || len(l) != 2 || l[0].Target != dst.ID {
		t.Fatalf("graph = %+v, %v", l, err)
	}
	if _, _, err := s.PurgeNote(src.ID); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Fatalf("links after purge = %d", count())
	}
}

func TestNoteSearchSnippet(t *testing.T) {
	long := strings.Repeat("前文填充汉字。", 400) + "\n\n- 这里有 **Needle** 关键词\n\n" + strings.Repeat("后文。", 400)
	got := NoteSearchSnippet(long, "needle")
	if !strings.Contains(got, "这里有 Needle 关键词") || !utf8.ValidString(got) || len([]rune(got)) > excerptRunes+2 {
		t.Fatalf("snippet = %q", got)
	}
	if got := NoteSearchSnippet(long, "填充"); !utf8.ValidString(got) || !strings.Contains(got, "填充") {
		t.Fatalf("snippet = %q", got)
	}
	// Only the URL matches: fall back to the normal excerpt.
	if got := NoteSearchSnippet("见 [文档](https://zzz.example)", "zzz"); got != "见 文档" {
		t.Fatalf("snippet = %q", got)
	}
	if got := NoteExcerpt("a" + strings.Repeat("汉", 3000)); !utf8.ValidString(got) {
		t.Fatal("excerpt cut a character in half")
	}
}

func TestStripNoteLinks(t *testing.T) {
	in := "看 [甲](#notes/12345678-abcd) 和 [外链](https://x.y)"
	if got := StripNoteLinks(in); got != "看 甲 和 [外链](https://x.y)" {
		t.Fatalf("got %q", got)
	}
}
