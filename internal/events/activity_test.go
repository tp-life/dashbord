package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	wbactivity "github.com/tp-life/workbench/activity"
)

func task(id, status string) Task {
	return Task{ID: id, Kind: "deploy", Module: "deploy", Title: "部署 " + id, Status: status, StartedAt: time.Now()}
}

func TestPersistenceRules(t *testing.T) {
	cases := []struct {
		ev   Event
		want bool
	}{
		{TaskEvent(task("a", "running"), true), false},
		{TaskEvent(task("a", "running"), false), false},
		{TaskEvent(task("a", "success"), false), true},
		{Event{Type: TypeConnectorStatus, Payload: ConnectorStatus{State: "ok", Prev: "unknown"}}, false},
		{Event{Type: TypeConnectorStatus, Payload: ConnectorStatus{State: "ok", Prev: "error"}}, true},
		{Event{Type: TypeConnectorStatus, Payload: ConnectorStatus{State: "error", Prev: "ok"}}, true},
		{Event{Type: TypeConnectorStatus, Payload: ConnectorStatus{State: "unknown", Prev: "ok"}}, false},
		{Event{Type: TypeServiceState}, true},
		{Event{Type: TypeNodeDeployed}, true},
	}
	for i, c := range cases {
		if got := Persisted(c.ev); got != c.want {
			t.Errorf("case %d (%s): got %v, want %v", i, c.ev.Type, got, c.want)
		}
	}
}


func TestDecorateActivityKeepsWireKeys(t *testing.T) {
	for _, c := range []struct {
		ev   Event
		want string
	}{
		{Event{Type: TypeConnectorStatus, Payload: ConnectorStatus{ID: "proxyd", State: "ok"}}, `"connector":{"id":"proxyd","state":"ok"}`},
		{Event{Type: TypePluginsChanged, Payload: PluginChange{ID: "p1", Source: "sync"}}, `"plugin":{"id":"p1","source":"sync"}`},
	} {
		m := wbactivity.Message{Type: c.ev.Type}
		DecorateActivity(c.ev, &m)
		raw, _ := json.Marshal(m)
		if !strings.Contains(string(raw), c.want) {
			t.Fatalf("%s: frame %s lacks %s", c.ev.Type, raw, c.want)
		}
	}
	m := wbactivity.Message{Type: "x"}
	DecorateActivity(Event{Type: "x", Payload: map[string]string{"secret": "s"}}, &m)
	if raw, _ := json.Marshal(m); strings.Contains(string(raw), "secret") {
		t.Fatalf("untyped payload leaked to SSE: %s", raw)
	}
}
