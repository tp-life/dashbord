package tasks_test

import (
	"context"
	"errors"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"sync"
	"testing"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/tasks"
	"github.com/tp-life/dashbord/pkg/workbench/events"
)

type recorder struct {
	mu  sync.Mutex
	evs []events.Event
}

func (r *recorder) tap(ev events.Event) { r.mu.Lock(); r.evs = append(r.evs, ev); r.mu.Unlock() }
func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.evs))
	for i, e := range r.evs {
		out[i] = e.Type
	}
	return out
}

func TestInitTaskPublishesLifecycle(t *testing.T) {
	st, host := openTestStore(t)
	bus := events.New()
	rec := &recorder{}
	bus.Tap(rec.tap)
	mgr := tasks.NewInitManager(st)
	mgr.Events = bus
	mgr.SetRunner(func(ctx context.Context, h *model.Host, _ []model.InitScript, _ string, emit func(string)) error {
		for i := 0; i < 50; i++ {
			emit("line") // chatty output must not flood the bus
		}
		return errors.New("exit 1")
	})
	created, err := mgr.Start([]string{host.ID}, []string{"builtin-base-tools"}, "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s, _ := mgr.Get(created[0].ID, false); s != nil && s.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	types := rec.types()
	if len(types) < 2 || types[0] != events.TypeTaskStarted || types[len(types)-1] != events.TypeTaskFinished {
		t.Fatalf("types = %v", types)
	}
	if len(types) > 5 {
		t.Fatalf("progress not throttled: %d events", len(types))
	}
	rec.mu.Lock()
	last := rec.evs[len(rec.evs)-1]
	rec.mu.Unlock()
	info := last.Payload.(events.Task)
	if last.Severity != events.SeverityError || info.Kind != "init" || info.Message != "exit 1" || info.Link == nil || info.Link.Tab != "init" || info.FinishedAt == nil {
		t.Fatalf("finished = %+v / %+v", last, info)
	}
}
