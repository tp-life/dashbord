package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestMoveNoteOrder(t *testing.T) {
	s := openTodoTestStore(t)
	ids := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d"} {
		x, _ := s.CreateNote(Note{Title: n})
		ids[n] = x.ID
	}
	order := func(parent string) string {
		l, _ := s.noteSiblings(parent)
		var b strings.Builder
		for _, n := range l {
			x, _ := s.GetNote(n.id)
			b.WriteString(x.Title)
		}
		return b.String()
	}
	move := func(id, parent, before, want string) {
		t.Helper()
		was, _ := s.GetNote(ids[id])
		n, err := s.MoveNote(ids[id], ids[parent], ids[before])
		if err != nil {
			t.Fatal(err)
		}
		if got := order(ids[parent]); got != want {
			t.Fatalf("order = %s, want %s", got, want)
		}
		if was.ParentID == n.ParentID && !was.UpdatedAt.Equal(n.UpdatedAt) {
			t.Fatal("reordering changed updated_at")
		}
	}
	move("d", "", "b", "adbc")
	move("a", "", "", "dbca")
	move("a", "", "d", "adbc")
	// Until the gap between two neighbours is used up.
	for i := 0; i < 30; i++ {
		move("b", "", "d", "abdc")
		move("d", "", "b", "adbc")
	}
	x, _ := s.CreateNote(Note{Title: "e"})
	ids["e"] = x.ID
	if got := order(""); got != "adbce" {
		t.Fatalf("new page not last: %s", got)
	}
	move("e", "a", "", "e")
	move("c", "a", "e", "ce")
	if _, err := s.MoveNote(ids["a"], ids["e"], ""); err == nil {
		t.Fatal("moved a page under its own sub-page")
	}
	if _, err := s.MoveNote(ids["b"], "", ids["e"]); err == nil {
		t.Fatal("accepted a target that is not a sibling")
	}
}

func TestNoteTags(t *testing.T) {
	s := openTodoTestStore(t)
	n, _ := s.CreateNote(Note{Title: "甲", Content: "内容 关键词", Tags: []string{" #工作 ", "Go", "go", "a b,c", ""}})
	if !reflect.DeepEqual(n.Tags, []string{"Go", "a-b-c", "工作"}) {
		t.Fatalf("tags = %q", n.Tags)
	}
	_, _ = s.CreateNote(Note{Title: "乙", Content: "关键词"})
	for q, want := range map[string]int{"tag:GO": 1, "tag:工作 关键词": 1, "tag:工作 没有": 0, "关键词": 2, "tag:go tag:无": 0} {
		if l, _ := s.ListNotes(q); len(l) != want {
			t.Fatalf("%q: %d notes, want %d", q, len(l), want)
		}
	}
	if got, _ := s.GetNote(n.ID); !reflect.DeepEqual(got.Tags, n.Tags) {
		t.Fatalf("stored tags = %q", got.Tags)
	}
}
