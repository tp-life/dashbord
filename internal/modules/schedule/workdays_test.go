package schedule

import (
	"encoding/json"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestWorkdaysRule(t *testing.T) {
	e := &store.ScheduleEvent{StartAt: day(2026, 1, 5, 9, 0), EndAt: day(2026, 1, 5, 10, 0), Repeat: store.RepeatWorkdays}
	var got []string
	for _, s := range Starts(e, day(2027, 1, 29, 0, 0), day(2027, 2, 16, 0, 0), shanghai) {
		got = append(got, s.Format("01-02"))
	}
	// Spring Festival 2027: off 02-05 … 02-13, worked on Sundays 01-31 and 02-14.
	want := "[01-29 01-31 02-01 02-02 02-03 02-04 02-14 02-15]"
	if g, _ := json.Marshal(got); len(got) != 8 || got[1] != "01-31" || got[6] != "02-14" {
		t.Fatalf("got %s want %s", g, want)
	}

	// A todo completed before the holiday is next due on the make-up Sunday.
	due := day(2027, 2, 4, 0, 0)
	next, ok := store.NextRepeatDue(due, true, store.RepeatRule{Repeat: store.RepeatWorkdays}, day(2027, 2, 4, 12, 0), shanghai)
	if !ok || !next.Equal(day(2027, 2, 14, 0, 0)) {
		t.Fatalf("next = %v", next)
	}
	// Plain weekdays stay Monday to Friday.
	next, _ = store.NextRepeatDue(due, true, store.RepeatRule{Repeat: store.RepeatWeekdays}, day(2027, 2, 4, 12, 0), shanghai)
	if !next.Equal(day(2027, 2, 5, 0, 0)) {
		t.Fatalf("weekdays = %v", next)
	}
}

func TestHolidayCache(t *testing.T) {
	m, st, _, r := setupTodoModule(t, day(2026, 12, 1, 0, 0))
	raw := []byte(`{"year":2050,"days":[{"name":"元旦","date":"2050-01-03","isOffDay":true}]}`)
	at := time.Unix(1800000000, 0)
	if err := st.SaveHolidayYear(2050, raw, at); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveHolidayYear(0, nil, at); err != nil {
		t.Fatal(err)
	}
	if got := m.loadHolidays(); !got.Equal(at) {
		t.Fatalf("checked at %v", got)
	}
	var out struct {
		Days  map[string]struct{ Off bool }
		Years []int
	}
	rec := doJSON(t, r, "GET", "/schedule/holidays", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Days["2050-01-03"].Off || len(out.Years) < 5 {
		t.Fatalf("holidays: %s", rec.Body.String()[:200])
	}
}
