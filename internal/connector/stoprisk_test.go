package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type riskyInteg struct {
	svcInteg
	risk  string
	delay time.Duration
	calls int
}

func (r *riskyInteg) StopRisk(ctx context.Context) string {
	r.calls++
	select {
	case <-time.After(r.delay):
		return r.risk
	case <-ctx.Done():
		return "too late"
	}
}

func TestRuntimeEndpointStopRisk(t *testing.T) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in := &riskyInteg{risk: "network may drop"}
	m := NewManager(st, events.New(), in)
	m.Start()
	defer m.Close()

	state := RuntimeRunning
	m.SetRuntimeProbe(func(ctx context.Context, ref ServiceRef) ServiceRuntime {
		return ServiceRuntime{ServiceRef: ref, State: state}
	})
	r := chi.NewRouter()
	m.Mount(r)
	get := func() (string, string) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/connectors/tool/runtime", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		var out struct {
			Runtime  Runtime `json:"runtime"`
			StopRisk string  `json:"stop_risk"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Runtime.State, out.StopRisk
	}

	if s, risk := get(); s != RuntimeRunning || risk != "network may drop" {
		t.Fatalf("running: %q %q", s, risk)
	}
	state = RuntimeStopped
	calls := in.calls
	if s, risk := get(); s != RuntimeStopped || risk != "" || in.calls != calls {
		t.Fatalf("stopped: %q %q (calls %d→%d)", s, risk, calls, in.calls)
	}
}

func TestStopRiskTimeoutIsEmpty(t *testing.T) {
	in := &riskyInteg{risk: "x", delay: time.Hour}
	m := &Manager{byID: map[string]Integration{"tool": in}}
	start := time.Now()
	if got := m.StopRisk(context.Background(), "tool"); got != "" {
		t.Fatalf("slow risk should be empty, got %q", got)
	}
	if time.Since(start) > stopRiskTimeout+time.Second {
		t.Fatal("StopRisk did not respect its timeout")
	}
	if got := m.StopRisk(context.Background(), "missing"); got != "" {
		t.Fatalf("unknown id: %q", got)
	}
}
