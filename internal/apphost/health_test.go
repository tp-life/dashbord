package apphost_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/config"
	"dashbord/internal/apphost"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/datadir"
)

func getHealth(t *testing.T, srv *apphost.Server) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9527/api/health", nil)
	req.Host = "127.0.0.1:9527"
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// The desktop shell attaches to a running backend by matching /api/health's identity fields.
func TestHealthIdentityLoopback(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	srv := apphost.New(openStore(t))
	srv.Version, srv.DataDir, srv.ConsoleAddr = "v9.9.9", "/home/u/.dashbord", "127.0.0.1:9528"
	srv.Profile = config.ProfileDesktop
	b := getHealth(t, srv)
	if b["ok"] != true || b["app"] != "dashbord" || b["version"] != "v9.9.9" {
		t.Fatalf("identity = %v", b)
	}
	if b["schema_version"] != float64(store.SchemaVersion) {
		t.Fatalf("schema_version = %v", b["schema_version"])
	}
	if b["data_dir_id"] != datadir.ID("/home/u/.dashbord") || b["data_dir"] != "/home/u/.dashbord" || b["console_addr"] != "127.0.0.1:9528" {
		t.Fatalf("loopback fields = %v", b)
	}
}

// Server profile: /api/health stays unauthenticated, so it must not reveal paths.
func TestHealthHidesPathsInServerMode(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	srv := apphost.New(openStore(t))
	srv.DataDir, srv.ConsoleAddr = "/srv/dashbord", "127.0.0.1:9528"
	srv.Profile, srv.RequireAuth = config.ProfileServer, true
	b := getHealth(t, srv)
	if _, ok := b["data_dir"]; ok {
		t.Fatalf("server mode leaked data_dir: %v", b)
	}
	if _, ok := b["console_addr"]; ok {
		t.Fatalf("server mode leaked console_addr: %v", b)
	}
	if b["data_dir_id"] != datadir.ID("/srv/dashbord") {
		t.Fatalf("data_dir_id = %v", b["data_dir_id"])
	}
}
