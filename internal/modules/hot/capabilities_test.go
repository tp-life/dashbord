package hot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/broker"
	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestHotCapabilitiesAndTodoBrokerGate(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	scheduleEnabled := true
	b := broker.New(func(id string) bool {
		if id == "schedule" {
			return scheduleEnabled
		}
		return true
	}, nil, nil)

	_ = b.ProvideWithLocal(
		"notes",
		module.CapabilitySpec{ID: "notes.create.v1", Title: "新建笔记", Effect: "write", Visibility: "public"},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req := arg.(broker.NoteCreateRequest)
			return st.CreateNote(store.Note{ParentID: req.ParentID, Title: req.Title, Content: req.Markdown})
		},
	)
	_ = b.ProvideWithLocal(
		"schedule",
		module.CapabilitySpec{ID: "schedule.create_todo.v1", Title: "新建待办", Effect: "write", Visibility: "public"},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req := arg.(broker.TodoCreateLocalArg)
			return st.CreateScheduleTodo(store.ScheduleTodo{
				ListID:        req.Todo.ListID,
				Title:         req.Todo.Title,
				Description:   req.Todo.Description,
				AllDay:        req.Todo.AllDay,
				RemindMinutes: req.Todo.RemindMinutes,
				Repeat:        req.Todo.Repeat,
			})
		},
	)

	m := New(st)
	m.Events = events.New()
	m.Notes = b.NoteSinkFor("hot")
	m.Todos = b.TodoSinkFor("hot")
	m.RegisterCapabilities(b)

	pluginCaller := broker.Caller{
		ID:     "trend-digest",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:hot.clusters.v1", "cap:hot.to_note.v1"},
	}

	// 1. hot.clusters.v1 returns clean empty slice on fresh store.
	clustersRaw, err := b.Call(context.Background(), pluginCaller, "hot.clusters.v1", json.RawMessage(`{"category":"tech"}`))
	if err != nil {
		t.Fatalf("hot.clusters.v1 failed: %v", err)
	}
	if clustersRaw.(map[string]any)["clusters"] == nil {
		t.Fatalf("expected clusters slice, got %#v", clustersRaw)
	}

	// 2. hot.to_note.v1 composes structured Markdown note via notes.create.v1.
	noteRaw, err := b.Call(context.Background(), pluginCaller, "hot.to_note.v1", json.RawMessage(`{
		"title": "Go 1.25 发布",
		"url": "https://go.dev/blog/go1.25",
		"platforms": ["Hacker News", "GitHub"],
		"why": "编译器与 GC 延迟进一步下降"
	}`))
	if err != nil {
		t.Fatalf("hot.to_note.v1 failed: %v", err)
	}
	note := noteRaw.(*store.Note)
	if !strings.Contains(note.Content, "## 为什么火") || !strings.Contains(note.Content, "Hacker News · GitHub") {
		t.Fatalf("unexpected hot note content:\n%s", note.Content)
	}

	// 3. POST /hot/to-todo respects schedule Gate 1 via CapabilityBroker.
	r := chi.NewRouter()
	m.Mount(r)

	scheduleEnabled = false
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/hot/to-todo", strings.NewReader(`{"title":"阅读发布说明","url":"https://go.dev"}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "module_disabled") {
		t.Fatalf("expected 409 module_disabled when schedule is disabled, got %d %s", rec.Code, rec.Body.String())
	}

	scheduleEnabled = true
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/hot/to-todo", strings.NewReader(`{"title":"阅读发布说明","url":"https://go.dev"}`)))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 when schedule is enabled, got %d %s", recOK.Code, recOK.Body.String())
	}
}
