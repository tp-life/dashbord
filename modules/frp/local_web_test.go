package frp

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
)

func portOf(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }

func TestScanLocalWeb(t *testing.T) {
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<html><title>\n My &amp; App </title>")
	})
	plain := httptest.NewServer(page)
	defer plain.Close()
	secure := httptest.NewTLSServer(page)
	defer secure.Close()
	admin := httptest.NewServer(page)
	defer admin.Close()
	// Answers with something that is not HTTP / never answers.
	serve := func(greet string) net.Listener {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				fmt.Fprint(c, greet)
			}
		}()
		return ln
	}
	ssh, silent := serve("SSH-2.0-x\r\n"), serve("")

	in := []localListener{
		{port: portOf(plain.Listener), pid: int32(os.Getpid()), ips: []string{"127.0.0.1"}},
		{port: portOf(secure.Listener), ips: []string{"0.0.0.0"}},
		{port: portOf(admin.Listener), ips: []string{"127.0.0.1"}},
		{port: portOf(ssh), ips: []string{"127.0.0.1"}},
		{port: portOf(silent), ips: []string{"127.0.0.1"}},
	}
	start := time.Now()
	got := scanLocalWeb(context.Background(), in, map[int]bool{portOf(admin.Listener): true})
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("a silent port held the scan for %s", d)
	}
	if len(got) != 2 {
		t.Fatalf("found %+v", got)
	}
	if got[0].Scheme != "http" || got[0].Title != "My & App" || !got[0].Self || got[0].Process == "" {
		t.Errorf("plain: %+v", got[0])
	}
	if got[1].Scheme != "https" || got[1].Title != "My & App" || got[1].Self {
		t.Errorf("https: %+v", got[1])
	}
}

func TestScanLocalWebIPv6Only(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	srv := &http.Server{Handler: http.NotFoundHandler()}
	go srv.Serve(ln)
	defer srv.Close()
	got := scanLocalWeb(context.Background(), []localListener{{port: portOf(ln), ips: []string{"::1"}}}, nil)
	if len(got) != 1 || got[0].IP != "::1" || got[0].Status != 404 {
		t.Fatalf("got %+v", got)
	}
}

func TestDevServerDetection(t *testing.T) {
	for cmd, want := range map[string]bool{
		"node /x/node_modules/.bin/vite --port 3": true, "node /x/vite/bin/vite.js": true, "next dev": true,
		"node server.js": false, "/usr/bin/invite": false, "/opt/app/nextcloud": false,
	} {
		if devServerRe.MatchString(cmd) != want {
			t.Errorf("%q: want %v", cmd, want)
		}
	}
}

func TestSharedFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{"share", ".ssh"} {
		if err := os.Mkdir(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	_, c := seed(t, st)
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{}, t.TempDir())
	p := frpkit.Proxy{Plugin: frpkit.PluginStaticFile, PluginPath: "~/share"}
	if err := m.resolveSharedFolder(c.ID, &p, true); err != nil || p.PluginPath != filepath.Join(home, "share") {
		t.Fatalf("%v %s", err, p.PluginPath)
	}
	for _, bad := range []string{"~", "~/", home, filepath.Dir(home), "~/.ssh", "~/link", "~/missing"} {
		p := frpkit.Proxy{Plugin: frpkit.PluginStaticFile, PluginPath: bad}
		if err := m.resolveSharedFolder(c.ID, &p, true); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	p = frpkit.Proxy{Plugin: frpkit.PluginStaticFile, PluginPath: "~/missing"}
	if err := m.resolveSharedFolder(c.ID, &p, false); err != nil {
		t.Errorf("disabling a tunnel whose folder is gone: %v", err)
	}
}

// Options can be cleared, passwords never reach the browser, and a copy keeps the password.
func TestProxyOptionsOverHTTP(t *testing.T) {
	st := openStore(t)
	var fail atomic.Bool
	var reloads atomic.Int32
	srv := &FrpServer{HostID: "external:x", Addr: "1.2.3.4", BindPort: 7000, SubdomainHost: "frp.example.com", Token: "tok-12345678"}
	if err := st.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	c := &FrpClient{ServerID: srv.ID, Name: "local", AdminPort: adminServer(t, &fail, &reloads), AdminUser: "admin",
		AdminPass: "adm-12345678", ProxyURL: "http://me:proxy-secret@10.0.0.1:8080"}
	if err := st.UpsertFrpClient(c); err != nil {
		t.Fatal(err)
	}
	m := newTestModule(st, &fakeRunner{}, &fakeLocal{state: "running"}, t.TempDir())
	r := chi.NewRouter()
	r.Route("/api", m.Mount)
	do := func(method, path, body string) (int, string) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if s := rec.Body.String(); strings.Contains(s, "web-secret") || strings.Contains(s, "proxy-secret") {
			t.Errorf("%s %s leaks a password: %s", method, path, s)
		}
		return rec.Code, rec.Body.String()
	}
	create := func(body string) string {
		code, out := do(http.MethodPost, "/api/frp/proxies", body)
		var res struct {
			Proxy FrpProxy `json:"proxy"`
		}
		if json.Unmarshal([]byte(out), &res); code != http.StatusCreated || res.Proxy.ID == "" {
			t.Fatalf("create: %d %s", code, out)
		}
		return res.Proxy.ID
	}
	id := create(`{"client_id":"` + c.ID + `","name":"web","type":"http","local_port":3000,"subdomain":"web",
		"options_json":"{\"http_user\":\"me\",\"host_header_rewrite\":\"localhost\"}","http_pass":"web-secret"}`)
	dup := create(`{"client_id":"` + c.ID + `","name":"web2","type":"http","local_port":3000,"subdomain":"web2",
		"options_json":"{\"http_user\":\"me\"}","copy_from":"` + id + `"}`)
	if p, err := st.GetFrpProxy(dup); err != nil || p.HTTPPass != "web-secret" {
		t.Errorf("copy lost the password: %v", err)
	}
	// Two tunnels that only use custom domains have no subdomain to conflict on.
	create(`{"client_id":"` + c.ID + `","name":"a","type":"http","local_port":1,"options_json":"{\"custom_domains\":[\"a.example.com\"]}"}`)
	create(`{"client_id":"` + c.ID + `","name":"b","type":"http","local_port":1,"options_json":"{\"custom_domains\":[\"b.example.com\"]}"}`)

	for _, path := range []string{"/api/frp/overview", "/api/frp/clients/" + c.ID + "/config", "/api/frp/clients/" + c.ID + "/settings"} {
		if code, out := do(http.MethodGet, path, ""); code != http.StatusOK {
			t.Errorf("%s: %d %s", path, code, out)
		}
	}
	if code, out := do(http.MethodPut, "/api/frp/proxies/"+id, `{"name":"web","type":"http","local_port":3000,"subdomain":"web","options_json":"{}","clear_http_pass":true}`); code != http.StatusOK {
		t.Fatalf("clear: %d %s", code, out)
	}
	if p, _ := st.GetFrpProxy(id); p.Options != "" || p.HTTPPass != "" {
		t.Errorf("options not cleared: %q", p.Options)
	}

	// The masked proxy address shown by the form keeps the stored one; a changed one needs its password.
	settings := func(proxy string) (int, string) {
		b, _ := json.Marshal(map[string]any{"server_id": srv.ID, "name": "local", "admin_port": c.AdminPort, "admin_user": "admin", "proxy_url": proxy})
		return do(http.MethodPost, "/api/frp/clients/"+c.ID+"/settings/preview", string(b))
	}
	if code, out := settings("http://me:******@10.0.0.1:8080"); code != http.StatusOK || !strings.Contains(out, "10.0.0.1:8080") {
		t.Errorf("masked address: %d %s", code, out)
	}
	if code, _ := settings("http://me:******@10.0.0.2:8080"); code != http.StatusBadRequest {
		t.Errorf("masked password accepted for another address: %d", code)
	}
	if code, out := settings(""); code != http.StatusOK || strings.Contains(out, "proxyURL") {
		t.Errorf("clearing: %d %s", code, out)
	}
}
