package schedule

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/broker"
	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func openCapTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestScheduleCapabilitiesAndPromoteGate(t *testing.T) {
	st := openCapTestStore(t)
	m := New(st)
	m.Events = events.New()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	m.Loc = time.UTC
	m.SetClock(func() time.Time { return now })

	projectsEnabled := true
	b := broker.New(func(id string) bool {
		if id == "projects" {
			return projectsEnabled
		}
		return true
	}, nil, nil)
	m.RegisterCapabilities(b)

	// Register mock projects.create_task.v1 provider to verify Gate 1 isolation on POST /schedule/todos/{id}/promote.
	_ = b.ProvideWithLocal(
		"projects",
		module.CapabilitySpec{
			ID:         "projects.create_task.v1",
			Title:      "新建项目任务",
			Effect:     "write",
			Visibility: "public",
		},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			in := arg.(store.Task)
			return st.CreateTask(in)
		},
	)
	m.ProjectTasks = b.ProjectTaskSinkFor("schedule")

	caller := broker.Caller{
		ID:     "gtd-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:schedule.create_event.v1", "cap:schedule.create_todo.v1", "cap:schedule.list_todos.v1", "cap:schedule.toggle_todo.v1"},
	}

	// 1. schedule.create_event.v1 enforces native pastDay check and creates valid future events.
	if _, err := b.Call(context.Background(), caller, "schedule.create_event.v1", json.RawMessage(`{
		"title": "过去日程",
		"start_at": "2026-12-10T09:00:00Z",
		"end_at": "2026-12-10T10:00:00Z"
	}`)); err == nil {
		t.Fatal("expected pastDay check to reject past event creation")
	}
	if _, err := b.Call(context.Background(), caller, "schedule.create_event.v1", json.RawMessage(`{
		"title": "架构评审",
		"start_at": "2026-12-20T09:00:00Z",
		"end_at": "2026-12-20T10:00:00Z"
	}`)); err != nil {
		t.Fatalf("schedule.create_event.v1 failed: %v", err)
	}

	// 2. schedule.create_todo.v1, schedule.list_todos.v1, and schedule.toggle_todo.v1.
	todoRaw, err := b.Call(context.Background(), caller, "schedule.create_todo.v1", json.RawMessage(`{
		"title": "梳理模块能力边界",
		"priority": 3
	}`))
	if err != nil {
		t.Fatalf("schedule.create_todo.v1 failed: %v", err)
	}
	createdTodo := todoRaw.(TodoItem)
	if createdTodo.ID == "" || createdTodo.Title != "梳理模块能力边界" {
		t.Fatalf("unexpected created todo: %+v", createdTodo)
	}

	listRaw, err := b.Call(context.Background(), caller, "schedule.list_todos.v1", json.RawMessage(`{"include_counts":true}`))
	if err != nil {
		t.Fatalf("schedule.list_todos.v1 failed: %v", err)
	}
	listMap := listRaw.(map[string]any)
	if len(listMap["todos"].([]TodoItem)) != 1 || listMap["counts"] == nil {
		t.Fatalf("unexpected list_todos response: %#v", listMap)
	}

	toggleRaw, err := b.Call(context.Background(), caller, "schedule.toggle_todo.v1", json.RawMessage(`{"id":"`+createdTodo.ID+`"}`))
	if err != nil {
		t.Fatalf("schedule.toggle_todo.v1 failed: %v", err)
	}
	completed := toggleRaw.(map[string]any)["completed"].(TodoItem)
	if !completed.Done {
		t.Fatalf("expected todo to be marked done, got %+v", completed)
	}

	// 3. Disabling projects blocks POST /schedule/todos/{id}/promote with 409 module_disabled via CapabilityBroker Gate 1.
	proj, err := st.CreateProject(store.Project{Name: "Dashbord", Slug: "dashbord", Kind: "code"})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)

	projectsEnabled = false
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/schedule/todos/"+createdTodo.ID+"/promote", strings.NewReader(`{"project_id":"`+proj.ID+`","keep_todo":true}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "module_disabled") {
		t.Fatalf("expected 409 module_disabled when projects is disabled, got %d %s", rec.Code, rec.Body.String())
	}

	projectsEnabled = true
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/schedule/todos/"+createdTodo.ID+"/promote", strings.NewReader(`{"project_id":"`+proj.ID+`","keep_todo":true}`)))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 when projects is enabled, got %d %s", recOK.Code, recOK.Body.String())
	}
}
