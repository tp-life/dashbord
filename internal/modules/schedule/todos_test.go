package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func setupTodoModule(t *testing.T, now time.Time) (*Module, *store.Store, *events.Bus, chi.Router) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	bus := events.New()
	m := New(st)
	m.Events = bus
	m.Loc = time.FixedZone("CST", 8*3600)
	m.SetClock(func() time.Time { return now })

	r := chi.NewRouter()
	m.Mount(r)
	return m, st, bus, r
}

func doJSON(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestTodosHTTPPromoteOccurrencesRemindersAndSummary(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2030, 5, 10, 14, 55, 0, 0, loc)
	m, st, bus, r := setupTodoModule(t, now)

	proj, err := st.CreateProject(store.Project{Name: "Dashbord", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.CreateMilestone(store.Milestone{ProjectID: proj.ID, Title: "v2.0", RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}

	var seenEvents []events.Event
	bus.Tap(func(ev events.Event) { seenEvents = append(seenEvents, ev) })

	// 1. Create list
	rec := doJSON(t, r, "POST", "/schedule/todo-lists", map[string]any{"name": "研发", "color": "#3b6cf6"})
	if rec.Code != http.StatusOK {
		t.Fatalf("create list %d: %s", rec.Code, rec.Body.String())
	}
	var list store.TodoList
	_ = json.Unmarshal(rec.Body.Bytes(), &list)

	// 2. Create dated todo with reminder at 15:00 (remind 10 min before -> 14:50, inside grace window of 14:55!)
	due := time.Date(2030, 5, 10, 15, 0, 0, 0, loc)
	rec = doJSON(t, r, "POST", "/schedule/todos", map[string]any{
		"list_id":        list.ID,
		"title":          "上线检查",
		"description":    "确认迁移脚本",
		"priority":       3,
		"due_at":         due,
		"all_day":        false,
		"remind_minutes": 10,
		"repeat":         "daily",
		"project_id":     proj.ID,
		"subtasks": []map[string]any{
			{"title": "备份数据库", "done": true},
			{"title": "重启服务", "done": false},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create todo %d: %s", rec.Code, rec.Body.String())
	}
	var created TodoItem
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ProjectName != "Dashbord" || len(created.Subtasks) != 2 {
		t.Fatalf("unexpected created todo: %+v", created)
	}

	// 3. Occurrences merge includes the dated todo with source="todo" and ref=created.ID
	from := time.Date(2030, 5, 10, 0, 0, 0, 0, loc)
	to := from.AddDate(0, 0, 2)
	occs, err := m.Occurrences(from, to)
	if err != nil {
		t.Fatal(err)
	}
	foundTodoOcc := false
	for _, o := range occs {
		if o.Source == "todo" && o.Ref == created.ID && o.ProjectName == "Dashbord" && !o.Done {
			foundTodoOcc = true
		}
	}
	if !foundTodoOcc {
		t.Fatalf("expected dated todo in occurrences, got %+v", occs)
	}

	// 4. Reminder fires once with link #schedule/todos and ref=created.ID
	m.CheckReminders()
	m.CheckReminders() // second check must not duplicate
	bus.Wait()
	remCount := 0
	for _, ev := range seenEvents {
		if ev.Type == events.TypeScheduleReminder && ev.Link != nil && ev.Link.Tab == "todos" && ev.Link.Ref == created.ID {
			remCount++
		}
	}
	if remCount != 1 {
		t.Fatalf("expected 1 todo reminder event, got %d (%+v)", remCount, seenEvents)
	}

	// 5. Toggle repeating todo done via HTTP -> returns {completed, next}
	rec = doJSON(t, r, "POST", "/schedule/todos/"+created.ID+"/toggle", map[string]any{"done": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle %d: %s", rec.Code, rec.Body.String())
	}
	var tog struct {
		Completed TodoItem  `json:"completed"`
		Next      *TodoItem `json:"next"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tog)
	if !tog.Completed.Done || tog.Next == nil || tog.Next.Done {
		t.Fatalf("unexpected toggle response: %+v", tog)
	}

	// 6. Promote the next todo to a formal project task
	rec = doJSON(t, r, "POST", "/schedule/todos/"+tog.Next.ID+"/promote", map[string]any{
		"project_id":   proj.ID,
		"milestone_id": ms.ID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("promote %d: %s", rec.Code, rec.Body.String())
	}
	var promo struct {
		Task          store.Task `json:"task"`
		DeletedTodoID string     `json:"deleted_todo_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &promo)
	if promo.Task.Number != 1 || promo.Task.MilestoneID != ms.ID || promo.DeletedTodoID != tog.Next.ID {
		t.Fatalf("unexpected promote result: %+v", promo)
	}
	if !strings.Contains(promo.Task.Description, "- [ ] 备份数据库") || !strings.Contains(promo.Task.Description, "- [ ] 重启服务") {
		t.Fatalf("subtasks checklist missing in promoted task description: %q", promo.Task.Description)
	}
	// Original next todo should be gone
	if _, err := st.GetScheduleTodo(tog.Next.ID); err == nil {
		t.Fatal("expected promoted todo to be deleted")
	}

	// 7. Create an overdue todo and verify Summary reports overdue metric + alert
	past := time.Date(2030, 5, 8, 0, 0, 0, 0, loc)
	if _, err := st.CreateScheduleTodo(store.ScheduleTodo{Title: "过期事项", DueAt: &past, AllDay: true}); err != nil {
		t.Fatal(err)
	}
	sum, err := m.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Alerts) != 1 || sum.Alerts[0].ID != "schedule.todos.overdue" {
		t.Fatalf("expected overdue alert in summary, got %+v", sum.Alerts)
	}
	hasOverdueMetric := false
	for _, mt := range sum.Metrics {
		if mt.Key == "overdue" && mt.Value == "1" {
			hasOverdueMetric = true
		}
	}
	if !hasOverdueMetric {
		t.Fatalf("expected overdue=1 metric in summary, got %+v", sum.Metrics)
	}
}
