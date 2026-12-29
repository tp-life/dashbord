package apphost_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/apphost"
	"dashbord/internal/autostart"
	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/localmodels"
	"dashbord/internal/store"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	frpmod "dashbord/modules/frp"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/localsvc"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/rss"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("crypto: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type probeMod struct{}

func (probeMod) ID() string { return "probe" }
func (probeMod) Mount(r chi.Router) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Get("/probe", ok)
	r.Get("/local/overview", ok)
	r.Post("/practice/problems/{slug}/run", ok)
	r.Get("/practice/problems/{slug}", ok)
}
func (probeMod) Close() error { return nil }

var _ module.Module = probeMod{}

func serverMode(t *testing.T, allowExec bool) (*apphost.Server, http.Handler) {
	t.Helper()
	t.Setenv("DASHBORD_TOKEN", "")
	srv := apphost.New(openStore(t), probeMod{})
	srv.Profile = "server"
	srv.RequireAuth = true
	srv.TrustedProxies = apphost.ParseTrustedProxies("127.0.0.1,::1")
	caps := features.NewCapabilities(true, allowExec)
	caps.Register(features.CapLocalServices, "本机服务", true, nil)
	caps.Register(features.CapCodeRunner, "代码运行", true, nil)
	srv.Capabilities = caps
	return srv, srv.Router()
}

type call struct {
	method, path, body string
	remote, xff, xfp   string
	cookie             *http.Cookie
	bearer             string
}

func do(h http.Handler, c call) *httptest.ResponseRecorder {
	req := httptest.NewRequest(c.method, "http://127.0.0.1:9527"+c.path, strings.NewReader(c.body))
	req.Host = "127.0.0.1:9527"
	if c.remote != "" {
		req.RemoteAddr = c.remote
	}
	if c.xff != "" {
		req.Header.Set("X-Forwarded-For", c.xff)
	}
	if c.xfp != "" {
		req.Header.Set("X-Forwarded-Proto", c.xfp)
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == "dashbord_session" {
			return c
		}
	}
	return nil
}

func TestServerModeRequiresAuthAndSetupToken(t *testing.T) {
	srv, h := serverMode(t, false)

	// Without any password or token the API is closed (never "open because nothing is configured").
	if rec := do(h, call{method: "GET", path: "/api/probe"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated probe = %d, want 401", rec.Code)
	}
	tok := srv.PrepareSetup()
	if tok == "" {
		t.Fatal("PrepareSetup returned no token")
	}
	var status map[string]any
	rec := do(h, call{method: "GET", path: "/api/auth/status"})
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["setup_required"] != true || status["auth_required"] != true || status["password_mandatory"] != true {
		t.Fatalf("status = %v", status)
	}

	rec = do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`})
	if rec.Code != http.StatusOK {
		t.Fatalf("setup login = %d %s", rec.Code, rec.Body)
	}
	ck := sessionCookie(rec)
	if ck == nil || ck.Value == "" {
		t.Fatal("no session cookie after setup login")
	}

	// Clearing the password is refused in server mode.
	if rec := do(h, call{method: "PUT", path: "/api/settings/panel", body: `{"clear_password":true}`, cookie: ck}); rec.Code != http.StatusBadRequest {
		t.Fatalf("clear password = %d, want 400", rec.Code)
	}

	// Setting the first password keeps this browser logged in and retires the setup token.
	rec = do(h, call{method: "PUT", path: "/api/settings/panel", body: `{"new_password":"correct horse"}`, cookie: ck})
	if rec.Code != http.StatusOK {
		t.Fatalf("set password = %d %s", rec.Code, rec.Body)
	}
	ck2 := sessionCookie(rec)
	if ck2 == nil || ck2.Value == "" {
		t.Fatal("no refreshed cookie after setting password")
	}
	if rec := do(h, call{method: "GET", path: "/api/probe", cookie: ck2}); rec.Code != http.StatusOK {
		t.Fatalf("probe with new session = %d", rec.Code)
	}
	if rec := do(h, call{method: "GET", path: "/api/probe", bearer: tok}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("setup token still accepted after password set: %d", rec.Code)
	}
	if rec := do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("setup token login after password = %d, want 401", rec.Code)
	}
	if got := srv.PrepareSetup(); got != "" {
		t.Fatal("PrepareSetup generated a token although a password exists")
	}
}

func TestTrustedProxyClientIPAndSecureCookie(t *testing.T) {
	srv, h := serverMode(t, false)
	tok := srv.PrepareSetup()

	// Five failures from one real client lock that client out, not everyone behind the proxy.
	for i := 0; i < 5; i++ {
		do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"wrong"}`, remote: "127.0.0.1:5000", xff: "203.0.113.7"})
	}
	if rec := do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`, remote: "127.0.0.1:5000", xff: "203.0.113.7"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked client = %d, want 429", rec.Code)
	}
	rec := do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`, remote: "127.0.0.1:5000", xff: "198.51.100.9", xfp: "https"})
	if rec.Code != http.StatusOK {
		t.Fatalf("other client behind proxy = %d, want 200", rec.Code)
	}
	if ck := sessionCookie(rec); ck == nil || !ck.Secure {
		t.Fatal("cookie must be Secure when the trusted proxy reports https")
	}

	// An untrusted peer cannot spoof X-Forwarded-For / X-Forwarded-Proto.
	for i := 0; i < 5; i++ {
		do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"wrong"}`, remote: "192.0.2.50:1234", xff: "10.9.9.9"})
	}
	if rec := do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`, remote: "192.0.2.50:1234", xff: "10.9.9.10"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF escaped the lockout: %d", rec.Code)
	}
	rec = do(h, call{method: "POST", path: "/api/auth/login", body: `{"password":"` + tok + `"}`, remote: "192.0.2.51:1234", xfp: "https"})
	if ck := sessionCookie(rec); ck == nil || ck.Secure {
		t.Fatal("X-Forwarded-Proto from an untrusted peer must be ignored")
	}
}

