package schedule

import (
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
)

func TestAllDayReminderTime(t *testing.T) {
	now := day(2035, 5, 10, 8, 59)
	m, st, bus, r := setupTodoModule(t, now)
	m.Loc = shanghai
	m.SetClock(func() time.Time { return now })
	seen := collectReminders(bus)
	for _, remind := range []int{0, 1440} { // on the day, and a day ahead of the 11th
		d := day(2035, 5, 10+remind/1440, 0, 0)
		if _, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: "全天", StartAt: d, EndAt: d.AddDate(0, 0, 1), AllDay: true, RemindMinutes: remind}); err != nil {
			t.Fatal(err)
		}
	}
	m.CheckReminders()
	if len(*seen) != 0 {
		t.Fatalf("too early: %+v", *seen)
	}
	now = day(2035, 5, 10, 9, 0)
	m.CheckReminders()
	if len(*seen) != 2 {
		t.Fatalf("want both at 09:00, got %+v", *seen)
	}
	if rec := doJSON(t, r, "PUT", "/schedule/settings", map[string]any{"all_day_remind_minute": 20 * 60}); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if cfg, _ := st.GetScheduleSettings(); cfg.AllDayRemindMinute != 1200 || !cfg.ShowLunar {
		t.Fatalf("settings: %+v", cfg)
	}
	if rec := doJSON(t, r, "PUT", "/schedule/settings", map[string]any{"all_day_remind_minute": 1440}); rec.Code != 400 {
		t.Fatal("invalid time accepted")
	}
}

func TestSnooze(t *testing.T) {
	now := day(2035, 5, 10, 9, 50)
	m, st, bus, r := setupTodoModule(t, now)
	m.Loc = shanghai
	m.SetClock(func() time.Time { return now })
	seen := collectReminders(bus)
	at := day(2035, 5, 10, 10, 0)
	e, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: "会", StartAt: at, EndAt: at.Add(time.Hour), RemindMinutes: 10, Repeat: store.RepeatDaily})
	if err != nil {
		t.Fatal(err)
	}
	td, err := st.CreateScheduleTodo(store.ScheduleTodo{Title: "事", DueAt: &at, RemindMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	m.CheckReminders()
	if len(*seen) != 2 {
		t.Fatalf("want 2 reminders, got %+v", *seen)
	}
	snooze := func(ev events.Event, choice string) int {
		return doJSON(t, r, "POST", "/schedule/reminders/snooze", map[string]any{"link": ev.Link, "title": ev.Summary, "for": choice}).Code
	}
	first := *seen
	for _, ev := range first {
		if c := snooze(ev, "10m"); c != 200 {
			t.Fatalf("snooze: %d", c)
		}
	}
	if snooze(first[0], "never") != 400 {
		t.Fatal("invalid choice accepted")
	}

	// Survives a restart; the completed todo stays silent.
	if _, _, err := st.ToggleScheduleTodo(td.ID, true, now, shanghai); err != nil {
		t.Fatal(err)
	}
	m2 := New(st)
	m2.Events, m2.Loc = bus, shanghai
	m2.SetClock(func() time.Time { return now })
	*seen = nil
	now = now.Add(9 * time.Minute)
	m2.CheckReminders()
	if len(*seen) != 0 {
		t.Fatalf("too early: %+v", *seen)
	}
	now = now.Add(time.Minute)
	m2.CheckReminders()
	m2.CheckReminders()
	if len(*seen) != 1 || (*seen)[0].Link.Ref != e.ID {
		t.Fatalf("want the event once, got %+v", *seen)
	}

	// Snoozed again (the repeated reminder carries what is needed), then the event moves away.
	if c := snooze((*seen)[0], "tomorrow"); c != 200 {
		t.Fatalf("snooze again: %d", c)
	}
	if _, err := st.SkipOccurrence(e.ID, "2035-05-10", nil); err != nil {
		t.Fatal(err)
	}
	*seen = nil
	now = day(2035, 5, 11, 9, 0)
	m2.CheckReminders()
	if len(*seen) != 0 {
		t.Fatalf("removed occurrence reminded: %+v", *seen)
	}
	if c := snooze(first[1], "1h"); c != 404 {
		t.Fatalf("snoozing a completed todo: %d", c)
	}
}
