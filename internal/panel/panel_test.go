package panel

import (
	"net/http/httptest"
	"reflect"
	"testing"

	"dashbord/internal/config"
)

// Extend turns the kernel's /api/health body into exactly the panel's own, so the desktop shell
// attaches the same way once the flagship runs on workbench.App.
func TestHealthExtendMatchesBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *Auth
	}{
		{"desktop", &Auth{AppID: "dashbord", AppName: "Dashbord"}},
		{"next build", &Auth{AppID: "dashbord-next", AppName: "Dashbord Next"}},
		{"server", &Auth{AppID: "dashbord", AppName: "Dashbord", Profile: config.ProfileServer, RequireAuth: true}},
	} {
		h := Health{Auth: tc.auth, SchemaVersion: 27, Version: "1.2.3", DataDir: "/data/x", ConsoleAddr: "127.0.0.1:9528"}
		kernel := map[string]any{"ok": true, "app": "x", "app_name": "Dashbord", "version": "v", "schema_version": 3, "data_dir_id": "k", "data_dir": "/k"}
		h.Extend(kernel)
		if want := h.Body(); !reflect.DeepEqual(kernel, want) {
			t.Fatalf("%s: extended %v, want %v", tc.name, kernel, want)
		}
		_, hasDir := kernel["data_dir"]
		_, hasConsole := kernel["console_addr"]
		if tc.auth.RequireAuth == (hasDir || hasConsole) {
			t.Fatalf("%s: local paths exposure wrong: %v", tc.name, kernel)
		}
	}
}

// The events-only bearer and inbound pushes are admitted without a panel credential; nothing else.
func TestAdmit(t *testing.T) {
	a := &Auth{EventsToken: "tok"}
	req := func(method, path, auth, remote string) bool {
		r := httptest.NewRequest(method, "http://127.0.0.1:9527"+path, nil)
		r.RemoteAddr = remote
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		return a.Admit(r)
	}
	if !req("GET", "/api/events/stream", "Bearer tok", "127.0.0.1:1") || !req("POST", "/api/inbound/push", "", "10.0.0.2:1") {
		t.Fatal("expected admission")
	}
	if req("GET", "/api/events/stream", "Bearer tok", "10.0.0.2:1") || req("GET", "/api/probe", "Bearer tok", "127.0.0.1:1") {
		t.Fatal("unexpected admission")
	}
	a.Profile = config.ProfileServer
	if req("GET", "/api/events/stream", "Bearer tok", "127.0.0.1:1") {
		t.Fatal("events token admitted in the server profile")
	}
}
