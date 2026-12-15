package schedule

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
)

func collectReminders(bus *events.Bus) *[]events.Event {
	out := &[]events.Event{}
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypeScheduleReminder {
			*out = append(*out, ev)
		}
	})
	return out
}

func TestUpdateTodoKeepsFieldsNotSent(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	_, st, _, r := setupTodoModule(t, time.Date(2030, 5, 10, 9, 0, 0, 0, loc))
	g, err := st.CreateGoal(store.Goal{Title: "目标"})
	if err != nil {
		t.Fatal(err)
	}
	td, err := st.CreateScheduleTodo(store.ScheduleTodo{Title: "a", GoalID: g.ID, Priority: 2})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, r, "PUT", "/schedule/todos/"+td.ID, map[string]any{"title": "b"}); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	got, _ := st.GetScheduleTodo(td.ID)
	if got.Title != "b" || got.GoalID != g.ID || got.Priority != 2 {
		t.Fatalf("fields lost: %+v", got)
	}
	doJSON(t, r, "PUT", "/schedule/todos/"+td.ID, map[string]any{"title": "b", "goal_id": ""})
	if got, _ = st.GetScheduleTodo(td.ID); got.GoalID != "" {
		t.Fatal("goal can no longer be removed")
	}
}

func TestMissedRemindersAfterRestart(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Items are created "now" (real clock), so the scenario lies in the future.
	start := time.Date(2035, 5, 10, 8, 0, 0, 0, loc)
	now := start
	m, st, bus, _ := setupTodoModule(t, start)
	m.SetClock(func() time.Time { return now })
	seen := collectReminders(bus)
	add := func(title string, h int) {
		at := time.Date(2035, 5, 10, h, 0, 0, 0, loc)
		if _, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: title, StartAt: at, EndAt: at.Add(time.Hour), RemindMinutes: 10}); err != nil {
			t.Fatal(err)
		}
	}
	add("早会", 10)
	m.Start()
	m.Stop()

	now = start.Add(6 * time.Hour) // stopped from 08:00 to 14:00
	m2 := New(st)
	m2.Events, m2.Loc = bus, loc
	m2.SetClock(func() time.Time { return now })
	m2.Start()
	m2.Stop()
	if len(*seen) != 1 || !strings.Contains((*seen)[0].Detail, "错过的提醒") {
		t.Fatalf("missed reminder not delivered once: %+v", *seen)
	}
	m2.CheckReminders()
	if len(*seen) != 1 {
		t.Fatalf("missed reminder repeated: %d", len(*seen))
	}

	*seen = nil
	for _, h := range []int{15, 16, 17, 18} {
		add("事项", h)
	}
	now = start.Add(12 * time.Hour)
	m2.CheckReminders()
	if len(*seen) != 1 || !strings.Contains((*seen)[0].Summary, "错过 4 条提醒") {
		t.Fatalf("want one summary, got %+v", *seen)
	}
}

func TestPlanItemReschedulableAfterEventDeleted(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2030, 5, 10, 9, 0, 0, 0, loc)
	m, st, _, _ := setupTodoModule(t, now)
	if _, err := st.SaveDailyPlan(store.DailyPlan{PlanDate: "2030-05-10", Status: "active", Items: []store.DailyPlanItem{{ID: "i", Title: "写作", EstMinutes: 30, Adopted: true}}}); err != nil {
		t.Fatal(err)
	}
	ev, plan, err := m.SchedulePlanItemToCalendar("2030-05-10", "i", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := m.EnrichDailyPlan(plan); v.Items[0].EventID != ev.ID {
		t.Fatalf("event id missing: %+v", v.Items[0])
	}
	_ = st.DeleteScheduleEvent(ev.ID)
	if v := m.EnrichDailyPlan(plan); v.Items[0].EventID != "" {
		t.Fatal("deleted event still shown as scheduled")
	}
}

func TestToggleReportsWhetherNextWasTakenBack(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	_, st, _, r := setupTodoModule(t, time.Date(2030, 5, 10, 9, 0, 0, 0, loc))
	due := time.Date(2030, 5, 10, 0, 0, 0, 0, loc)
	for _, edited := range []bool{false, true} {
		td, _ := st.CreateScheduleTodo(store.ScheduleTodo{Title: "x", DueAt: &due, AllDay: true, RemindMinutes: -1, Repeat: store.RepeatDaily})
		doJSON(t, r, "POST", "/schedule/todos/"+td.ID+"/toggle", map[string]any{"done": true})
		next, _ := st.NextTodoOf(td.ID)
		if next == nil {
			t.Fatal("no next cycle")
		}
		if edited {
			next.Title = "y"
			if _, err := st.UpdateScheduleTodo(next.ID, *next); err != nil {
				t.Fatal(err)
			}
		}
		rec := doJSON(t, r, "POST", "/schedule/todos/"+td.ID+"/toggle", map[string]any{"done": false})
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out["next_kept"] != edited {
			t.Fatalf("edited=%v: %v", edited, out["next_kept"])
		}
		cur, _ := st.GetScheduleTodo(td.ID)
		if cur.Done || (cur.Repeat == store.RepeatDaily) == edited {
			t.Fatalf("edited=%v: repeat=%s done=%v", edited, cur.Repeat, cur.Done)
		}
	}
}
