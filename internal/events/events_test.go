package events

import (
	"context"
	"errors"
	"testing"
)

func TestBusDeliversIsolatesFailuresAndLogs(t *testing.T) {
	b := New()
	got := make(chan string, 3)
	b.Subscribe(TypeHeadscaleInstalled, "ok", func(ctx context.Context, ev Event) (string, error) {
		got <- ev.Data.(HeadscaleInstalled).Domain
		return "done", nil
	})
	b.Subscribe(TypeHeadscaleInstalled, "fails", func(context.Context, Event) (string, error) {
		return "", errors.New("boom")
	})
	b.Subscribe(TypeHeadscaleInstalled, "panics", func(context.Context, Event) (string, error) {
		panic("bad subscriber")
	})
	b.Subscribe(TypeNodeDeployed, "other", func(context.Context, Event) (string, error) {
		t.Error("unrelated subscriber must not be called")
		return "", nil
	})

	b.Publish(Event{Type: TypeHeadscaleInstalled, Source: "deploy", Summary: "hs", Data: HeadscaleInstalled{Domain: "hs.example.com"}})
	b.Wait()

	if d := <-got; d != "hs.example.com" {
		t.Fatalf("payload = %q", d)
	}
	log := b.Log()
	if len(log) != 3 {
		t.Fatalf("expected 3 deliveries, got %+v", log)
	}
	states := map[string]bool{}
	for _, d := range log {
		states[d.Subscriber] = d.OK
	}
	if !states["ok"] || states["fails"] || states["panics"] {
		t.Fatalf("delivery states wrong: %+v", log)
	}
	var nilBus *Bus
	nilBus.Publish(Event{Type: TypeHeadscaleInstalled}) // must not panic
}
