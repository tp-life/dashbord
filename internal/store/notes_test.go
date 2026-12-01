package store_test

import (
	"errors"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestNotesTreeAndDelete(t *testing.T) {
	st := openTestStore(t)
	root, err := st.CreateNote(store.Note{Title: "项目", Content: "# 标题\n\n- [ ] 待办 **加粗**"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateNote(store.Note{Title: "子页", ParentID: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	grand, err := st.CreateNote(store.Note{Title: "孙页", ParentID: child.ID})
	if err != nil {
		t.Fatal(err)
	}
	// cycles are refused
	if _, err := st.UpdateNote(root.ID, store.NotePatch{ParentID: &grand.ID}); err == nil {
		t.Fatal("moving a page under its descendant must fail")
	}
	list, err := st.ListNotes("待办")
	if err != nil || len(list) != 1 || list[0].ID != root.ID {
		t.Fatalf("search: %v %+v", err, list)
	}
	if list[0].Content != "" || list[0].Excerpt != "标题 待办 加粗" {
		t.Fatalf("list should carry excerpt only, got content=%q excerpt=%q", list[0].Content, list[0].Excerpt)
	}
	if l, _ := st.ListNotes("100%"); len(l) != 0 {
		t.Fatalf("LIKE wildcards must be escaped, got %d", len(l))
	}

	ev, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: "会", StartAt: time.Now(), NoteID: grand.ID, RemindMinutes: store.NoReminder})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.DeleteNote(root.ID)
	if err != nil || n != 3 {
		t.Fatalf("delete: n=%d err=%v", n, err)
	}
	if _, err := st.GetNote(grand.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sub-pages must be deleted, got %v", err)
	}
	got, err := st.GetScheduleEvent(ev.ID)
	if err != nil || got.NoteID != "" {
		t.Fatalf("event link must be cleared: %+v %v", got, err)
	}
}

func TestScheduleEventValidation(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: " ", StartAt: time.Now()}); err == nil {
		t.Fatal("empty title must fail")
	}
	if _, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: "x", StartAt: time.Now(), Repeat: "hourly"}); err == nil {
		t.Fatal("unknown repeat must fail")
	}
	start := time.Now().Add(time.Hour)
	e, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: "x", StartAt: start, EndAt: start.Add(-time.Hour), RemindMinutes: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !e.EndAt.Equal(e.StartAt) || e.Repeat != store.RepeatNone {
		t.Fatalf("end before start should collapse to start, repeat default none: %+v", e)
	}
	if err := st.SetEventReminded(e.ID, start); err != nil {
		t.Fatal(err)
	}
	e.StartAt = start.Add(time.Hour)
	upd, err := st.UpdateScheduleEvent(e.ID, *e)
	if err != nil || upd.RemindedAt != nil {
		t.Fatalf("moving an event must re-arm its reminder: %+v %v", upd, err)
	}
}