func TestExecCapabilitiesRestrictedInServerMode(t *testing.T) {
	srv, h := serverMode(t, false)
	tok := srv.PrepareSetup()

	rec := do(h, call{method: "GET", path: "/api/local/overview", bearer: tok})
	if rec.Code != http.StatusForbidden || !bytes.Contains(rec.Body.Bytes(), []byte("capability_unavailable")) {
		t.Fatalf("local services = %d %s, want 403 capability_unavailable", rec.Code, rec.Body)
	}
	if rec := do(h, call{method: "POST", path: "/api/practice/problems/two-sum/run", bearer: tok}); rec.Code != http.StatusForbidden {
		t.Fatalf("code runner = %d, want 403", rec.Code)
	}
	if rec := do(h, call{method: "GET", path: "/api/practice/problems/two-sum", bearer: tok}); rec.Code != http.StatusOK {
		t.Fatalf("reading a problem = %d, want 200", rec.Code)
	}

	var list struct {
		ExecAllowed  bool                  `json:"exec_allowed"`
		Capabilities []features.Capability `json:"capabilities"`
	}
	rec = do(h, call{method: "GET", path: "/api/capabilities", bearer: tok})
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.ExecAllowed || len(list.Capabilities) == 0 || list.Capabilities[0].Status != features.CapRestricted {
		t.Fatalf("capabilities = %s", rec.Body)
	}

	_, h2 := serverMode(t, true)
	// DASHBORD_ALLOW_EXEC=1 opens the exec group (auth still required).
	rec = do(h2, call{method: "GET", path: "/api/local/overview"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("allow-exec server still needs auth: %d", rec.Code)
	}
}

func TestDesktopProfileUnchanged(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	srv := apphost.New(openStore(t), probeMod{})
	srv.Capabilities = features.NewCapabilities(false, false)
	srv.Capabilities.Register(features.CapLocalServices, "本机服务", true, nil)
	h := srv.Router()
	if tok := srv.PrepareSetup(); tok != "" {
		t.Fatal("desktop profile on loopback must not need a setup token")
	}
	if rec := do(h, call{method: "GET", path: "/api/local/overview"}); rec.Code != http.StatusOK {
		t.Fatalf("desktop local services = %d, want 200", rec.Code)
	}
}

// TestCapRulesMatchRoutes walks the real module routers so the capability rule table cannot drift
// away from the routes it protects.
func TestCapRulesMatchRoutes(t *testing.T) {
	st := openStore(t)
	dir := t.TempDir()
	bus := events.New()
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	runner := cmdkit.NewExecRunner(func() string { return "" })
	recs := st.DeployRecords()
	mods := []module.Module{
		localMod,
		projects.NewWithStore(st.ProjectsStore()),
		deploy.NewServer(recs, &deployer.Engine{Store: recs, ArtifactsDir: dir}),
		practice.NewWithStore(st.PracticeStore(), dir),
		connector.NewManager(st, bus, proxyd.New()),
		frpmod.NewWithStore(st.FrpStore(), runner, nil, dir),
		autostart.New(runner, dir),
		localmodels.New(st, dir, bus),
		rss.NewWithStore(st.RSSStore()),
		plugins.New(st.Plugins(), filepath.Join(dir, "plugins")),
	}
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		for _, m := range mods {
			m.Mount(r)
		}
	})
	var routes []string
	_ = chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes = append(routes, method+" "+strings.TrimPrefix(strings.ReplaceAll(route, "/*/", "/"), "/api"))
		return nil
	})
	for _, rule := range apphost.CapRulePatterns() {
		found := false
		for _, rt := range routes {
			method, path, _ := strings.Cut(rt, " ")
			if rule.Method != "" && rule.Method != method {
				continue
			}
			if apphost.CapabilityFor(method, sample(path)) == rule.Cap {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("capability rule %s %s (%s) matches no registered route", rule.Method, rule.Pattern, rule.Cap)
		}
	}
}

// sample turns a chi route pattern into a concrete path.
func sample(route string) string {
	parts := strings.Split(route, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "{") {
			parts[i] = "x"
		}
	}
	return strings.TrimSuffix(strings.Join(parts, "/"), "/*")
}

// TestManagedConnectorRoutesNeedLocalInstall: installing and running managed connectors acts on
// this host, so every managed route needs CapLocalInstall (server mode keeps it off by default).
func TestManagedConnectorRoutesNeedLocalInstall(t *testing.T) {
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/connectors/managed/stage-archive"},
		{http.MethodPost, "/connectors/managed/stage-github"},
		{http.MethodPost, "/connectors/managed/install"},
		{http.MethodPost, "/connectors/dynamic/task-shelf/managed"},
	} {
		if got := apphost.CapabilityFor(c.method, c.path); got != features.CapLocalInstall {
			t.Errorf("%s %s needs %q, rule gives %q", c.method, c.path, features.CapLocalInstall, got)
		}
	}
	if got := apphost.CapabilityFor(http.MethodGet, "/connectors/dynamic/task-shelf/managed"); got != "" {
		t.Errorf("reading the managed status should not need a capability, got %q", got)
	}
}
