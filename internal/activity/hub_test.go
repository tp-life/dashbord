package activity

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/internal/core"
	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"
)

type env struct {
	st   *store.Store
	bus  *events.Bus
	hub  *Hub
	srv  *httptest.Server
	hits atomic.Int32
}

func newEnv(t *testing.T) *env {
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
	e := &env{st: st, bus: events.New()}
	e.hub = New(st, e.bus)
	e.hub.OnChange = func() { e.hits.Add(1) }
	e.hub.Start()
	e.srv = httptest.NewServer(core.New(st, e.hub).Router())
	t.Cleanup(func() {
		e.srv.CloseClientConnections()
		_ = e.hub.Close()
		e.srv.Close()
		_ = st.Close()
	})
	return e
}

func (e *env) get(t *testing.T, path string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) send(t *testing.T, method, path, body string) int {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// sseFrame is one parsed SSE event.
type sseFrame struct {
	id  string
	msg Message
}

// stream opens /api/events/stream and returns parsed frames on a channel.
func (e *env) stream(t *testing.T, lastID string) (<-chan sseFrame, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+"/api/events/stream", nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		cancel()
		t.Fatalf("content-type %q (status %d)", ct, resp.StatusCode)
	}
	out := make(chan sseFrame, 64)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var f sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id: "):
				f.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &f.msg)
			case line == "" && f.msg.Type != "":
				out <- f
				f = sseFrame{}
			}
		}
	}()
	return out, cancel
}

func next(t *testing.T, ch <-chan sseFrame, skip ...string) sseFrame {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatal("stream closed")
			}
			skipped := false
			for _, s := range skip {
				if f.msg.Type == s {
					skipped = true
				}
			}
			if !skipped {
				return f
			}
		case <-timeout:
			t.Fatal("timed out waiting for SSE frame")
		}
	}
}

func task(id, status string) events.Task {
	return events.Task{ID: id, Kind: "deploy", Module: "deploy", Title: "部署 " + id, Status: status, StartedAt: time.Now()}
}

func TestPersistenceRules(t *testing.T) {
	cases := []struct {
		ev   events.Event
		want bool
	}{
		{events.TaskEvent(task("a", "running"), true), false},
		{events.TaskEvent(task("a", "running"), false), false},
		{events.TaskEvent(task("a", "success"), false), true},
		{events.Event{Type: events.TypeConnectorStatus, Payload: events.ConnectorStatus{State: "ok", Prev: "unknown"}}, false},
		{events.Event{Type: events.TypeConnectorStatus, Payload: events.ConnectorStatus{State: "ok", Prev: "error"}}, true},
		{events.Event{Type: events.TypeConnectorStatus, Payload: events.ConnectorStatus{State: "error", Prev: "ok"}}, true},
		{events.Event{Type: events.TypeConnectorStatus, Payload: events.ConnectorStatus{State: "unknown", Prev: "ok"}}, false},
		{events.Event{Type: events.TypeServiceState}, true},
		{events.Event{Type: events.TypeNodeDeployed}, true},
	}
	for i, c := range cases {
		if got := persisted(c.ev); got != c.want {
			t.Errorf("case %d (%s): got %v, want %v", i, c.ev.Type, got, c.want)
		}
	}
}

func TestStreamLiveReplayAndReset(t *testing.T) {
	e := newEnv(t)

	ch, stop := e.stream(t, "")
	hello := next(t, ch)
	if hello.msg.Type != TypeHello || hello.msg.Unread == nil || *hello.msg.Unread != 0 {
		t.Fatalf("hello = %+v", hello)
	}

	// Live: task lifecycle (transient start, persisted finish) and a service change.
	e.bus.Publish(events.TaskEvent(task("t1", "running"), true))
	f := next(t, ch, TypeSummaryInvalidate)
	if f.msg.Type != events.TypeTaskStarted || f.id != "" || f.msg.Task == nil || f.msg.Task.ID != "t1" {
		t.Fatalf("started = %+v", f)
	}
	fin := task("t1", "error")
	fin.Message = "boom"
	e.bus.Publish(events.TaskEvent(fin, false))
	f = next(t, ch, TypeSummaryInvalidate)
	if f.msg.Type != events.TypeTaskFinished || f.msg.Seq == 0 || f.id != strconv.FormatInt(f.msg.Seq, 10) ||
		f.msg.Activity == nil || f.msg.Activity.Severity != "error" || f.msg.Activity.Detail != "boom" || *f.msg.Unread != 1 {
		t.Fatalf("finished = %+v", f)
	}
	firstSeq := f.msg.Seq
	e.bus.Publish(events.Event{Type: events.TypeServiceState, Source: "local", Severity: "warn", Summary: "nginx 已停止",
		Link: &events.Link{Module: "local", Tab: "services", Ref: "s1"}})
	f = next(t, ch, TypeSummaryInvalidate)
	if f.msg.Activity == nil || f.msg.Activity.Title != "nginx 已停止" || f.msg.Activity.Link.Ref != "s1" {
		t.Fatalf("service = %+v", f)
	}
	stop()

	// Resume after the first entry: the second one is replayed, then hello carries the new id.
	ch, stop = e.stream(t, strconv.FormatInt(firstSeq, 10))
	f = next(t, ch)
	if f.msg.Seq != firstSeq+1 || f.msg.Activity == nil {
		t.Fatalf("replay = %+v", f)
	}
	if h := next(t, ch); h.msg.Type != TypeHello || h.id != strconv.FormatInt(firstSeq+1, 10) {
		t.Fatalf("hello after replay = %+v", h)
	}
	stop()

	// A gap longer than the replay window asks the client to reset.
	for i := 0; i < maxReplay+1; i++ {
		if _, err := e.st.AddActivity(store.Activity{Type: "t", Module: "m", Severity: "info", Title: "bulk"}); err != nil {
			t.Fatal(err)
		}
	}
	ch, stop = e.stream(t, strconv.FormatInt(firstSeq, 10))
	defer stop()
	if f := next(t, ch); f.msg.Type != TypeReset {
		t.Fatalf("expected reset, got %+v", f)
	}

	if e.hits.Load() == 0 {
		t.Fatal("OnChange was never called")
	}
}

