package frp

import (
	"context"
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

	"dashbord/internal/cmdkit"
	"dashbord/internal/crypto"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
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

func seed(t *testing.T, st *store.Store) (*store.FrpServer, *store.FrpClient) {
	t.Helper()
	srv := &store.FrpServer{HostID: "h1", Addr: "1.2.3.4", BindPort: 7000, SubdomainHost: "frp.example.com", VhostHTTPPort: 8080,
		AllowPorts: "6000-7000", DashboardPort: 7500, DashboardUser: "admin", Token: "tok-12345678", DashboardPass: "pass-12345678"}
	if err := st.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	c := &store.FrpClient{ServerID: srv.ID, Name: "local", AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-12345678"}
	if err := st.UpsertFrpClient(c); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func TestStoreKeepsIDsAndSecrets(t *testing.T) {
	st := openStore(t)
	srv, c := seed(t, st)
	again := &store.FrpServer{HostID: "h1", Addr: "5.6.7.8", BindPort: 7001, Token: "new-12345678", DashboardPass: "x-12345678"}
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
	m := New(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	ssh := &store.FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalPort: 22, RemotePort: 6022, Enabled: true}
	web := &store.FrpProxy{ClientID: c.ID, Name: "web", Type: "http", LocalPort: 3000, Subdomain: "demo", Enabled: true}
	for _, p := range []*store.FrpProxy{ssh, web} {
		if err := m.validateProxy(p, srv); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveFrpProxy(p); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]*store.FrpProxy{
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
	if err := m.validateProxy(&store.FrpProxy{ClientID: c.ID, Name: "u", Type: "udp", LocalPort: 53, RemotePort: 6022, Enabled: true}, srv); err != nil {
		t.Errorf("udp on tcp port: %v", err)
	}
	if err := m.validateProxy(ssh, srv); err != nil {
		t.Errorf("self: %v", err)
	}
	// Disabled tunnels do not reserve anything.
	if err := m.validateProxy(&store.FrpProxy{ClientID: c.ID, Name: "d", Type: "tcp", LocalPort: 1, RemotePort: 6022}, srv); err != nil {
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
	m := New(st, &fakeRunner{}, local, t.TempDir())
	ctx := context.Background()

	p := &store.FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022, Enabled: true}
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
	p := &store.FrpProxy{ClientID: c.ID, Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022, Enabled: true}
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
