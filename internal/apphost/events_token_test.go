package apphost_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/config"
	"dashbord/internal/apphost"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type streamMod struct{ probeMod }

func (streamMod) ID() string { return "activity" }
func (streamMod) Mount(r chi.Router) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Get("/events/stream", ok)
	r.Get("/probe", ok)
}

// The desktop events token reads the activity stream from loopback while a panel password is set,
// and opens nothing else.
func TestEventsTokenScope(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	st := openStore(t)
	if _, err := st.SavePanelSettings(store.PanelSettingsInput{NewPassword: "correct horse battery"}, false); err != nil {
		t.Fatal(err)
	}
	srv := apphost.New(st, streamMod{})
	srv.EventsToken = "tok-123"
	h := srv.Router()
	do := func(path, auth, remote string) int {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9527"+path, nil)
		req.Host = "127.0.0.1:9527"
		req.RemoteAddr = remote
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	cases := []struct {
		name, path, auth, remote string
		want                     int
	}{
		{"token on stream", "/api/events/stream", "Bearer tok-123", "127.0.0.1:5000", http.StatusOK},
		{"no token", "/api/events/stream", "", "127.0.0.1:5000", http.StatusUnauthorized},
		{"wrong token", "/api/events/stream", "Bearer nope", "127.0.0.1:5000", http.StatusUnauthorized},
		{"other api", "/api/probe", "Bearer tok-123", "127.0.0.1:5000", http.StatusUnauthorized},
		{"non-loopback", "/api/events/stream", "Bearer tok-123", "192.168.1.9:5000", http.StatusUnauthorized},
	}
	for _, c := range cases {
		if got := do(c.path, c.auth, c.remote); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}

	// Configuration is read once, when the App is built: a server-profile panel is a new server.
	srv = apphost.New(st, streamMod{})
	srv.EventsToken = "tok-123"
	srv.Profile = config.ProfileServer
	h = srv.Router()
	if got := do("/api/events/stream", "Bearer tok-123", "127.0.0.1:5000"); got != http.StatusUnauthorized {
		t.Errorf("server profile: status %d, want 401", got)
	}
}

// A signed-in page mints an events-only token for an attached desktop shell.
func TestMintEventsToken(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	st := openStore(t)
	srv := apphost.New(st, streamMod{})
	h := srv.Router()
	req := func(method, path, auth, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:9527"+path, nil)
		r.Host = "127.0.0.1:9527"
		r.RemoteAddr = remote
		r.Header.Set("Origin", "http://127.0.0.1:9527")
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := req(http.MethodPost, "/api/auth/events-token", "", "127.0.0.1:1")
	if rec.Code != http.StatusOK {
		t.Fatalf("mint: %d %s", rec.Code, rec.Body.String())
	}
	var body struct{ Token string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Token) != 64 {
		t.Fatalf("token = %q, %v", body.Token, err)
	}
	if rec := req(http.MethodPost, "/api/auth/events-token", "", "10.0.0.2:1"); rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback mint: %d", rec.Code)
	}
	// Once a password is set, the minted token still reads the stream, and only the stream.
	if _, err := st.SavePanelSettings(store.PanelSettingsInput{NewPassword: "correct horse battery"}, false); err != nil {
		t.Fatal(err)
	}
	if rec := req(http.MethodGet, "/api/events/stream", "Bearer "+body.Token, "127.0.0.1:2"); rec.Code != http.StatusOK {
		t.Fatalf("stream with minted token: %d", rec.Code)
	}
	if rec := req(http.MethodGet, "/api/probe", "Bearer "+body.Token, "127.0.0.1:2"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other api with minted token: %d", rec.Code)
	}
}
