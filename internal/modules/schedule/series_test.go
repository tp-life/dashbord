package schedule

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func dates(list []time.Time) string {
	out := make([]string, len(list))
	for i, t := range list {
		out[i] = t.Format("01-02")
	}
	return strings.Join(out, " ")
}

func TestStartsIntervalDaysAndSkips(t *testing.T) {
	// 2026-12-02 is a Wednesday.
	cases := []struct {
		name     string
		repeat   string
		interval int
		days     []int
		skip     []string
		from     time.Time
		to       time.Time
		want     string
	}{
		{"every 3 days", store.RepeatDaily, 3, nil, nil, day(2026, 12, 1, 0, 0), day(2026, 12, 12, 0, 0), "12-02 12-05 12-08 12-11"},
		{"every 3 days, later window", store.RepeatDaily, 3, nil, nil, day(2027, 1, 1, 0, 0), day(2027, 1, 8, 0, 0), "01-01 01-04 01-07"},
		{"every 2 weeks", store.RepeatWeekly, 2, nil, nil, day(2026, 12, 1, 0, 0), day(2027, 1, 14, 0, 0), "12-02 12-16 12-30 01-13"},
		{"mon wed fri", store.RepeatWeekly, 1, []int{1, 3, 5}, nil, day(2026, 12, 1, 0, 0), day(2026, 12, 12, 0, 0), "12-02 12-04 12-07 12-09 12-11"},
		{"mon wed every 2 weeks", store.RepeatWeekly, 2, []int{1, 3}, nil, day(2026, 12, 1, 0, 0), day(2027, 1, 1, 0, 0), "12-02 12-14 12-16 12-28 12-30"},
		{"mon wed every 2 weeks, later window", store.RepeatWeekly, 2, []int{1, 3}, nil, day(2026, 12, 20, 0, 0), day(2027, 1, 1, 0, 0), "12-28 12-30"},
		{"skipped dates", store.RepeatDaily, 1, nil, []string{"2026-12-03", "2026-12-05"}, day(2026, 12, 1, 0, 0), day(2026, 12, 7, 0, 0), "12-02 12-04 12-06"},
		{"every 2 months", store.RepeatMonthly, 2, nil, nil, day(2027, 3, 1, 0, 0), day(2027, 9, 1, 0, 0), "04-02 06-02 08-02"},
	}
	for _, c := range cases {
		e := ev(c.repeat, day(2026, 12, 2, 9, 0), time.Hour)
		e.RepeatInterval, e.RepeatDays, e.ExDates = c.interval, c.days, c.skip
		if got := dates(Starts(e, c.from, c.to, shanghai)); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestNoReminderForSkippedOccurrence(t *testing.T) {
	e := ev(store.RepeatDaily, day(2026, 12, 1, 10, 0), time.Hour)
	e.RemindMinutes, e.ExDates = 10, []string{"2026-12-02"}
	if _, ok := DueReminder(e, day(2026, 12, 2, 9, 49), day(2026, 12, 2, 9, 50), shanghai, 0); ok {
		t.Fatal("skipped occurrence must not remind")
	}
}

// titles lists "MM-DD HH:MM title" of plain events in the first half of June 2030.
func titles(t *testing.T, m *Module) string {
	t.Helper()
	occ, err := m.Occurrences(day(2030, 6, 1, 0, 0), day(2030, 6, 15, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, o := range occ {
		out = append(out, o.Start.In(shanghai).Format("02/15")+o.Title)
	}
	return strings.Join(out, " ")
}

func TestScopedEditsOfRepeatingEvent(t *testing.T) {
	setup := func(t *testing.T, rule map[string]any) (*Module, *store.Store, http.Handler, string) {
		m, st, _, r := setupTodoModule(t, day(2030, 6, 3, 12, 0))
		m.Loc = shanghai
		body := map[string]any{"title": "a", "start_at": day(2030, 6, 1, 9, 0), "end_at": day(2030, 6, 1, 10, 0), "remind_minutes": -1, "repeat": "daily", "repeat_interval": 3}
		for k, v := range rule {
			body[k] = v
		}
		// The series began before "today", which the API only allows for existing events.
		raw, _ := json.Marshal(body)
		var e store.ScheduleEvent
		_ = json.Unmarshal(raw, &e)
		c, err := st.CreateScheduleEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		return m, st, r, "/schedule/events/" + c.ID
	}
	must := func(t *testing.T, r http.Handler, method, path string, body any) {
		t.Helper()
		if rec := doJSON(t, r, method, path, body); rec.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
	}
	at := func(d, h int) map[string]any {
		return map[string]any{"title": "b", "start_at": day(2030, 6, d, h, 0), "end_at": day(2030, 6, d, h+1, 0)}
	}
	check := func(t *testing.T, m *Module, want string) {
		t.Helper()
		if got := titles(t, m); got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}

	t.Run("base", func(t *testing.T) {
		m, _, _, _ := setup(t, nil)
		check(t, m, "01/09a 04/09a 07/09a 10/09a 13/09a")
	})
	t.Run("one", func(t *testing.T) {
		m, _, r, p := setup(t, nil)
		must(t, r, "PUT", p+"?scope=one&date=2030-06-07", at(8, 14))
		check(t, m, "01/09a 04/09a 08/14b 10/09a 13/09a")
		must(t, r, "DELETE", p+"?scope=one&date=2030-06-10", nil)
		check(t, m, "01/09a 04/09a 08/14b 13/09a")
		if rec := doJSON(t, r, "DELETE", p+"?scope=one&date=2030-06-10", nil); rec.Code != 400 {
			t.Fatalf("deleting a missing occurrence: %d", rec.Code)
		}
		// Deleting the series takes the replaced occurrence along.
		must(t, r, "DELETE", p, nil)
		check(t, m, "")
	})
	t.Run("following", func(t *testing.T) {
		m, _, r, p := setup(t, nil)
		must(t, r, "DELETE", p+"?scope=one&date=2030-06-13", nil)
		must(t, r, "PUT", p+"?scope=following&date=2030-06-07", at(7, 14))
		check(t, m, "01/09a 04/09a 07/14b 10/14b") // the skipped 13th stays skipped
	})
	t.Run("delete following", func(t *testing.T) {
		m, _, r, p := setup(t, nil)
		must(t, r, "PUT", p+"?scope=one&date=2030-06-10", at(11, 9))
		must(t, r, "DELETE", p+"?scope=following&date=2030-06-07", nil)
		check(t, m, "01/09a 04/09a")
	})
	t.Run("following from the first is all", func(t *testing.T) {
		m, st, r, p := setup(t, nil)
		must(t, r, "DELETE", p+"?scope=following&date=2030-06-01", nil)
		check(t, m, "")
		if l, _ := st.ListScheduleEvents(); len(l) != 0 {
			t.Fatalf("empty series left behind: %+v", l)
		}
	})
	t.Run("all from a later occurrence", func(t *testing.T) {
		m, _, r, p := setup(t, nil)
		must(t, r, "DELETE", p+"?scope=one&date=2030-06-10", nil)
		must(t, r, "PUT", p+"?scope=all&date=2030-06-07", at(8, 14)) // one day later, at 14:00
		check(t, m, "02/14b 05/14b 08/14b 14/14b")
	})
	t.Run("all keeps the rule when not sent, weekdays carry the move", func(t *testing.T) {
		// 2030-06-03 is a Monday.
		m, _, r, p := setup(t, map[string]any{"repeat": "weekly", "repeat_interval": 1, "repeat_days": []int{1, 3}, "start_at": day(2030, 6, 3, 9, 0), "end_at": day(2030, 6, 3, 10, 0)})
		check(t, m, "03/09a 05/09a 10/09a 12/09a")
		b := at(6, 9)
		b["repeat_days"] = []int{1, 4}
		must(t, r, "PUT", p+"?scope=all&date=2030-06-05", b)
		check(t, m, "03/09b 06/09b 10/09b 13/09b")
	})
	t.Run("past", func(t *testing.T) {
		_, _, r, p := setup(t, nil)
		if rec := doJSON(t, r, "PUT", p+"?scope=one&date=2030-06-07", at(2, 9)); rec.Code != 400 {
			t.Fatalf("moving to a past day must be rejected, got %d", rec.Code)
		}
	})
}
