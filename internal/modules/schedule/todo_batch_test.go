package schedule

import (
	"encoding/json"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestBatchTodos(t *testing.T) {
	now := day(2030, 6, 4, 12, 0) // Tuesday
	m, st, _, r := setupTodoModule(t, now)
	m.Loc = shanghai
	mk := func(td store.ScheduleTodo) *store.ScheduleTodo {
		t.Helper()
		c, err := st.CreateScheduleTodo(td)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	mon, month := day(2030, 6, 3, 0, 0), day(2030, 6, 3, 9, 0)
	a := mk(store.ScheduleTodo{Title: "周一", DueAt: &mon, AllDay: true, Repeat: store.RepeatWeekly, RemindMinutes: 0, Priority: 2})
	b := mk(store.ScheduleTodo{Title: "每月", DueAt: &month, Repeat: store.RepeatMonthly, RemindMinutes: 10})
	c := mk(store.ScheduleTodo{Title: "普通"})
	call := func(body map[string]any, want int) map[string]any {
		t.Helper()
		rec := doJSON(t, r, "POST", "/schedule/todos/batch", body)
		if rec.Code != want {
			t.Fatalf("%v: %d %s", body, rec.Code, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	// All or nothing: one bad item leaves the others alone.
	call(map[string]any{"action": "set", "items": []any{map[string]any{"id": a.ID, "priority": 3}, map[string]any{"id": c.ID, "list_id": "missing"}}}, 400)
	if got, _ := st.GetScheduleTodo(a.ID); got.Priority != 2 {
		t.Fatal("partial batch applied")
	}

	// Put off to today: the rules keep their own day.
	today := day(2030, 6, 4, 0, 0)
	res := call(map[string]any{"action": "set", "items": []any{
		map[string]any{"id": a.ID, "due_at": today, "all_day": true},
		map[string]any{"id": b.ID, "due_at": today, "all_day": true, "remind_minutes": -1},
		map[string]any{"id": "gone", "due_at": today},
	}}, 200)
	if res["count"].(float64) != 2 {
		t.Fatalf("count: %v", res)
	}
	if got, _ := st.GetScheduleTodo(a.ID); !got.DueAt.Equal(today) || got.Priority != 2 || got.Title != "周一" {
		t.Fatalf("fields lost: %+v", got)
	}
	res = call(map[string]any{"action": "complete", "ids": []string{a.ID, b.ID, c.ID, c.ID}}, 200)
	if res["count"].(float64) != 3 || res["next"].(float64) != 2 {
		t.Fatalf("complete: %v", res)
	}
	na, _ := st.NextTodoOf(a.ID)
	nb, _ := st.NextTodoOf(b.ID)
	if !na.DueAt.Equal(day(2030, 6, 10, 0, 0)) || !nb.DueAt.Equal(day(2030, 7, 3, 0, 0)) {
		t.Fatalf("rule drifted: %v %v", na.DueAt, nb.DueAt)
	}

	// Undo takes the generated cycles back.
	if res = call(map[string]any{"action": "reopen", "ids": []string{a.ID, b.ID, c.ID}}, 200); res["count"].(float64) != 3 {
		t.Fatalf("reopen: %v", res)
	}
	if l, _ := st.ListAllScheduleTodos(); len(l) != 3 {
		t.Fatalf("want 3 todos, got %d", len(l))
	}
	call(map[string]any{"action": "set", "items": []any{map[string]any{"id": a.ID, "due_at": nil}}}, 200)
	if got, _ := st.GetScheduleTodo(a.ID); got.DueAt != nil {
		t.Fatal("date not removed")
	}
	call(map[string]any{"action": "delete", "ids": []string{a.ID, b.ID}}, 200)
	if l, _ := st.ListAllScheduleTodos(); len(l) != 1 {
		t.Fatalf("want 1 todo, got %d", len(l))
	}
	call(map[string]any{"action": "delete"}, 400)
}

func TestSearch(t *testing.T) {
	now := day(2030, 6, 4, 12, 0)
	m, st, _, r := setupTodoModule(t, now)
	m.Loc = shanghai
	add := func(title, loc, repeat string, at time.Time) {
		if _, err := st.CreateScheduleEvent(store.ScheduleEvent{Title: title, Location: loc, StartAt: at, EndAt: at.Add(time.Hour), RemindMinutes: -1, Repeat: repeat}); err != nil {
			t.Fatal(err)
		}
	}
	add("旧评审", "", "none", day(2029, 1, 1, 9, 0))
	add("评审会", "三楼 Room", "none", day(2030, 6, 20, 9, 0))
	add("每日评审", "", "daily", day(2029, 1, 1, 18, 0))
	if _, err := st.CreateScheduleTodo(store.ScheduleTodo{Title: "写材料", Tags: []string{"评审"}}); err != nil {
		t.Fatal(err)
	}
	get := func(q string) (titles []string, todos int) {
		rec := doJSON(t, r, "GET", "/schedule/search?q="+q, nil)
		var out struct {
			Events []Occurrence
			Todos  []TodoItem
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, e := range out.Events {
			titles = append(titles, e.Start.In(shanghai).Format("060102")+e.Title)
		}
		return titles, len(out.Todos)
	}
	ev, td := get("%E8%AF%84%E5%AE%A1") // 评审
	if len(ev) != 3 || ev[0] != "300604每日评审" || ev[1] != "300620评审会" || ev[2] != "290101旧评审" || td != 1 {
		t.Fatalf("got %v, %d todos", ev, td)
	}
	if ev, td = get("%E8%AF%84%E5%AE%A1%20room"); len(ev) != 1 || td != 0 {
		t.Fatalf("all terms must match: %v %d", ev, td)
	}
	if ev, _ = get(""); len(ev) != 0 {
		t.Fatal("empty query")
	}
}
