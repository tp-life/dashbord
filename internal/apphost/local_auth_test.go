package apphost_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/apphost"

	"github.com/tp-life/dashbord/modules/localsvc"
)

// TestLocalRoutesRequirePanelAuth: once a panel password is set, the 本机服务 routes (which can run
// commands on this machine) answer 401 without a session.
func TestLocalRoutesRequirePanelAuth(t *testing.T) {
	st := openStore(t)
	mod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(t.TempDir(), "local"))
	if err != nil {
		t.Fatal(err)
	}
	mod.Start()
	t.Cleanup(func() { _ = mod.Close() })
	router := apphost.New(st, mod).Router()
	do := func(method, target, body string) int {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = "127.0.0.1:9527"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := do(http.MethodPut, "/api/settings/panel", `{"new_password":"lock-me"}`); code != http.StatusOK {
		t.Fatalf("enable panel password: %d", code)
	}
	for _, target := range []string{"/api/local/services", "/api/local/discover?q=ssh", "/api/local/capabilities"} {
		if code := do(http.MethodGet, target, ""); code != http.StatusUnauthorized {
			t.Errorf("%s without session: got %d, want 401", target, code)
		}
	}
	if code := do(http.MethodPost, "/api/local/services", `{"kind":"process","spec":{"command":"id"}}`); code != http.StatusUnauthorized {
		t.Errorf("create without session: got %d, want 401", code)
	}
}
