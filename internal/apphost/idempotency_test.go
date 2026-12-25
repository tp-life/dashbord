package apphost_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"dashbord/internal/apphost"

	"github.com/go-chi/chi/v5"
)

// counterMod counts how often its handlers really run.
type counterMod struct{ create, fail atomic.Int32 }

func (*counterMod) ID() string { return "counter" }
func (m *counterMod) Mount(r chi.Router) {
	r.Post("/counter", func(w http.ResponseWriter, _ *http.Request) {
		n := m.create.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"n":%d}`, n)
	})
	r.Post("/other", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Post("/fail", func(w http.ResponseWriter, _ *http.Request) {
		m.fail.Add(1)
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})
}
func (*counterMod) Close() error { return nil }

func keyed(h http.Handler, method, path, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:9527"+path, strings.NewReader("{}"))
	req.Host = "127.0.0.1:9527"
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func idemServer(t *testing.T) (*counterMod, http.Handler) {
	t.Setenv("DASHBORD_TOKEN", "")
	mod := &counterMod{}
	return mod, apphost.New(openStore(t), mod).Router()
}

func TestIdempotencyReplaysFirstSuccess(t *testing.T) {
	mod, h := idemServer(t)
	first := keyed(h, "POST", "/api/counter", "key-0001-abcd")
	if first.Code != http.StatusCreated || first.Body.String() != `{"n":1}` {
		t.Fatalf("first = %d %s", first.Code, first.Body)
	}
	again := keyed(h, "POST", "/api/counter", "key-0001-abcd")
	if again.Code != http.StatusCreated || again.Body.String() != `{"n":1}` {
		t.Fatalf("replay = %d %s", again.Code, again.Body)
	}
	if again.Header().Get("Idempotent-Replayed") != "true" || again.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay headers = %v", again.Header())
	}
	if n := mod.create.Load(); n != 1 {
		t.Fatalf("handler ran %d times, want 1", n)
	}
	// Another key, and requests without a key, run normally.
	if rec := keyed(h, "POST", "/api/counter", "key-0002-abcd"); rec.Body.String() != `{"n":2}` {
		t.Fatalf("new key = %s", rec.Body)
	}
	keyed(h, "POST", "/api/counter", "")
	keyed(h, "POST", "/api/counter", "")
	if n := mod.create.Load(); n != 4 {
		t.Fatalf("handler ran %d times, want 4", n)
	}
}

func TestIdempotencyKeyBoundToRequest(t *testing.T) {
	_, h := idemServer(t)
	keyed(h, "POST", "/api/counter", "key-0003-abcd")
	if rec := keyed(h, "POST", "/api/other", "key-0003-abcd"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key on another path = %d, want 422", rec.Code)
	}
	if rec := keyed(h, "POST", "/api/counter", "short"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid key = %d, want 400", rec.Code)
	}
}

func TestIdempotencyRetriesFailures(t *testing.T) {
	mod, h := idemServer(t)
	keyed(h, "POST", "/api/fail", "key-0004-abcd")
	keyed(h, "POST", "/api/fail", "key-0004-abcd")
	if n := mod.fail.Load(); n != 2 {
		t.Fatalf("failed request ran %d times, want 2 (errors are not stored)", n)
	}
}

func TestIdempotencyConcurrentRepeats(t *testing.T) {
	mod, h := idemServer(t)
	var wg sync.WaitGroup
	bodies := make([]string, 8)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			bodies[i] = keyed(h, "POST", "/api/counter", "key-0005-abcd").Body.String()
		}(i)
	}
	wg.Wait()
	if n := mod.create.Load(); n != 1 {
		t.Fatalf("handler ran %d times under concurrent repeats, want 1", n)
	}
	for _, b := range bodies {
		if b != `{"n":1}` {
			t.Fatalf("bodies = %v", bodies)
		}
	}
}
