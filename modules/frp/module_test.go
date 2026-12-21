package frp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/go-chi/chi/v5"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/localsvc"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, closeFn := openStoreAt(t, filepath.Join(dir, "test.db"), cipher)
	t.Cleanup(closeFn)
	return st
}

// openStoreAt opens a kernel store with the frp and local services schemas.
func openStoreAt(t *testing.T, dbPath string, cipher *crypto.Cipher) (*Store, func()) {
	t.Helper()
	wb, err := wbstore.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("frp", Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("local", localsvc.Migrations()); err != nil {
		t.Fatal(err)
	}
	return NewStore(wb), func() { wb.Close() }
}

// newTestModule builds the module the way the flagship wires it: local frpc units are recorded
// in the local services store.
func newTestModule(st *Store, runner cmdkit.Runner, local LocalServices, dataDir string) *Module {
	m := NewWithStore(st, runner, local, nil, dataDir)
	m.LocalRecords = localsvc.NewStore(st.WB())
	return m
}

// fakeRunner accepts every command (frpc verify passes).
type fakeRunner struct{ calls []string }

func (f *fakeRunner) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	f.calls = append(f.calls, c.String())
	return nil, nil
}
func (f *fakeRunner) Stream(context.Context, cmdkit.Cmd) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (f *fakeRunner) LookPath(string) bool { return true }

type fakeLocal struct{ state string }

func (f *fakeLocal) StatusOfRef(context.Context, string, string, string) localsvc.RefStatus {
	return localsvc.RefStatus{State: f.state}
}
func (f *fakeLocal) ControlRef(context.Context, string, string, string, string) (localsvc.RefStatus, error) {
	return localsvc.RefStatus{State: f.state}, nil
}

