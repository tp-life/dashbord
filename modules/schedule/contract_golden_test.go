package schedule

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/schedule/contract"
)

func sampleTodoItem() TodoItem {
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	return TodoItem{
		ScheduleTodo: ScheduleTodo{
			ID: "t1", ListID: "l1", Title: "稍后读", Description: "https://e.com", Done: true, DoneAt: &at, Priority: 2,
			Tags: []string{"read"}, DueAt: &at, AllDay: true, RemindMinutes: NoReminder, RemindedAt: &at, Repeat: RepeatWeekly,
			RepeatUntil: &at, RepeatInterval: 2, RepeatDays: []int{1, 3}, RepeatDay: 4, RepeatFrom: "due", NoteID: "n1",
			ProjectID: "p1", GoalID: "g1", SortOrder: 5,
			Subtasks:  []TodoSubtask{{ID: "s1", TodoID: "t1", Title: "子任务", Done: true, SortOrder: 1, CreatedAt: at}},
			CreatedAt: at, UpdatedAt: at,
		},
		ProjectName: "项目",
		Overdue:     true,
	}
}

// The wire shape of every typed schedule capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	allDay, remind := false, 15
	golden(contract.CreateTodoV1.ID+".req", contract.CreateTodoReq{
		ListID: "l1", Title: "稍后读", Description: "https://e.com", Done: true, Priority: 2, Tags: []string{"read"},
		DueAt: &at, AllDay: &allDay, RemindMinutes: &remind, Repeat: RepeatWeekly, RepeatUntil: &at, RepeatInterval: 2,
		RepeatDays: []int{1, 3}, NoteID: "n1", ProjectID: "p1", GoalID: "g1", SortOrder: 5,
		Subtasks: []contract.SubtaskInput{{Title: "子任务", Done: true}},
	})
	golden(contract.CreateTodoV1.ID+".res", contractTodo(sampleTodoItem()))
	golden(contract.CalendarItemsV1.ID+".req", contract.CalendarRange{From: at, To: at.Add(24 * time.Hour)})
	golden(contract.CalendarItemsV1.ID+".res", contract.CalendarItems{Items: []contract.CalendarItem{{
		ID: "task:t1", Title: "#3 发布", Description: "d", StartAt: at, EndAt: at.Add(30 * time.Minute), RemindMinutes: 15,
		RemindedAt: &at, ProjectID: "p1", ProjectName: "项目", Source: "task", Ref: "t1", Done: true,
		Link: &contract.Link{Module: "projects", Tab: "p1", Ref: "task:t1"}, CreatedAt: at, UpdatedAt: at,
	}, {
		ID: "market:x", Title: "除权", StartAt: at, EndAt: at.Add(24 * time.Hour), AllDay: true, RemindMinutes: contract.NoReminder, Source: "market",
	}}})
	golden(contract.CalendarRemindedV1.ID+".req", contract.CalendarReminded{Owner: "projects", ID: "task:t1", Source: "task", Ref: "t1", Occurrence: at})
	golden(contract.CalendarRemindedV1.ID+".res", contract.CalendarRemindedRes{})
	golden(contract.OccurrencesV1.ID+".req", contract.OccurrencesReq{From: at, To: at.Add(24 * time.Hour)})
	golden(contract.OccurrencesV1.ID+".res", []contract.Occurrence{
		{ID: "e1", Title: "周会", Start: at, End: at.Add(time.Hour), Source: "task"},
		{ID: "e2", Title: "假期", Start: at, End: at.Add(24 * time.Hour), AllDay: true},
	})
	golden(contract.NextOccurrenceV1.ID+".req", contract.NextOccurrenceReq{ID: "e1"})
	golden(contract.NextOccurrenceV1.ID+".res", contract.NextOccurrence{Found: true, Item: contract.Occurrence{ID: "e1", Title: "周会", Start: at, End: at.Add(time.Hour)}})
}

// schedule.create_todo.v1 answers with exactly the todo item JSON it served before the contract.
func TestContractTodoMatchesTodoItemJSON(t *testing.T) {
	for _, it := range []TodoItem{sampleTodoItem(), {ScheduleTodo: ScheduleTodo{ID: "t2", Title: "空"}}} {
		want, _ := json.Marshal(it)
		got, _ := json.Marshal(contractTodo(it))
		if string(got) != string(want) {
			t.Fatalf("contract todo JSON differs:\nwant %s\ngot  %s", want, got)
		}
	}
}

// A JSON caller omitting the optional fields gets the old defaults (all-day, no reminder, no repeat).
func TestCreateTodoReqDefaults(t *testing.T) {
	var req contract.CreateTodoReq
	if err := json.Unmarshal([]byte(`{"title":"x","description":"y"}`), &req); err != nil {
		t.Fatal(err)
	}
	got := todoFromCreateReq(req)
	if !got.AllDay || got.RemindMinutes != NoReminder || got.Repeat != RepeatNone || got.Title != "x" || got.Description != "y" {
		t.Fatalf("defaults not applied: %+v", got)
	}
	if err := json.Unmarshal([]byte(`{"title":"x","all_day":false,"remind_minutes":0,"repeat":"daily"}`), &req); err != nil {
		t.Fatal(err)
	}
	got = todoFromCreateReq(req)
	if got.AllDay || got.RemindMinutes != 0 || got.Repeat != "daily" {
		t.Fatalf("explicit values not kept: %+v", got)
	}
}
