package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type fakeInteg struct {
	mu  sync.Mutex
	cfg Config
}

func (f *fakeInteg) ID() string { return "fake" }
func (f *fakeInteg) Spec() Spec {
	return Spec{ID: "fake", Title: "Fake", Kind: KindHTTP, Fields: []Field{
		{Key: "url", Label: "地址", Type: FieldURL, Required: true},
		{Key: "password", Label: "密码", Type: FieldPassword},
	}}
}
func (f *fakeInteg) Configure(c Config) { f.mu.Lock(); f.cfg = c; f.mu.Unlock() }
func (f *fakeInteg) Check(ctx context.Context, c Config) Status {
	if c.Secrets["password"] == "good" {
		return Status{State: StateOK, Version: "1"}
	}
	return Status{State: StateError, Message: "bad password"}
}
func (f *fakeInteg) Mount(r chi.Router) {
	r.Get("/ping", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("pong")) })
}
func (f *fakeInteg) Close() error { return nil }

func newTestManager(t *testing.T) (*Manager, http.Handler) {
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
	t.Cleanup(func() { _ = st.Close() })
	m := NewManager(st, events.New(), &fakeInteg{})
	m.Start()
	t.Cleanup(func() { _ = m.Close() })
	r := chi.NewRouter()
	m.Mount(r)
	return m, r
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestManagerGuardsDisabledAndHidesSecrets(t *testing.T) {
	m, h := newTestManager(t)
	if w := do(h, "GET", "/x/fake/ping", ""); w.Code != http.StatusConflict {
		t.Fatalf("disabled integration must be guarded, got %d", w.Code)
	}
	if w := do(h, "PUT", "/connectors/fake", `{"enabled":true,"settings":{}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing required field must fail: %d %s", w.Code, w.Body)
	}
	w := do(h, "PUT", "/connectors/fake", `{"enabled":true,"settings":{"url":"http://x","bogus":"1"},"secrets":{"password":"good"}}`)
	if w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "good") || strings.Contains(w.Body.String(), "bogus") {
		t.Fatalf("secret or undeclared field leaked: %s", w.Body)
	}
	var v connectorView
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	if v.Status.State != StateOK || len(v.SecretsSet) != 1 {
		t.Fatalf("view = %+v", v)
	}
	if w := do(h, "GET", "/x/fake/ping", ""); w.Body.String() != "pong" {
		t.Fatalf("enabled integration route: %d %s", w.Code, w.Body)
	}
	// Test with unsaved wrong password does not change stored state.
	w = do(h, "POST", "/connectors/fake/test", `{"settings":{"url":"http://x"},"secrets":{"password":"bad"}}`)
	if !strings.Contains(w.Body.String(), "bad password") || m.Status("fake").State != StateOK {
		t.Fatalf("test: %s / %+v", w.Body, m.Status("fake"))
	}
	man := m.Manifests()
	if len(man) != 1 || !man[0].Enabled || man[0].Kind != "connector" {
		t.Fatalf("manifests = %+v", man)
	}
}