func seed(t *testing.T, st *Store) (*FrpServer, *FrpClient) {
	t.Helper()
	srv := &FrpServer{HostID: "h1", Addr: "1.2.3.4", BindPort: 7000, SubdomainHost: "frp.example.com", VhostHTTPPort: 8080,
		AllowPorts: "6000-7000", DashboardPort: 7500, DashboardUser: "admin", Token: "tok-12345678", DashboardPass: "pass-12345678"}
	if err := st.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	c := &FrpClient{ServerID: srv.ID, Name: "local", AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-12345678"}
	if err := st.UpsertFrpClient(c); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func TestStoreKeepsIDsAndSecrets(t *testing.T) {
	st := openStore(t)
	srv, c := seed(t, st)
	again := &FrpServer{HostID: "h1", Addr: "5.6.7.8", BindPort: 7001, Token: "new-12345678", DashboardPass: "x-12345678"}
	if err := st.UpsertFrpServer(again); err != nil || again.ID != srv.ID {
		t.Fatalf("reinstall must keep the server id: %v %s %s", err, again.ID, srv.ID)
	}
	got, err := st.GetFrpServer(srv.ID)
	if err != nil || got.Token != "new-12345678" || got.Addr != "5.6.7.8" {
		t.Fatalf("server: %+v %v", got, err)
	}
	gc, err := st.GetFrpClientByHost("")
	if err != nil || gc.ID != c.ID || gc.AdminPass != "adm-12345678" || !gc.IsLocal() {
		t.Fatalf("client: %+v %v", gc, err)
	}
}

func TestValidateProxyConflicts(t *testing.T) {
	st := openStore(t)
	srv, c := seed(t, st)
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	ssh := &FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalPort: 22, RemotePort: 6022, Enabled: true}
	web := &FrpProxy{ClientID: c.ID, Name: "web", Type: "http", LocalPort: 3000, Subdomain: "demo", Enabled: true}
	for _, p := range []*FrpProxy{ssh, web} {
		if err := m.validateProxy(p, srv); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveFrpProxy(p); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]*FrpProxy{
		"same tcp port":   {ClientID: c.ID, Name: "x", Type: "tcp", LocalPort: 80, RemotePort: 6022, Enabled: true},
		"same subdomain":  {ClientID: c.ID, Name: "y", Type: "http", LocalPort: 80, Subdomain: "demo", Enabled: true},
		"outside range":   {ClientID: c.ID, Name: "z", Type: "tcp", LocalPort: 80, RemotePort: 9000, Enabled: true},
		"bind port taken": {ClientID: c.ID, Name: "w", Type: "tcp", LocalPort: 80, RemotePort: 7000, Enabled: true},
	}
	srvWide := *srv
	srvWide.AllowPorts = ""
	for name, p := range cases {
		target := srv
		if name == "bind port taken" {
			target = &srvWide
		}
		if err := m.validateProxy(p, target); err == nil {
			t.Errorf("%s: expected conflict", name)
		}
	}
	// udp may reuse a tcp port number; editing a tunnel does not collide with itself.
	if err := m.validateProxy(&FrpProxy{ClientID: c.ID, Name: "u", Type: "udp", LocalPort: 53, RemotePort: 6022, Enabled: true}, srv); err != nil {
		t.Errorf("udp on tcp port: %v", err)
	}
	if err := m.validateProxy(ssh, srv); err != nil {
		t.Errorf("self: %v", err)
	}
	// Disabled tunnels do not reserve anything.
	if err := m.validateProxy(&FrpProxy{ClientID: c.ID, Name: "d", Type: "tcp", LocalPort: 1, RemotePort: 6022}, srv); err != nil {
		t.Errorf("disabled: %v", err)
	}
}

// adminServer fakes the frpc admin API; reloads fail while fail is set.
func adminServer(t *testing.T, fail *atomic.Bool, reloads *atomic.Int32) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "adm-12345678" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/reload":
			reloads.Add(1)
			if fail.Load() {
				http.Error(w, "proxy [x] start error", http.StatusInternalServerError)
				return
			}
		case "/api/status":
			_, _ = w.Write([]byte(`{"tcp":[{"name":"ssh","type":"tcp","status":"running","remote_addr":"1.2.3.4:6022"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	n, _ := strconv.Atoi(port)
	return n
}

func TestLocalApplyReloadAndRollback(t *testing.T) {
	st := openStore(t)
	_, c := seed(t, st)
	var fail atomic.Bool
	var reloads atomic.Int32
	c.AdminPort = adminServer(t, &fail, &reloads)
	if err := st.UpsertFrpClient(c); err != nil {
		t.Fatal(err)
	}
	local := &fakeLocal{state: localsvc.StateRunning}
	m := newTestModule(st, &fakeRunner{}, local, t.TempDir())
	ctx := context.Background()

	p := &FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022, Enabled: true}
	if err := st.SaveFrpProxy(p); err != nil {
		t.Fatal(err)
	}
	if note, err := m.applyClient(ctx, c); err != nil || !strings.Contains(note, "热加载") {
		t.Fatalf("apply: %q %v", note, err)
	}
	good, _ := os.ReadFile(m.configPath())
	if !strings.Contains(string(good), "remotePort = 6022") {
		t.Fatalf("config not written:\n%s", good)
	}

	// A failing reload restores the previous file.
	fail.Store(true)
	p.RemotePort = 6100
	if err := st.SaveFrpProxy(p); err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyClient(ctx, c); err == nil {
		t.Fatal("expected reload failure")
	}
	after, _ := os.ReadFile(m.configPath())
	if string(after) != string(good) {
		t.Fatalf("config was not restored:\n%s", after)
	}

	// A stopped frpc only gets the file.
	fail.Store(false)
	local.state = localsvc.StateStopped
	before := reloads.Load()
	if note, err := m.applyClient(ctx, c); err != nil || !strings.Contains(note, "未在运行") {
		t.Fatalf("stopped apply: %q %v", note, err)
	}
	if reloads.Load() != before {
		t.Fatal("must not reload a stopped frpc")
	}

	// Status goes through the admin API when running.
	local.state = localsvc.StateRunning
	state, proxies, err := m.localClientStatus(ctx, c)
	if err != nil || state != stateRunning || len(proxies) != 1 || proxies[0].RemoteAddr != "1.2.3.4:6022" {
		t.Fatalf("status: %s %+v %v", state, proxies, err)
	}
}

func TestDeleteProxyRestoresOnFailure(t *testing.T) {
	st := openStore(t)
	_, c := seed(t, st)
	p := &FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022, Enabled: true}
	if err := st.SaveFrpProxy(p); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteFrpProxy(p.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertFrpProxy(p); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetFrpProxy(p.ID)
	if err != nil || got.RemotePort != 6022 || !got.Enabled {
		t.Fatalf("restored: %+v %v", got, err)
	}
}

func TestPlanImport(t *testing.T) {
	st := openStore(t)
	srv, c := seed(t, st)
	if err := st.SaveFrpProxy(&FrpProxy{ClientID: c.ID, Name: "taken", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 1, RemotePort: 6001, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	cfg := `serverAddr = "1.2.3.4"
auth.token = "tok-12345678"
[[proxies]]
name = "ssh"
type = "tcp"
localPort = 22
remotePort = 6022
[[proxies]]
name = "dup"
type = "tcp"
localPort = 23
remotePort = 6001
[[proxies]]
name = "out"
type = "tcp"
localPort = 24
remotePort = 9999
`
	plan, err := m.planImport(importSource{Content: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ServerID != srv.ID || plan.Error != "" || len(plan.Client.Proxies) != 1 || plan.Client.Proxies[0].Name != "ssh" {
		t.Fatalf("plan: %+v %+v", plan, plan.Client.Proxies)
	}
	if !strings.Contains(plan.Extra, `name = "dup"`) || !strings.Contains(plan.Extra, `name = "out"`) {
		t.Fatalf("conflicting tunnels must be kept verbatim:\n%s", plan.Extra)
	}

	plan, _ = m.planImport(importSource{Content: strings.Replace(cfg, "tok-12345678", "other-token", 1)})
	if plan.Error == "" {
		t.Fatal("token mismatch not reported")
	}

	plan, err = m.planImport(importSource{Content: strings.Replace(cfg, "1.2.3.4", "9.9.9.9", 1)})
	if err != nil || plan.ServerKind != "new" || len(plan.Client.Proxies) != 3 {
		t.Fatalf("unknown server: %+v %v", plan, err)
	}
	ext := &FrpServer{HostID: NewExternalFrpHostID(), Addr: "9.9.9.9", BindPort: 7000}
	if err := st.UpsertFrpServer(ext); err != nil {
		t.Fatal(err)
	}
	got, err := st.FindFrpServerByAddr("9.9.9.9", 7000)
	if err != nil || !got.External || got.ID != ext.ID {
		t.Fatalf("external: %+v %v", got, err)
	}
}

func TestProxyAccess(t *testing.T) {
	srv := &FrpServer{Addr: "1.2.3.4", Managed: true, SubdomainHost: "frp.example.com"}
	info := &ServerInfo{VhostHTTPPort: 8080, VhostHTTPSPort: 443, SubdomainHost: "frp.example.com"}
	cases := []struct {
		p    ServerProxy
		want string
	}{
		{ServerProxy{Type: "tcp", Conf: map[string]any{"remotePort": float64(6022)}}, "1.2.3.4:6022"},
		{ServerProxy{Type: "udp", Conf: map[string]any{"remote_port": float64(6053)}}, "udp://1.2.3.4:6053"},
		{ServerProxy{Type: "http", Conf: map[string]any{"subdomain": "blog"}}, "https://blog.frp.example.com"},
		{ServerProxy{Type: "http", Conf: map[string]any{"customDomains": []any{"app.me.com"}}}, "http://app.me.com:8080"},
		{ServerProxy{Type: "https", Conf: map[string]any{"customDomains": []any{"s.me.com"}}}, "https://s.me.com"},
	}
	for _, c := range cases {
		got := proxyAccess(srv, info, &c.p)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%+v: %v, want %s", c.p, got, c.want)
		}
	}
	// An adopted frps serves subdomains on its own vhost port (no Caddy).
	adopted := &FrpServer{Addr: "1.2.3.4"}
	if got := proxyAccess(adopted, &ServerInfo{VhostHTTPPort: 80, SubdomainHost: "old.me.com"}, &ServerProxy{Type: "http", Conf: map[string]any{"subdomain": "x"}}); len(got) != 1 || got[0] != "http://x.old.me.com" {
		t.Errorf("adopted: %v", got)
	}
}

func TestP2PTunnelAndVisitor(t *testing.T) {
	st := openStore(t)
	srv, home := seed(t, st)
	mac := &FrpClient{ServerID: srv.ID, HostID: "mac", Name: "mac", AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-12345678"}
	if err := st.UpsertFrpClient(mac); err != nil {
		t.Fatal(err)
	}
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())

	// Two P2P tunnels need no remote port and never collide with each other.
	ssh := &FrpProxy{ClientID: home.ID, Name: "ssh-p2p", Type: "xtcp", LocalPort: 22, Enabled: true}
	rdp := &FrpProxy{ClientID: home.ID, Name: "rdp-p2p", Type: "stcp", LocalPort: 3389, Enabled: true}
	for _, p := range []*FrpProxy{ssh, rdp} {
		if err := m.validateProxy(p, srv); err != nil {
			t.Fatal(err)
		}
		if p.SecretKey == "" {
			t.Fatal("secret key not generated")
		}
		if err := st.SaveFrpProxy(p); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := st.GetFrpProxy(ssh.ID); got.SecretKey != ssh.SecretKey {
		t.Fatal("secret key not stored")
	}

	v := &FrpProxy{ClientID: mac.ID, Name: "home-ssh", Type: "visitor", TargetID: ssh.ID, BindPort: 6000, Enabled: true}
	if err := m.validateVisitor(v, srv); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFrpProxy(v); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]*FrpProxy{
		"same client": {ClientID: home.ID, Name: "x", Type: "visitor", TargetID: ssh.ID, BindPort: 6001, Enabled: true},
		"not p2p":     {ClientID: mac.ID, Name: "x", Type: "visitor", TargetID: "nope", BindPort: 6001, Enabled: true},
		"port taken":  {ClientID: mac.ID, Name: "x", Type: "visitor", TargetID: rdp.ID, BindPort: 6000, Enabled: true},
	} {
		if err := m.validateProxy(bad, srv); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	proxies, _ := st.ListFrpProxies(mac.ID)
	opts := frpkit.ClientFromRecords(srv, mac, proxies, frpkit.StoreLookup(st))
	cfg := opts.RenderConfig()
	for _, want := range []string{"[[visitors]]", `type = "xtcp"`, `serverUser = "local"`, `serverName = "ssh-p2p"`, `secretKey = "` + ssh.SecretKey + `"`, "bindPort = 6000"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("visitor config lacks %q:\n%s", want, cfg)
		}
	}
	hp, _ := st.ListFrpProxies(home.ID)
	ho := frpkit.ClientFromRecords(srv, home, hp, frpkit.StoreLookup(st))
	hcfg := ho.RenderConfig()
	if !strings.Contains(hcfg, `allowUsers = ["*"]`) || strings.Contains(hcfg, "remotePort") {
		t.Errorf("provider config:\n%s", hcfg)
	}
	m2 := map[string]any{}
	if _, err := toml.Decode(cfg, &m2); err != nil {
		t.Fatalf("invalid toml: %v", err)
	}

	// A disabled target drops the visitor from the config; deleting it removes the visitor.
	ssh.Enabled = false
	_ = st.SaveFrpProxy(ssh)
	if o := frpkit.ClientFromRecords(srv, mac, proxies, frpkit.StoreLookup(st)); len(o.Visitors) != 0 {
		t.Fatal("visitor of a disabled tunnel rendered")
	}
	_ = m.refreshVisitors(context.Background(), ssh.ID, true)
	if left, _ := st.ListFrpVisitorsOf(ssh.ID); len(left) != 0 {
		t.Fatal("visitor not removed with its target")
	}
}

func TestHandleClientConfigMasksSafely(t *testing.T) {
	st := openStore(t)
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	r := chi.NewRouter()
	m.Mount(r)

	fetchCfg := func(clientID string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/frp/clients/"+clientID+"/config", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Config string `json:"config"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Config
	}

	// Case 1: server has empty Token (e.g. external / adopted without token / unreadable secret).
	srvEmpty := &FrpServer{HostID: NewExternalFrpHostID(), Addr: "1.2.3.4", BindPort: 7000, Token: ""}
	if err := st.UpsertFrpServer(srvEmpty); err != nil {
		t.Fatal(err)
	}
	cliEmpty := &FrpClient{ServerID: srvEmpty.ID, Name: "local", AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-12345678"}
	if err := st.UpsertFrpClient(cliEmpty); err != nil {
		t.Fatal(err)
	}
	cfg := fetchCfg(cliEmpty.ID)
	if strings.Contains(cfg, "********#********") {
		t.Fatalf("empty token garbled config:\n%s", cfg)
	}
	if strings.Contains(cfg, "adm-12345678") {
		t.Fatalf("admin pass leaked:\n%s", cfg)
	}
	parsed := map[string]any{}
	if _, err := toml.Decode(cfg, &parsed); err != nil {
		t.Fatalf("masked config is not valid TOML: %v\n%s", err, cfg)
	}
	if !strings.Contains(cfg, `serverAddr = "1.2.3.4"`) || !strings.Contains(cfg, `webServer.password = "********"`) {
		t.Fatalf("unexpected masked config:\n%s", cfg)
	}

	// Case 2: short token must not corrupt IP addresses or ports, and P2P secretKey must be masked.
	srvShort := &FrpServer{HostID: NewExternalFrpHostID(), Addr: "123.1.2.3", BindPort: 7000, Token: "123"}
	if err := st.UpsertFrpServer(srvShort); err != nil {
		t.Fatal(err)
	}
	cliShort := &FrpClient{ServerID: srvShort.ID, HostID: "h2", Name: "node", AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-87654321"}
	if err := st.UpsertFrpClient(cliShort); err != nil {
		t.Fatal(err)
	}
	p2p := &FrpProxy{ClientID: cliShort.ID, Name: "ssh-p2p", Type: "stcp", LocalIP: "127.0.0.1", LocalPort: 22, SecretKey: "p2p-secret-key", Enabled: true}
	if err := st.SaveFrpProxy(p2p); err != nil {
		t.Fatal(err)
	}
	cfg2 := fetchCfg(cliShort.ID)
	if !strings.Contains(cfg2, `serverAddr = "123.1.2.3"`) || !strings.Contains(cfg2, `auth.token = "********"`) {
		t.Fatalf("short token corrupted config:\n%s", cfg2)
	}
	if strings.Contains(cfg2, "p2p-secret-key") || strings.Contains(cfg2, "adm-87654321") {
		t.Fatalf("secrets leaked:\n%s", cfg2)
	}
	parsed2 := map[string]any{}
	if _, err := toml.Decode(cfg2, &parsed2); err != nil {
		t.Fatalf("short-token masked config is not valid TOML: %v\n%s", err, cfg2)
	}
}

func TestUpdateOrphanedServerToken(t *testing.T) {
	st := openStore(t)
	// A non-external server whose host record does not exist on this machine.
	srv := &FrpServer{HostID: "missing-host-id", Addr: "1.2.3.4", BindPort: 7000, Token: ""}
	if err := st.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{state: localsvc.StateStopped}, t.TempDir())
	r := chi.NewRouter()
	m.Mount(r)

	body := bytes.NewBufferString(`{"addr":"1.2.3.4","bind_port":7001,"token":"recovered-token-123"}`)
	req := httptest.NewRequest(http.MethodPut, "/frp/servers/"+srv.ID, body)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got, err := st.GetFrpServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "recovered-token-123" || got.BindPort != 7001 || !got.HasToken || got.SecretUnreadable {
		t.Fatalf("orphaned server not updated: %+v", got)
	}
}

func TestFrpServerSecretUnreadable(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	c1, err := crypto.LoadOrCreate(filepath.Join(dir, "key1"))
	if err != nil {
		t.Fatal(err)
	}
	st1, close1 := openStoreAt(t, dbPath, c1)
	srv := &FrpServer{HostID: "h1", Addr: "1.2.3.4", BindPort: 7000, Token: "orig-secret-token"}
	if err := st1.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	close1()

	// Re-open the same DB with a different master key (simulating copying DB across machines).
	c2, err := crypto.LoadOrCreate(filepath.Join(dir, "key2"))
	if err != nil {
		t.Fatal(err)
	}
	st2, close2 := openStoreAt(t, dbPath, c2)
	defer close2()

	got, err := st2.GetFrpServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HasToken || !got.SecretUnreadable || got.Token != "" {
		t.Fatalf("expected unreadable secret flag: %+v", got)
	}
}

func TestCreateExternalServer(t *testing.T) {
	st := openStore(t)
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	r := chi.NewRouter()
	m.Mount(r)

	req := httptest.NewRequest(http.MethodPost, "/frp/servers/external", bytes.NewBufferString(`{"addr":"frp.example.com","bind_port":7000,"token":"ext-token-123","subdomain_host":"*.sub.example.com"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Server FrpServer `json:"server"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Server.External || !out.Server.HasToken || out.Server.Addr != "frp.example.com" || out.Server.SubdomainHost != "sub.example.com" {
		t.Fatalf("unexpected external server: %+v", out.Server)
	}
	// Duplicate addr:port should return 409 Conflict.
	req2 := httptest.NewRequest(http.MethodPost, "/frp/servers/external", bytes.NewBufferString(`{"addr":"frp.example.com","bind_port":7000,"token":"other"}`))
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("duplicate status %d, want 409: %s", rec2.Code, rec2.Body.String())
	}
}

func TestClientSettingsFormGetPreviewAndSave(t *testing.T) {
	st := openStore(t)
	srv, c := seed(t, st)
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{state: localsvc.StateStopped}, t.TempDir())
	r := chi.NewRouter()
	m.Mount(r)

	// GET settings.
	getReq := httptest.NewRequest(http.MethodGet, "/frp/clients/"+c.ID+"/settings", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get status %d: %s", getRec.Code, getRec.Body.String())
	}

	payload := `{
		"server_id": "` + srv.ID + `",
		"name": "macbook",
		"admin_port": 7405,
		"admin_user": "ops",
		"protocol": "quic",
		"tls_enable": false,
		"tcp_mux": true,
		"pool_count": 3,
		"heartbeat_interval": 20,
		"heartbeat_timeout": 60,
		"log_level": "debug",
		"log_max_days": 5,
		"login_fail_exit": false,
		"extra": ""
	}`

	// Preview must mask secrets and produce valid TOML with form fields.
	prevReq := httptest.NewRequest(http.MethodPost, "/frp/clients/"+c.ID+"/settings/preview", bytes.NewBufferString(payload))
	prevRec := httptest.NewRecorder()
	r.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status %d: %s", prevRec.Code, prevRec.Body.String())
	}
	var prevOut struct {
		Config string `json:"config"`
	}
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prevOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`user = "macbook"`, `webServer.port = 7405`, `transport.protocol = "quic"`, `transport.tls.enable = false`, `log.level = "debug"`, `auth.token = "********"`} {
		if !strings.Contains(prevOut.Config, want) {
			t.Errorf("preview missing %q:\n%s", want, prevOut.Config)
		}
	}
	if strings.Contains(prevOut.Config, "tok-12345678") || strings.Contains(prevOut.Config, "adm-12345678") {
		t.Fatalf("preview leaked secrets:\n%s", prevOut.Config)
	}

	// Save writes frpc.toml to disk and persists options_json.
	putReq := httptest.NewRequest(http.MethodPut, "/frp/clients/"+c.ID+"/settings", bytes.NewBufferString(payload))
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("save status %d: %s", putRec.Code, putRec.Body.String())
	}
	disk, err := os.ReadFile(m.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), `transport.protocol = "quic"`) || !strings.Contains(string(disk), `auth.token = "tok-12345678"`) {
		t.Fatalf("written frpc.toml unexpected:\n%s", disk)
	}
	updated, err := st.GetFrpClient(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "macbook" || updated.AdminPort != 7405 || updated.AdminUser != "ops" || !strings.Contains(updated.Options, `"quic"`) {
		t.Fatalf("client record not updated: %+v", updated)
	}

	// Conflicting transport in extra must be rejected.
	badPayload := strings.Replace(payload, `"extra": ""`, `"extra": "transport.protocol = \"kcp\""`, 1)
	badReq := httptest.NewRequest(http.MethodPut, "/frp/clients/"+c.ID+"/settings", bytes.NewBufferString(badPayload))
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on duplicate transport, got %d: %s", badRec.Code, badRec.Body.String())
	}
}