func TestProgressThrottleAndTasks(t *testing.T) {
	e := newEnv(t)
	ch, stop := e.stream(t, "")
	defer stop()
	next(t, ch)

	e.bus.Publish(events.TaskEvent(task("t", "running"), true))
	for i := 0; i < 20; i++ {
		p := task("t", "running")
		p.Stage = "stage" + strconv.Itoa(i)
		e.bus.Publish(events.TaskEvent(p, false))
	}
	e.bus.Publish(events.TaskEvent(task("t", "success"), false))

	var progress int
	for {
		f := next(t, ch, TypeSummaryInvalidate)
		if f.msg.Type == events.TypeTaskProgress {
			progress++
		}
		if f.msg.Type == events.TypeTaskFinished {
			break
		}
	}
	if progress != 1 {
		t.Fatalf("progress frames = %d, want 1 (throttled)", progress)
	}

	var resp struct {
		Tasks []events.Task `json:"tasks"`
	}
	if code := e.get(t, "/api/tasks", &resp); code != 200 || len(resp.Tasks) != 1 || resp.Tasks[0].Status != "success" {
		t.Fatalf("tasks: %d %+v", code, resp)
	}
}

func TestDeliveryAndReadAPI(t *testing.T) {
	e := newEnv(t)
	e.bus.Subscribe("x.happened", "proxyd · 手动节点", func(ctx context.Context, ev events.Event) (string, error) {
		return "已加入", nil
	})
	e.bus.Publish(events.Event{Type: "x.happened", Source: "deploy", Summary: "节点部署完成", Severity: "ok"})
	e.bus.Wait()

	var list struct {
		Items      []store.Activity `json:"items"`
		NextBefore int64            `json:"next_before"`
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.get(t, "/api/activity", &list)
		if len(list.Items) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(list.Items) != 2 || list.Items[0].Type != TypeLinkDelivery || !strings.Contains(list.Items[0].Title, "已加入") {
		t.Fatalf("activity = %+v", list.Items)
	}

	var unread struct{ Unread int }
	if e.get(t, "/api/activity/unread-count", &unread); unread.Unread != 2 {
		t.Fatalf("unread = %d", unread.Unread)
	}
	if code := e.send(t, http.MethodPost, "/api/activity/read", `{"upto":`+strconv.FormatInt(list.Items[0].Seq, 10)+`}`); code != 200 {
		t.Fatalf("read: %d", code)
	}
	if e.get(t, "/api/activity/unread-count", &unread); unread.Unread != 0 {
		t.Fatalf("unread after read = %d", unread.Unread)
	}
	if code := e.send(t, http.MethodPost, "/api/activity/read", `nope`); code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", code)
	}
	if code := e.send(t, http.MethodDelete, "/api/activity", ""); code != 200 {
		t.Fatalf("clear: %d", code)
	}
	if e.get(t, "/api/activity?limit=1", &list); len(list.Items) != 0 {
		t.Fatalf("after clear = %+v", list.Items)
	}
}

func TestStreamRequiresAuth(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.SavePanelSettings(store.PanelSettingsInput{NewPassword: "correct horse"}, false); err != nil {
		t.Fatal(err)
	}
	if code := e.get(t, "/api/events/stream", nil); code != http.StatusUnauthorized {
		t.Fatalf("stream without session: %d", code)
	}
	if code := e.get(t, "/api/activity", nil); code != http.StatusUnauthorized {
		t.Fatalf("activity without session: %d", code)
	}
}

func TestCloseEndsStreams(t *testing.T) {
	e := newEnv(t)
	ch, stop := e.stream(t, "")
	defer stop()
	next(t, ch)
	_ = e.hub.Close()
	select {
	case _, ok := <-ch:
		if ok {
			// drain any in-flight frame, the channel must close shortly after
			for range ch {
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream not closed by hub.Close")
	}
}
