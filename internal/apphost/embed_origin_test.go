package apphost_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/apphost"

	"github.com/go-chi/chi/v5"
)

// embedMod mounts a token-authenticated embed route and a session-authenticated asset route.
type embedMod struct{ probeMod }

func (embedMod) MountRoot(r chi.Router, auth func(http.Handler) http.Handler) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.HandleFunc("/connectors-embed/x/tok/*", ok)
	r.With(auth).Get("/connectors-ui/x/1/*", ok)
}

// Sandboxed connector pages send "Origin: null": only the embed path lets them through (it
// authenticates with its own path token); everything else keeps the cross-site guard.
func TestOriginGuardEmbedExemption(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	h := apphost.New(openStore(t), embedMod{}).Router()
	try := func(method, path, origin, site string) int {
		req := httptest.NewRequest(method, "http://127.0.0.1:9527"+path, nil)
		req.Host = "127.0.0.1:9527"
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", site)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := try(http.MethodPost, "/connectors-embed/x/tok/save", "null", "cross-site"); c != http.StatusOK {
		t.Fatalf("embed from sandbox: %d", c)
	}
	if c := try(http.MethodGet, "/connectors-ui/x/1/index.js", "null", "cross-site"); c != http.StatusForbidden {
		t.Fatalf("assets from sandbox: %d", c)
	}
	if c := try(http.MethodPost, "/api/probe", "null", "cross-site"); c != http.StatusForbidden {
		t.Fatalf("api from sandbox: %d", c)
	}
}
