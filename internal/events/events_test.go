package events

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBusDeliversIsolatesFailuresAndLogs(t *testing.T) {
	b := New()
	got := make(chan string, 3)
	b.Subscribe(TypeHeadscaleInstalled, "ok", func(ctx context.Context, ev Event) (string, error) {
		got <- ev.Payload.(HeadscaleInstalled).Domain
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

	b.Publish(Event{Type: TypeHeadscaleInstalled, Source: "deploy", Summary: "hs", Payload: HeadscaleInstalled{Domain: "hs.example.com"}})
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

func TestTapAndOnDelivery(t *testing.T) {
	b := New()
	var tapped []string
	b.Tap(func(ev Event) { tapped = append(tapped, ev.Type) }) // synchronous, in order
	got := make(chan Delivery, 1)
	b.OnDelivery(func(d Delivery) { got <- d })
	b.Subscribe("b", "sub", func(ctx context.Context, ev Event) (string, error) { return "done", nil })

	b.Publish(Event{Type: "a"})
	b.Publish(Event{Type: "b", Source: "src"})
	if len(tapped) != 2 || tapped[0] != "a" || tapped[1] != "b" {
		t.Fatalf("tapped = %v", tapped)
	}
	select {
	case d := <-got:
		if d.Subscriber != "sub" || !d.OK || d.Message != "done" || d.Source != "src" {
			t.Fatalf("delivery = %+v", d)
		}
	case <-time.After(time.Second):
		t.Fatal("no delivery callback")
	}
}

func TestTaskEventSeverity(t *testing.T) {
	cases := map[string]string{"success": SeverityOK, "cancelled": SeverityWarn, "error": SeverityError}
	for status, sev := range cases {
		ev := TaskEvent(Task{ID: "x", Title: "T", Status: status, Message: "m"}, false)
		if ev.Type != TypeTaskFinished || ev.Severity != sev || ev.Detail != "m" {
			t.Errorf("%s: %+v", status, ev)
		}
	}
	if ev := TaskEvent(Task{Status: "running"}, true); ev.Type != TypeTaskStarted {
		t.Errorf("started: %+v", ev)
	}
	if ev := TaskEvent(Task{Status: "running"}, false); ev.Type != TypeTaskProgress {
		t.Errorf("progress: %+v", ev)
	}
}
