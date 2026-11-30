package proxyd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/connector"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// The terminal WebSocket reaches proxyd with the integration's credentials, without the browser's
// Origin or cookies, with only sanitised cols/rows, and frames flow both ways.
func TestTerminalProxiesWebSocket(t *testing.T) {
	type seen struct{ auth, origin, cookie, query string }
	got := make(chan seen, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/remote/terminal" {
			http.NotFound(w, r)
			return
		}
		got <- seen{r.Header.Get("Authorization"), r.Header.Get("Origin"), r.Header.Get("Cookie"), r.URL.RawQuery}
		u := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
		conn, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, b, err := conn.ReadMessage()
			if err != nil {
				return
			}
			_ = conn.WriteMessage(mt, append([]byte("echo:"), b...))
		}
	}))
	defer up.Close()

	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL, "username": "proxyd"}, Secrets: map[string]string{"password": "s3cret"}})
	r := chi.NewRouter()
	p.Mount(r)
	front := httptest.NewServer(r)
	defer front.Close()

	h := http.Header{}
	h.Set("Origin", "http://dashbord.example")
	h.Set("Cookie", "session=abc")
	ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(front.URL, "http")+"/remote/terminal?cols=120&rows=0&evil=1", h)
	if err != nil {
		t.Fatalf("dial: %v (resp %v)", err, resp)
	}
	defer ws.Close()

	s := <-got
	if !strings.HasPrefix(s.auth, "Basic ") || s.origin != "" || s.cookie != "" {
		t.Fatalf("headers not rewritten: %+v", s)
	}
	if s.query != "cols=120" {
		t.Fatalf("query = %q, want only valid cols", s.query)
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	mt, b, err := ws.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(b) != "echo:ls\r" {
		t.Fatalf("echo: %v %d %q", err, mt, b)
	}
}

func TestTerminalUpstreamDown(t *testing.T) {
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": "http://127.0.0.1:1"}})
	r := chi.NewRouter()
	p.Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/remote/terminal", nil))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "proxyd:") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}
