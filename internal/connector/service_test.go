package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"github.com/tp-life/workbench/crypto"

	"github.com/go-chi/chi/v5"
)

type svcInteg struct{ fakeInteg }

func (s *svcInteg) ID() string { return "tool" }
func (s *svcInteg) Spec() Spec {
	return Spec{ID: "tool", Title: "Tool", Kind: KindHTTP, Services: []ServiceRef{{Kind: "systemd", Scope: "system", Ref: "tool.service", Name: "tool"}}}
}

func TestControlServiceAllowlistAndErrors(t *testing.T) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bus := events.New()
	var mu sync.Mutex
	var published []events.Event
	bus.Tap(func(ev events.Event) { mu.Lock(); published = append(published, ev); mu.Unlock() })
	m := NewManager(st, bus, &svcInteg{}) // never enabled: control must still work
	m.Start()
	defer m.Close()

	var calls []string
	var failWith error
	m.SetServiceController(func(ctx context.Context, ref ServiceRef, action string) (ServiceRuntime, error) {
		calls = append(calls, action+" "+ref.Kind+"/"+ref.Scope+"/"+ref.Ref)
		if failWith != nil {
			return ServiceRuntime{}, failWith
		}
		return ServiceRuntime{State: RuntimeStopped}, nil
	})
	m.SetRuntimeProbe(func(ctx context.Context, ref ServiceRef) ServiceRuntime { return ServiceRuntime{State: RuntimeStopped} })

	r := chi.NewRouter()
	m.Mount(r)
	post := func(id, body string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/connectors/"+id+"/service", strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if code, _ := post("nope", `{"ref":"tool.service","action":"stop"}`); code != http.StatusNotFound {
		t.Fatalf("unknown integration: %d", code)
	}
	if code, _ := post("tool", `{"ref":"sshd.service","action":"stop"}`); code != http.StatusForbidden {
		t.Fatalf("undeclared ref: %d", code)
	}
	if code, _ := post("tool", `{"ref":"tool.service","action":"disable"}`); code != http.StatusBadRequest {
		t.Fatalf("bad action: %d", code)
	}
	if code, _ := post("tool", `{`); code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", code)
	}
	if len(calls) != 0 {
		t.Fatalf("controller called for rejected requests: %v", calls)
	}

	code, out := post("tool", `{"ref":"tool.service","action":"stop"}`)
	if code != http.StatusOK || out["runtime"].(map[string]any)["state"] != RuntimeStopped {
		t.Fatalf("stop: %d %v", code, out)
	}
	if strings.Join(calls, ";") != "stop systemd/system/tool.service" {
		t.Fatalf("calls = %v", calls)
	}

	failWith = fmt.Errorf("wrapped: %w", cmdkit.ErrSudoRequired)
	code, out = post("tool", `{"ref":"tool.service","action":"start"}`)
	if code != http.StatusForbidden || out["sudo_required"] != true {
		t.Fatalf("sudo: %d %v", code, out)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(published) != 2 || published[0].Type != TypeConnectorService || published[0].Severity != events.SeverityOK ||
		published[1].Severity != events.SeverityError || published[0].Summary != "已停止 tool.service（Tool）" {
		t.Fatalf("published = %+v", published)
	}
}
