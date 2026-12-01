package frp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerNormalize(t *testing.T) {
	o := ServerOptions{SubdomainHost: " *.FRP.Example.com. ", AllowPorts: "6000 - 7000"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	if o.BindPort != 7000 || o.VhostHTTPPort != 8080 || o.DashboardPort != 7500 || o.Version != "latest" {
		t.Fatalf("defaults: %+v", o)
	}
	if o.SubdomainHost != "frp.example.com" || o.AllowPorts != "6000-7000" || len(o.Token) != 32 || o.DashboardPass == "" {
		t.Fatalf("normalized: %+v", o)
	}
	bad := []ServerOptions{
		{BindPort: 70000},
		{BindPort: 8080},
		{Token: "short"},
		{Token: `abc"def;rm -rf /`},
		{SubdomainHost: "frp.example.com; id"},
		{AllowPorts: "7000-6000"},
		{Version: "0.51.3"},
		{Version: "1.0; id"},
		{DashboardUser: "a b"},
	}
	for i, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Errorf("case %d: expected error for %+v", i, b)
		}
	}
}

func TestServerConfig(t *testing.T) {
	o := ServerOptions{Token: "tok-12345678", SubdomainHost: "frp.example.com", AllowPorts: "6000-6100"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	for _, want := range []string{
		`bindPort = 7000`, `auth.token = "tok-12345678"`, `vhostHTTPPort = 8080`,
		`subDomainHost = "frp.example.com"`, `allowPorts = [{ start = 6000, end = 6100 }]`,
		`webServer.addr = "127.0.0.1"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("frps.toml missing %q:\n%s", want, cfg)
		}
	}
	o.SubdomainHost = ""
	if strings.Contains(o.RenderConfig(), "vhostHTTPPort") {
		t.Error("vhost port must only be set with a subdomain host")
	}
}

func TestProxyNormalize(t *testing.T) {
	allow := PortRanges{{6000, 7000}}
	ok := []Proxy{
		{Name: "ssh", Type: "TCP", LocalPort: 22, RemotePort: 6022},
		{Name: "dns", Type: "udp", LocalIP: "192.168.1.2", LocalPort: 53, RemotePort: 6053},
		{Name: "web", Type: "http", LocalPort: 3000, Subdomain: "Demo", RemotePort: 99},
	}
	for i := range ok {
		if err := ok[i].Normalize("frp.example.com", allow); err != nil {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if ok[0].Type != "tcp" || ok[0].LocalIP != "127.0.0.1" || ok[2].Subdomain != "demo" || ok[2].RemotePort != 0 {
		t.Fatalf("normalized: %+v", ok)
	}
	bad := []struct {
		p    Proxy
		host string
	}{
		{Proxy{Name: "a b", Type: "tcp", LocalPort: 22, RemotePort: 6000}, ""},
		{Proxy{Name: "x", Type: "stcp", LocalPort: 22}, ""},
		{Proxy{Name: "x", Type: "tcp", LocalPort: 22, RemotePort: 8000}, ""},
		{Proxy{Name: "x", Type: "tcp", LocalPort: 0, RemotePort: 6000}, ""},
		{Proxy{Name: "x", Type: "http", LocalPort: 80, Subdomain: "demo"}, ""},
		{Proxy{Name: "x", Type: "http", LocalPort: 80, Subdomain: "de.mo"}, "frp.example.com"},
		{Proxy{Name: "x", Type: "tcp", LocalIP: "1.2.3.4\"", LocalPort: 22, RemotePort: 6000}, ""},
	}
	for i, b := range bad {
		if err := b.p.Normalize(b.host, allow); err == nil {
			t.Errorf("bad case %d accepted: %+v", i, b.p)
		}
	}
}

func TestClientConfig(t *testing.T) {
	o := ClientOptions{ServerAddr: "VPS.example.com", Token: "tok-12345678", User: "laptop", Proxies: []Proxy{
		{Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022},
		{Name: "web", Type: "http", LocalIP: "127.0.0.1", LocalPort: 3000, Subdomain: "demo"},
	}}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	for _, want := range []string{
		`serverAddr = "vps.example.com"`, `serverPort = 7000`, `user = "laptop"`, `webServer.port = 7400`,
		"[[proxies]]\nname = \"ssh\"\ntype = \"tcp\"\nlocalIP = \"127.0.0.1\"\nlocalPort = 22\nremotePort = 6022",
		`subdomain = "demo"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("frpc.toml missing %q:\n%s", want, cfg)
		}
	}
	if ServerProxyName("laptop", "ssh") != "laptop.ssh" || ServerProxyName("", "ssh") != "ssh" {
		t.Error("server proxy name")
	}
}

func TestCaddySite(t *testing.T) {
	site := RenderCaddySite("frp.example.com", []string{"a", "b"}, 8080)
	if !strings.Contains(site, "a.frp.example.com, b.frp.example.com {\n\treverse_proxy 127.0.0.1:8080\n}") {
		t.Fatal(site)
	}
	if strings.Contains(RenderCaddySite("frp.example.com", nil, 8080), "{") {
		t.Fatal("empty site must not declare a block")
	}
}

func TestScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	srv := ServerOptions{SubdomainHost: "frp.example.com", AllowPorts: "6000-7000", OpenFirewall: true}
	if err := srv.Normalize(); err != nil {
		t.Fatal(err)
	}
	cli := ClientOptions{ServerAddr: "1.2.3.4", Token: srv.Token, Proxies: []Proxy{{Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022}}}
	if err := cli.Normalize(); err != nil {
		t.Fatal(err)
	}
	scripts := map[string]string{
		"server":    srv.RenderServerInstallScript(),
		"client":    cli.RenderClientInstallScript("latest", false),
		"apply":     cli.RenderClientApplyScript(),
		"caddy":     RenderCaddyApplyScript(RenderCaddySite("frp.example.com", []string{"x"}, 8080)),
		"uninstall": RenderUninstallScript("frps"),
	}
	dir := t.TempDir()
	for name, sc := range scripts {
		p := filepath.Join(dir, name+".sh")
		if err := os.WriteFile(p, []byte(sc), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
			t.Errorf("%s script syntax: %v\n%s", name, err, out)
		}
	}
	if !strings.Contains(scripts["server"], "ufw allow 6000:7000/udp") || !strings.Contains(scripts["server"], "ufw allow 443/tcp") {
		t.Error("server firewall ports")
	}
}
