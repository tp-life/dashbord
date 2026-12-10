package frp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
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
		{BindPort: 8080, SubdomainHost: "frp.example.com"},
		{Token: "line\nbreak"},
		{Token: strings.Repeat("x", 300)},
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
	plain := ServerOptions{Token: "tok-12345678", Version: "latest"}
	if err := plain.Normalize(); err != nil || strings.Contains(plain.RenderConfig(), "vhostHTTPPort") {
		t.Error("vhost port must only be opened for a subdomain host or when asked for")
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
		"server":        srv.RenderServerInstallScript(),
		"client":        cli.RenderClientInstallScript("latest", false, false),
		"apply":         cli.RenderClientApplyScript(false),
		"client-mac":    cli.RenderClientInstallScript("latest", true, true),
		"apply-mac":     cli.RenderClientApplyScript(true),
		"uninstall-mac": RenderUninstallScript("frpc", true),
		"detect":        DetectScript("frpc"),
		"caddy":         RenderCaddyApplyScript(RenderCaddySite("frp.example.com", []string{"x"}, 8080)),
		"uninstall":     RenderUninstallScript("frps", false),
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

func TestUnusualTokensRoundTrip(t *testing.T) {
	for _, tok := range []string{"abc", `a"b\c #x`, "令牌-ünï", "$(reboot)'"} {
		o := ServerOptions{Token: tok, Version: "latest"}
		if err := o.Normalize(); err != nil {
			t.Fatalf("%q rejected: %v", tok, err)
		}
		st, err := ParseServerConfig("toml", o.RenderConfig())
		if err != nil || st.Token != tok {
			t.Fatalf("server %q: %v %q", tok, err, st.Token)
		}
		c := ClientOptions{ServerAddr: "1.2.3.4", Token: tok}
		if err := c.Normalize(); err != nil {
			t.Fatal(err)
		}
		ic, err := ParseClientConfig("toml", c.RenderConfig(), "")
		if err != nil || ic.Token != tok {
			t.Fatalf("client %q: %v", tok, err)
		}
	}
}

func TestCarryOverServerConfig(t *testing.T) {
	old := `bindPort = 7000
vhostHTTPPort = 80
vhostHTTPSPort = 443
subDomainHost = "old.example.com"
proxyBindAddr = "0.0.0.0"
maxPortsPerClient = 5
auth.token = "abc"
log.to = "/var/log/frps.log"
webServer.addr = "0.0.0.0"
webServer.port = 7500
transport.tls.force = true

[[httpPlugins]]
name = "m"
addr = "127.0.0.1:9000"
path = "/h"
ops = ["Login"]
`
	// Without Caddy: the vhost / subdomain settings stay as they were.
	co, err := CarryOverServerConfig("toml", old, false)
	if err != nil {
		t.Fatal(err)
	}
	o := ServerOptions{BindPort: co.Options.BindPort, Token: co.Options.Token, Version: "latest", Inherited: co.Inherited}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	st, err := ParseServerConfig("toml", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, cfg)
	}
	if st.VhostHTTPPort != 80 || st.SubdomainHost != "old.example.com" || st.DashboardAddr != "127.0.0.1" || st.Token != "abc" {
		t.Fatalf("%+v\n%s", st, cfg)
	}
	for _, want := range []string{"vhostHTTPSPort = 443", "maxPortsPerClient = 5", "[[httpPlugins]]", "proxyBindAddr", "force = true"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("lost %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "/var/log/frps.log") || len(co.Notes) != 2 {
		t.Fatalf("notes %v\n%s", co.Notes, cfg)
	}
	// With Caddy: Dashbord owns the vhost settings and 443.
	co, _ = CarryOverServerConfig("toml", old, true)
	o = ServerOptions{Token: "abc", SubdomainHost: "frp.example.com", Version: "latest", Inherited: co.Inherited}
	_ = o.Normalize()
	st, err = ParseServerConfig("toml", o.RenderConfig())
	if err != nil || st.VhostHTTPPort != 8080 || st.SubdomainHost != "frp.example.com" || strings.Contains(o.RenderConfig(), "vhostHTTPSPort") {
		t.Fatalf("%v %+v\n%s", err, st, o.RenderConfig())
	}
	// JSON numbers stay integers.
	co, err = CarryOverServerConfig("json", `{"bindPort":7000,"vhostHTTPSPort":8443}`, false)
	if err != nil || !strings.Contains(co.Inherited, "vhostHTTPSPort = 8443") {
		t.Fatalf("%v %q", err, co.Inherited)
	}
}

func TestInheritedMergeFormWins(t *testing.T) {
	inh := "maxPortsPerClient = 5\nproxyBindAddr = \"0.0.0.0\"\n[transport]\nheartbeatTimeout = 90\n[transport.tls]\nforce = false\n"
	tcp := false
	o := ServerOptions{Token: "tok-12345678", Version: "latest", MaxPortsPerClient: 9, TLSForce: true, TCPMux: &tcp, Inherited: inh}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	if !strings.HasPrefix(cfg, managedMarker) {
		t.Fatalf("marker lost:\n%s", cfg)
	}
	m := map[string]any{}
	if _, err := toml.Decode(cfg, &m); err != nil {
		t.Fatalf("%v\n%s", err, cfg)
	}
	if intAt(m, "maxPortsPerClient") != 9 || intAt(m, "transport", "heartbeatTimeout") != 90 || strAt(m, "proxyBindAddr") != "0.0.0.0" {
		t.Fatalf("merge:\n%s", cfg)
	}
	if v, _ := boolAt(m, "transport", "tls", "force"); !v {
		t.Fatalf("form must win:\n%s", cfg)
	}
	if bad := (ServerOptions{Token: "tok-12345678", Version: "latest", Inherited: "x = = 1"}); bad.Normalize() == nil {
		t.Fatal("invalid inherited accepted")
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"ssh", "web-1", "a_b"} {
		if err := CheckName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for in, want := range map[string]string{"": "请填写", "我的": "不能有中文", "a b": "不能有中文", "-x": "开头"} {
		if err := CheckName(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestCaddyApplyReloadsManualCaddy(t *testing.T) {
	s := RenderCaddyApplyScript(RenderCaddySite("frp.example.com", []string{"web"}, 8082))
	for _, want := range []string{
		"__dashbord_detect_caddy",
		`caddy validate --config "$CADDY_CONFIG" --adapter caddyfile`,
		`caddy reload --config "$CADDY_CONFIG" --adapter caddyfile`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected frp caddy script to contain %q", want)
		}
	}
}

// A Dashbord-generated config imported by another Dashbord renders back to the same settings.
func TestImportManagedConfigRoundTrip(t *testing.T) {
	mux := false
	src := ServerOptions{
		BindPort: 7010, Token: "tok", SubdomainHost: "frp.example.com", VhostHTTPPort: 8082, AllowPorts: "6000-7000",
		DashboardPort: 7500, DashboardUser: "admin", DashboardPass: "pw", LogLevel: "warn", LogMaxDays: 3,
		MaxPortsPerClient: 5, TCPMux: &mux, Custom: "vhostHTTPSPort = 8443",
	}
	content := src.RenderConfig()
	o, err := OptionsFromConfig("toml", content)
	if err != nil {
		t.Fatal(err)
	}
	co, err := CarryOverServerConfig("toml", content, o.SubdomainHost != "")
	if err != nil {
		t.Fatal(err)
	}
	form := *co.Options
	form.Inherited = co.Inherited
	want, _ := decodeTree("toml", content)
	got, _ := decodeTree("toml", form.RenderConfig())
	if fmt.Sprint(want) != fmt.Sprint(got) {
		t.Fatalf("round trip changed the config:\nwant %v\ngot  %v", want, got)
	}
}

func TestClientOptionsFormSettingsRenderAndValidate(t *testing.T) {
	tlsOff := false
	muxOn := true
	exitTrue := true
	o := ClientOptions{
		ServerAddr: "frp.example.com", ServerPort: 7000, Token: "tok-12345678", User: "mac",
		AdminPort: 7400, AdminUser: "admin", AdminPass: "adm-12345678",
		Protocol: "kcp", TLSEnable: &tlsOff, TCPMux: &muxOn, PoolCount: 4,
		HeartbeatInterval: 30, HeartbeatTimeout: 90, LogLevel: "debug", LogMaxDays: 7, LoginFailExit: &exitTrue,
	}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	for _, want := range []string{
		`loginFailExit = true`,
		`log.level = "debug"`,
		`log.maxDays = 7`,
		`transport.protocol = "kcp"`,
		`transport.tls.enable = false`,
		`transport.tcpMux = true`,
		`transport.poolCount = 4`,
		`transport.heartbeatInterval = 30`,
		`transport.heartbeatTimeout = 90`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("frpc.toml missing %q:\n%s", want, cfg)
		}
	}
	if _, err := decodeTree("toml", cfg); err != nil {
		t.Fatalf("rendered frpc.toml invalid TOML: %v\n%s", err, cfg)
	}
	// SavedJSON round-trip.
	saved := ParseClientSavedSettings(o.SavedJSON())
	if saved.Protocol != "kcp" || saved.PoolCount != 4 || saved.TLSEnable == nil || *saved.TLSEnable || saved.LoginFailExit == nil || !*saved.LoginFailExit {
		t.Fatalf("saved settings round-trip: %+v", saved)
	}
	// Duplicate transport table in extra must be rejected when form sets transport fields.
	if err := ValidateClientExtraForOptions(`transport.protocol = "quic"`, &o); err == nil {
		t.Fatal("duplicate transport in extra should be rejected")
	}
	// Heartbeat timeout must exceed interval.
	bad := o
	bad.HeartbeatTimeout = 20
	if err := bad.Normalize(); err == nil {
		t.Fatal("heartbeatTimeout <= heartbeatInterval should fail")
	}
	// Restart script must be valid bash.
	bashSyntax(t, o.RenderClientRestartScript(false))
	bashSyntax(t, o.RenderClientRestartScript(true))
}

func TestDetectLaunchd(t *testing.T) {
	out := "__PROC__=812|/opt/homebrew/opt/frpc/bin/frpc|/opt/homebrew/opt/frpc/bin/frpc -c /opt/homebrew/etc/frp/frpc.toml\n" +
		"__UNIT__=launchd:gui/501/homebrew.mxcl.frpc|active||/Users/me/Library/LaunchAgents/homebrew.mxcl.frpc.plist|no|    /opt/homebrew/opt/frpc/bin/frpc     -c     /opt/homebrew/etc/frp/frpc.toml \n" +
		"__FILE__=/opt/homebrew/etc/frp/frpc.toml|no\n"
	d := ParseDetection("frpc", out)
	if !d.Foreign || d.Service != "launchd:gui/501/homebrew.mxcl.frpc" || d.ConfigPath != "/opt/homebrew/etc/frp/frpc.toml" {
		t.Fatalf("%+v", d)
	}
	stop := RenderStopScript(d)
	if !strings.Contains(stop, "launchctl bootout 'gui/501/homebrew.mxcl.frpc'") || !strings.Contains(stop, "launchctl disable 'gui/501/homebrew.mxcl.frpc'") {
		t.Fatal(stop)
	}
	if strings.Contains(stop, "systemctl disable --now") {
		t.Fatal("launchd job stopped through systemctl")
	}
}

func TestDarwinClientScripts(t *testing.T) {
	cli := ClientOptions{ServerAddr: "1.2.3.4", Token: "t"}
	if err := cli.Normalize(); err != nil {
		t.Fatal(err)
	}
	sc := cli.RenderClientInstallScript("0.61.0", false, true)
	for _, want := range []string{"frp_${WANT}_darwin_${ARCH}", "base64 --decode", LaunchdPlist("frpc"), "launchctl kickstart -k system/com.dashbord.frpc", "shasum -a 256"} {
		if !strings.Contains(sc, want) {
			t.Errorf("install script lacks %q", want)
		}
	}
	if strings.Contains(sc, "systemctl") || strings.Contains(sc, "journalctl") {
		t.Error("macOS install script uses systemd")
	}
	if s, _ := ClientControlScript("stop", true); !strings.Contains(s, "launchctl bootout system/com.dashbord.frpc") {
		t.Error(s)
	}
}

func TestINIInlineComment(t *testing.T) {
	st, err := ParseServerConfig("ini", "[common]\nbind_port = 7010 # port\ntoken = 12345678  # 这个token之后在客户端会用到\ndashboard_pwd = \"a#b\" ; quoted\n dashboard_port = 7500\n")
	if err != nil {
		t.Fatal(err)
	}
	if st.Token != "12345678" || st.BindPort != 7010 || st.DashboardPass != "a#b" {
		t.Fatalf("%+v", st)
	}
}
