package proxyd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/connector"

	"github.com/go-chi/chi/v5"
)

// fakeProxyd emulates the proxyd endpoints the integration uses, with Basic auth.
type fakeProxyd struct {
	mu           sync.Mutex
	controlHosts []string
	nodes        []map[string]string
	meta         bool
	lastMode     string
}

func (f *fakeProxyd) handler() http.Handler {
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if u, p, ok := r.BasicAuth(); !ok || u != "proxyd" || p != "secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/meta", auth(func(w http.ResponseWriter, r *http.Request) {
		if !f.meta {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(Meta{Name: "proxyd", Version: "v1.2.3", APIVersion: 1, Capabilities: []string{"tailscale-compat"}})
	}))
	mux.HandleFunc("GET /api/overview", auth(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mode":"rule","listen":"0.0.0.0","mixed_port":7890}`))
	}))
	mux.HandleFunc("GET /api/tailscale-compat", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(TailscaleCompat{Enabled: true, DetectEnabled: true, ControlHosts: f.controlHosts})
	}))
	mux.HandleFunc("POST /api/tailscale-compat", auth(func(w http.ResponseWriter, r *http.Request) {
		var in TailscaleCompat
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.controlHosts = in.ControlHosts
		f.mu.Unlock()
	}))
	mux.HandleFunc("POST /api/manual-nodes", auth(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.nodes = append(f.nodes, in)
		f.mu.Unlock()
	}))
	mux.HandleFunc("POST /api/mode", auth(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.lastMode = in["mode"]
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	return mux
}

func setup(t *testing.T, meta bool, password string) (*Integration, *fakeProxyd, connector.Config) {
	f := &fakeProxyd{meta: meta, controlHosts: []string{"existing.example.com"}}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	cfg := connector.Config{Enabled: true, Settings: map[string]string{"url": srv.URL}, Secrets: map[string]string{"password": password}}
	p := New()
	p.Configure(cfg)
	return p, f, cfg
}

func TestCheckMetaFallbackAndAuth(t *testing.T) {
	p, _, cfg := setup(t, true, "secret")
	if st := p.Check(context.Background(), cfg); st.State != connector.StateOK || st.Version != "v1.2.3" || !st.Has("tailscale-compat") {
		t.Fatalf("meta check = %+v", st)
	}
	p, _, cfg = setup(t, false, "secret")
	if st := p.Check(context.Background(), cfg); st.State != connector.StateOK || !st.Has("manual-nodes") {
		t.Fatalf("fallback check = %+v", st)
	}
	p, _, cfg = setup(t, true, "wrong")
	if st := p.Check(context.Background(), cfg); st.State != connector.StateError || !strings.Contains(st.Message, "认证失败") {
		t.Fatalf("bad auth check = %+v", st)
	}
}

func TestAddControlHostIdempotent(t *testing.T) {
	p, f, _ := setup(t, true, "secret")
	changed, err := p.AddControlHost(context.Background(), "HS.Example.com")
	if err != nil || !changed {
		t.Fatalf("add: %v %v", changed, err)
	}
	changed, err = p.AddControlHost(context.Background(), "hs.example.com")
	if err != nil || changed {
		t.Fatalf("second add must be a no-op: %v %v", changed, err)
	}
	if strings.Join(f.controlHosts, ",") != "existing.example.com,hs.example.com" {
		t.Fatalf("control hosts = %v", f.controlHosts)
	}
}

func TestRoutesValidateAndForward(t *testing.T) {
	p, f, _ := setup(t, true, "secret")
	r := chi.NewRouter()
	p.Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/mode", strings.NewReader(`{"mode":"evil"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode accepted: %d", w.Code)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/mode", strings.NewReader(`{"mode":"global"}`)))
	if w.Code != 200 || f.lastMode != "global" {
		t.Fatalf("mode forward: %d %s %q", w.Code, w.Body, f.lastMode)
	}
	addr, err := p.MixedProxyAddr(context.Background())
	if err != nil || addr != "127.0.0.1:7890" {
		t.Fatalf("mixed addr = %q %v", addr, err)
	}
}

func TestConsoleURL(t *testing.T) {
	cases := []struct {
		panel, addr, want string
		ok                bool
	}{
		{"127.0.0.1:9527", "127.0.0.1:9528", "http://127.0.0.1:9528/", true},
		{"localhost:9527", "127.0.0.1:9528", "http://localhost:9528/", true},
		{"192.168.1.5:9527", "127.0.0.1:9528", "", false},
		{"192.168.1.5:9527", "0.0.0.0:9528", "http://192.168.1.5:9528/", true},
		{"127.0.0.1:9527", "", "", false},
	}
	for _, c := range cases {
		got, ok := ConsoleURL(c.panel, c.addr, false)
		if got != c.want || ok != c.ok {
			t.Errorf("ConsoleURL(%q,%q) = %q,%v want %q,%v", c.panel, c.addr, got, ok, c.want, c.ok)
		}
	}
}

func TestConsoleProxyInjectsAuthAndRewritesOrigin(t *testing.T) {
	var gotAuth, gotOrigin, gotHost, gotCookie string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		gotAuth, gotOrigin, gotHost, gotCookie = u+":"+p, r.Header.Get("Origin"), r.Host, r.Header.Get("Cookie")
		w.Header().Set("WWW-Authenticate", `Basic realm="proxyd"`)
		_, _ = w.Write([]byte("ok"))
	}))
	defer up.Close()
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL}, Secrets: map[string]string{"password": "secret"}})
	cp := &ConsoleProxy{Integration: p, Enabled: func() bool { return true }}
	req := httptest.NewRequest("POST", "http://127.0.0.1:9528/api/mode", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:9528")
	req.Header.Set("Cookie", "dashbord_session=abc")
	w := httptest.NewRecorder()
	cp.ServeHTTP(w, req)
	upHost := strings.TrimPrefix(up.URL, "http://")
	if gotAuth != "proxyd:secret" || gotOrigin != up.URL || gotHost != upHost || gotCookie != "" || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("auth=%q origin=%q host=%q cookie=%q www=%q", gotAuth, gotOrigin, gotHost, gotCookie, w.Header().Get("WWW-Authenticate"))
	}
	disabled := &ConsoleProxy{Integration: p, Enabled: func() bool { return false }}
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("disabled console must be refused: %d", w.Code)
	}
}
