package hot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

type fakeNoteSink struct {
	b *broker.Broker
}

func (f fakeNoteSink) CreateFromMarkdown(parentID, title, md string) (any, error) {
	return f.b.Call(context.Background(), broker.Caller{ID: "hot", Kind: module.KindBuiltin}, "notes.create.v1",
		mustJSON(map[string]any{"parent_id": parentID, "title": title, "markdown": md}))
}

type fakeTodoSink struct {
	b *broker.Broker
}

func (f fakeTodoSink) CreateTodo(title, desc string) (any, error) {
	return f.b.Call(context.Background(), broker.Caller{ID: "hot", Kind: module.KindBuiltin}, "schedule.create_todo.v1",
		mustJSON(map[string]any{"title": title, "description": desc}))
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func TestHotCapabilitiesAndTodoBrokerGate(t *testing.T) {
	_, st := openTestHotStore(t)

	scheduleEnabled := true
	b := broker.New(func(id string) bool {
		if id == "schedule" {
			return scheduleEnabled
		}
		return true
	}, nil, nil)

	_ = b.Provide(
		"notes",
		module.CapabilitySpec{ID: "notes.create.v1", Title: "新建笔记", Effect: "write", Visibility: "public"},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				ParentID string `json:"parent_id"`
				Title    string `json:"title"`
				Markdown string `json:"markdown"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return map[string]any{"id": "note-1", "title": req.Title, "content": req.Markdown}, nil
		},
	)
	_ = b.Provide(
		"schedule",
		module.CapabilitySpec{ID: "schedule.create_todo.v1", Title: "新建待办", Effect: "write", Visibility: "public"},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return map[string]any{"id": "todo-1", "title": req.Title, "description": req.Description}, nil
		},
	)

	m := NewWithStore(st)
	m.Events = events.New()
	m.Notes = fakeNoteSink{b: b}
	m.Todos = fakeTodoSink{b: b}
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
	note := noteRaw.(map[string]any)
	content, _ := note["content"].(string)
	if !strings.Contains(content, "## 为什么火") || !strings.Contains(content, "Hacker News · GitHub") {
		t.Fatalf("unexpected hot note content:\n%s", content)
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
