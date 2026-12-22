package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modprojects "github.com/tp-life/dashbord/modules/projects"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
)

func openTodoTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(dir, "test.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestTodoListsCRUDAndDeleteFallback(t *testing.T) {
	st := openTodoTestStore(t)

	l1, err := st.ScheduleStore().CreateTodoList(modschedule.TodoList{Name: "工作", Color: "#3b6cf6", Icon: "briefcase"})
	if err != nil {
		t.Fatal(err)
	}
	if l1.ID == "" || l1.Name != "工作" || l1.SortOrder != 1 {
		t.Fatalf("unexpected list: %+v", l1)
	}
	l1, err = st.ScheduleStore().UpdateTodoList(l1.ID, modschedule.TodoList{Name: "核心工作", Color: "#10b981", Icon: "star", SortOrder: 2})
	if err != nil || l1.Name != "核心工作" || l1.Color != "#10b981" {
		t.Fatalf("update failed: %v %+v", err, l1)
	}

	td, err := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		ListID: l1.ID,
		Title:  "整理方案",
		Tags:   []string{"规划", "GTD", "规划"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(td.Tags) != 2 {
		t.Fatalf("expected deduped tags, got %v", td.Tags)
	}

	lists, err := st.ScheduleStore().ListTodoLists()
	if err != nil || len(lists) != 1 || lists[0].TodoCount != 1 {
		t.Fatalf("list counts mismatch: %v %+v", err, lists)
	}

	// Deleting a list must move its todos back to Inbox without deleting them.
	if err := st.ScheduleStore().DeleteTodoList(l1.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.ScheduleStore().GetScheduleTodo(td.ID)
	if err != nil {
		t.Fatalf("todo should survive list deletion: %v", err)
	}
	if got.ListID != "" {
		t.Fatalf("expected todo to fall back to inbox (empty list_id), got %q", got.ListID)
	}
}

func TestTodoSubtasksAndCascadeDelete(t *testing.T) {
	st := openTodoTestStore(t)

	td, err := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		Title: "发布准备",
		Subtasks: []modschedule.TodoSubtask{
			{Title: "跑单测"},
			{Title: "构建前端"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(td.Subtasks) != 2 || td.Subtasks[0].Title != "跑单测" {
		t.Fatalf("initial subtasks mismatch: %+v", td.Subtasks)
	}

	sub3, err := st.ScheduleStore().CreateTodoSubtask(td.ID, "打 Tag")
	if err != nil {
		t.Fatal(err)
	}
	done := true
	renamed := "打正式 Tag"
	sub3, err = st.ScheduleStore().UpdateTodoSubtask(td.ID, sub3.ID, &renamed, &done, nil)
	if err != nil || !sub3.Done || sub3.Title != "打正式 Tag" {
		t.Fatalf("update subtask failed: %v %+v", err, sub3)
	}
	if err := st.ScheduleStore().DeleteTodoSubtask(td.ID, td.Subtasks[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.ScheduleStore().GetScheduleTodo(td.ID)
	if err != nil || len(got.Subtasks) != 2 {
		t.Fatalf("expected 2 subtasks after delete, got %v %+v", err, got)
	}

	// Deleting parent todo cascades to subtasks.
	if err := st.ScheduleStore().DeleteScheduleTodo(td.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM schedule_todo_subtasks WHERE todo_id=?`, td.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 subtasks after parent delete, got %d", count)
	}
}

func TestRepeatingTodoToggleAndSubtaskReset(t *testing.T) {
	st := openTodoTestStore(t)
	loc := time.FixedZone("CST", 8*3600)

	// 1. Overdue weekly todo: completing it on 2030-05-20 (Monday) when due was 2030-05-01 (Wednesday)
	// should advance to the next Wednesday on or after today: 2030-05-22!
	due := time.Date(2030, 5, 1, 9, 0, 0, 0, loc)
	until := time.Date(2030, 6, 1, 23, 59, 0, 0, loc)
	td, err := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		Title:         "周报",
		Description:   "总结本周进展",
		Priority:      modschedule.TodoPriorityHigh,
		Tags:          []string{"工作"},
		DueAt:         &due,
		AllDay:        false,
		RemindMinutes: 15,
		Repeat:        modschedule.RepeatWeekly,
		RepeatUntil:   &until,
		Subtasks: []modschedule.TodoSubtask{
			{Title: "收集数据", Done: true},
			{Title: "发邮件", Done: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2030, 5, 20, 10, 0, 0, 0, loc) // Monday
	completed, next, err := st.ScheduleStore().ToggleScheduleTodo(td.ID, true, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if !completed.Done || completed.DoneAt == nil || completed.Repeat != modschedule.RepeatNone {
		t.Fatalf("completed record not locked properly: %+v", completed)
	}
	if len(completed.Subtasks) != 2 || !completed.Subtasks[0].Done {
		t.Fatalf("completed subtasks snapshot lost: %+v", completed.Subtasks)
	}
	if next == nil {
		t.Fatal("expected next occurrence todo")
	}
	wantNext := time.Date(2030, 5, 22, 9, 0, 0, 0, loc) // Wednesday >= 2030-05-20
	if next.DueAt == nil || !next.DueAt.In(loc).Equal(wantNext) {
		t.Fatalf("next due = %v, want %v", next.DueAt, wantNext)
	}
	if next.Done || next.Repeat != modschedule.RepeatWeekly || next.RemindMinutes != 15 || next.Priority != modschedule.TodoPriorityHigh {
		t.Fatalf("next todo metadata mismatch: %+v", next)
	}
	if len(next.Subtasks) != 2 || next.Subtasks[0].Done || next.Subtasks[1].Done {
		t.Fatalf("expected cloned subtasks reset to undone, got %+v", next.Subtasks)
	}

	// 2. Completing past repeat_until stops spawning new todos.
	lateNow := time.Date(2030, 6, 5, 10, 0, 0, 0, loc)
	comp2, next2, err := st.ScheduleStore().ToggleScheduleTodo(next.ID, true, lateNow, loc)
	if err != nil {
		t.Fatal(err)
	}
	if !comp2.Done || next2 != nil {
		t.Fatalf("expected no next todo past repeat_until, got comp=%v next=%+v", comp2.Done, next2)
	}

	// 3. Weekdays skips Saturday and Sunday.
	fri := time.Date(2030, 5, 17, 0, 0, 0, 0, loc) // Friday
	gotMon, ok := modschedule.NextRepeatDue(fri, true, modschedule.RepeatRule{Repeat: modschedule.RepeatWeekdays}, fri, loc)
	if !ok || gotMon.Weekday() != time.Monday || gotMon.Day() != 20 {
		t.Fatalf("weekdays from Fri = %v (%v), want Mon May 20", gotMon, ok)
	}

	// 4. Monthly 31st clamps to Feb 28 in non-leap year.
	jan31 := time.Date(2030, 1, 31, 0, 0, 0, 0, loc)
	gotFeb, ok := modschedule.NextRepeatDue(jan31, true, modschedule.RepeatRule{Repeat: modschedule.RepeatMonthly}, jan31, loc)
	if !ok || gotFeb.Month() != time.February || gotFeb.Day() != 28 {
		t.Fatalf("monthly from Jan 31 = %v (%v), want Feb 28", gotFeb, ok)
	}

	// 5. Overdue timed daily todo (09:00) completed at 14:00 must advance to tomorrow 09:00, not today 09:00.
	oldMorning := time.Date(2030, 5, 1, 9, 0, 0, 0, loc)
	afternoon := time.Date(2030, 5, 10, 14, 0, 0, 0, loc)
	gotTimed, ok := modschedule.NextRepeatDue(oldMorning, false, modschedule.RepeatRule{Repeat: modschedule.RepeatDaily}, afternoon, loc)
	wantTimed := time.Date(2030, 5, 11, 9, 0, 0, 0, loc)
	if !ok || !gotTimed.Equal(wantTimed) {
		t.Fatalf("timed overdue catch-up = %v (%v), want %v", gotTimed, ok, wantTimed)
	}
}

func TestTodoWeakFKUpdateAndCleanup(t *testing.T) {
	st := openTodoTestStore(t)

	// Simulate a todo synced from another device referencing a note/project that does not exist locally.
	err := st.ScheduleStore().SyncUpsertScheduleTodo(modschedule.ScheduleTodo{
		ID:        "synced-todo-1",
		Title:     "远端待办",
		NoteID:    "remote-note-id",
		ProjectID: "remote-project-id",
		AllDay:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Editing its title must succeed even though remote-note-id / remote-project-id do not exist locally.
	cur, err := st.ScheduleStore().GetScheduleTodo("synced-todo-1")
	if err != nil {
		t.Fatal(err)
	}
	cur.Title = "远端待办（已编辑）"
	updated, err := st.ScheduleStore().UpdateScheduleTodo(cur.ID, *cur)
	if err != nil || updated.Title != "远端待办（已编辑）" || updated.NoteID != "remote-note-id" {
		t.Fatalf("updating synced todo with weak FKs failed: err=%v updated=%+v", err, updated)
	}

	// Local DeleteNote / DeleteProject must clear links on schedule_todos.
	note, _ := st.NotesStore().CreateNote(modnotes.Note{Title: "临时笔记"})
	proj, _ := st.ProjectsStore().CreateProject(modprojects.Project{Name: "临时项目", Kind: modprojects.ProjectKindCode})
	localTodo, err := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "本地关联", NoteID: note.ID, ProjectID: proj.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.NotesStore().DeleteNote(note.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ProjectsStore().DeleteProject(proj.ID); err != nil {
		t.Fatal(err)
	}
	after, err := st.ScheduleStore().GetScheduleTodo(localTodo.ID)
	if err != nil || after.NoteID != "" || after.ProjectID != "" {
		t.Fatalf("expected weak refs cleared after note/project delete, got err=%v after=%+v", err, after)
	}
}

func TestTodoSmartViewsFilterAndReorder(t *testing.T) {
	st := openTodoTestStore(t)
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2030, 5, 10, 14, 0, 0, 0, loc)
	yesterday := time.Date(2030, 5, 9, 0, 0, 0, 0, loc)
	today := time.Date(2030, 5, 10, 0, 0, 0, 0, loc)
	in3Days := time.Date(2030, 5, 13, 0, 0, 0, 0, loc)
	in20Days := time.Date(2030, 5, 30, 0, 0, 0, 0, loc)

	list, _ := st.ScheduleStore().CreateTodoList(modschedule.TodoList{Name: "生活"})
	t1, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "收集箱项", Tags: []string{"随手"}})
	t2, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "逾期项", DueAt: &yesterday, AllDay: true, Priority: modschedule.TodoPriorityHigh})
	t3, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "今日项", ListID: list.ID, DueAt: &today, AllDay: true, Tags: []string{"急"}})
	t4, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "近期项", ListID: list.ID, DueAt: &in3Days, AllDay: true})
	t5, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "远期项", DueAt: &in20Days, AllDay: true})
	t6, _ := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "已完成项", Done: true})
	_ = t5
	_ = t6

	counts, err := st.ScheduleStore().TodoSmartCounts(now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Inbox != 3 || counts.Overdue != 1 || counts.Today != 2 || counts.Upcoming != 3 || counts.All != 5 || counts.Done != 1 {
		t.Fatalf("counts = %+v", counts)
	}

	todayList, _ := st.ScheduleStore().ListScheduleTodos(modschedule.TodoFilter{View: "today", Now: now, Loc: loc})
	if len(todayList) != 2 {
		t.Fatalf("today view len = %d, want 2", len(todayList))
	}
	tagList, _ := st.ScheduleStore().ListScheduleTodos(modschedule.TodoFilter{View: "all", Tag: "急", Now: now, Loc: loc})
	if len(tagList) != 1 || tagList[0].ID != t3.ID {
		t.Fatalf("tag filter mismatch: %+v", tagList)
	}
	hi := modschedule.TodoPriorityHigh
	prioList, _ := st.ScheduleStore().ListScheduleTodos(modschedule.TodoFilter{View: "all", Priority: &hi, Now: now, Loc: loc})
	if len(prioList) != 1 || prioList[0].ID != t2.ID {
		t.Fatalf("priority filter mismatch: %+v", prioList)
	}

	// Reorder t4 before t3 inside list.
	if err := st.ScheduleStore().ReorderScheduleTodos([]string{t4.ID, t3.ID}); err != nil {
		t.Fatal(err)
	}
	byList, _ := st.ScheduleStore().ListScheduleTodos(modschedule.TodoFilter{ListID: list.ID, Now: now, Loc: loc})
	if len(byList) != 2 || byList[0].ID != t4.ID || byList[1].ID != t3.ID {
		t.Fatalf("reorder failed: %+v", byList)
	}
	_ = t1
}

func TestMonthlyTodoKeepsOriginalDay(t *testing.T) {
	st := openTodoTestStore(t)
	loc := time.FixedZone("CST", 8*3600)
	due := time.Date(2030, 1, 31, 0, 0, 0, 0, loc)
	td, err := st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "月结", DueAt: &due, AllDay: true, RemindMinutes: -1, Repeat: modschedule.RepeatMonthly})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2030-02-28", "2030-03-31", "2030-04-30", "2030-05-31"} {
		_, next, err := st.ScheduleStore().ToggleScheduleTodo(td.ID, true, td.DueAt.In(loc), loc)
		if err != nil || next == nil {
			t.Fatalf("toggle: %v", err)
		}
		if got := next.DueAt.In(loc).Format("2006-01-02"); got != want {
			t.Fatalf("next due %s, want %s", got, want)
		}
		// Undo and redo must land on the same date again.
		back, _, err := st.ScheduleStore().ToggleScheduleTodo(td.ID, false, td.DueAt.In(loc), loc)
		if err != nil || back.Done || back.Repeat != modschedule.RepeatMonthly {
			t.Fatalf("undo: %v %+v", err, back)
		}
		if _, err := st.ScheduleStore().GetScheduleTodo(next.ID); err != modschedule.ErrNotFound {
			t.Fatal("generated cycle must be removed by undo")
		}
		_, next, _ = st.ScheduleStore().ToggleScheduleTodo(td.ID, true, td.DueAt.In(loc), loc)
		if got := next.DueAt.In(loc).Format("2006-01-02"); got != want {
			t.Fatalf("after undo: next due %s, want %s", got, want)
		}
		td = next
	}
}

func TestSyncedEventMovedEarlierRemindsAgain(t *testing.T) {
	st := openTodoTestStore(t)
	at := time.Date(2030, 1, 31, 9, 0, 0, 0, time.UTC)
	e, err := st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{Title: "会", StartAt: at, EndAt: at, RemindMinutes: 5})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.ScheduleStore().SetEventReminded(e.ID, at)
	e.Title = "会议"
	if err := st.ScheduleStore().SyncUpsertScheduleEvent(*e); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ScheduleStore().GetScheduleEvent(e.ID); got.RemindedAt == nil {
		t.Fatal("a title change must not re-arm the reminder")
	}
	e.StartAt = at.Add(-time.Hour)
	if err := st.ScheduleStore().SyncUpsertScheduleEvent(*e); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ScheduleStore().GetScheduleEvent(e.ID); got.RemindedAt != nil {
		t.Fatal("moving the event must re-arm the reminder")
	}
}

func TestNextRepeatDueIntervalAndDays(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	d := func(m time.Month, day int) time.Time { return time.Date(2030, m, day, 0, 0, 0, 0, loc) }
	// 2030-06-03 is a Monday.
	cases := []struct {
		name      string
		base, now time.Time
		rule      modschedule.RepeatRule
		want      time.Time
	}{
		{"every 3 days", d(6, 3), d(6, 3), modschedule.RepeatRule{Repeat: modschedule.RepeatDaily, Interval: 3}, d(6, 6)},
		{"every 3 days, long overdue keeps phase", d(6, 3), d(6, 30), modschedule.RepeatRule{Repeat: modschedule.RepeatDaily, Interval: 3}, d(6, 30)},
		{"mon wed fri", d(6, 3), d(6, 3), modschedule.RepeatRule{Repeat: modschedule.RepeatWeekly, Days: []int{1, 3, 5}}, d(6, 5)},
		{"mon wed, 2 weeks", d(6, 5), d(6, 5), modschedule.RepeatRule{Repeat: modschedule.RepeatWeekly, Interval: 2, Days: []int{1, 3}}, d(6, 17)},
		{"2 weeks, long overdue", d(6, 3), d(8, 1), modschedule.RepeatRule{Repeat: modschedule.RepeatWeekly, Interval: 2}, d(8, 12)},
		{"every 2 months on the 31st", d(6, 30), d(6, 30), modschedule.RepeatRule{Repeat: modschedule.RepeatMonthly, Interval: 2, AnchorDay: 31}, d(8, 31)},
		{"3 months, long overdue", d(1, 15), d(12, 1), modschedule.RepeatRule{Repeat: modschedule.RepeatMonthly, Interval: 3}, time.Date(2031, 1, 15, 0, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		got, ok := modschedule.NextRepeatDue(c.base, true, c.rule, c.now, loc)
		if !ok || !got.Equal(c.want) {
			t.Errorf("%s: got %v (%v), want %v", c.name, got, ok, c.want)
		}
	}
}
