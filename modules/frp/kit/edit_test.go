package frp

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

const adoptedTOML = `# my frps
bindPort = 7001
proxyBindAddr = "0.0.0.0"
vhostHTTPSPort = 443
auth.token = "old-secret-token"
allowPorts = [{ start = 2000, end = 3000 }, { single = 3389 }]
webServer.port = 7500
webServer.user = "admin"
webServer.password = "webpass123"

[[httpPlugins]]
name = "user-manager"
addr = "127.0.0.1:9000"
path = "/handler"
ops = ["Login"]
`

func TestOptionsFromConfigAndPatchKeepsUnknownKeys(t *testing.T) {
	o, err := OptionsFromConfig("toml", adoptedTOML)
	if err != nil {
		t.Fatal(err)
	}
	if o.BindPort != 7001 || o.Token != "old-secret-token" || o.AllowPorts != "2000-3000,3389" || o.DashboardPort != 7500 || o.DashboardPass != "webpass123" {
		t.Fatalf("options: %+v", o)
	}
	o.AllowPorts = "2000-3500, 8000"
	o.SubdomainHost = "frp.example.com"
	o.VhostHTTPPort = 8080
	o.LogLevel = "warn"
	if err := o.NormalizeAdopted(); err != nil {
		t.Fatal(err)
	}
	out, err := PatchServerConfig("toml", adoptedTOML, o)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if _, err := toml.Decode(out, &m); err != nil {
		t.Fatalf("patched config is not TOML: %v\n%s", err, out)
	}
	if strAt(m, "proxyBindAddr") != "0.0.0.0" || intAt(m, "vhostHTTPSPort") != 443 || len(tableList(m["httpPlugins"])) != 1 {
		t.Fatalf("unknown keys lost:\n%s", out)
	}
	if strAt(m, "auth", "token") != "old-secret-token" || strAt(m, "subDomainHost") != "frp.example.com" || strAt(m, "log", "level") != "warn" {
		t.Fatalf("form values missing:\n%s", out)
	}
	st, err := ParseServerConfig("toml", out)
	if err != nil || st.AllowPorts != "2000-3500,8000" || st.BindPort != 7001 || st.DashboardAddr != "127.0.0.1" {
		t.Fatalf("reparse: %+v %v", st, err)
	}
	if strings.HasPrefix(out, managedMarker) {
		t.Fatal("edited file must not look Dashbord-managed")
	}

	// Removing the API drops the whole webServer table.
	o.DashboardPort = 0
	out, _ = PatchServerConfig("toml", adoptedTOML, o)
	if strings.Contains(out, "webServer") || strings.Contains(out, "webpass123") {
		t.Fatalf("webServer kept:\n%s", out)
	}
}

func TestPatchYAMLAndJSON(t *testing.T) {
	yml := "bindPort: 7000\nauth:\n  token: abc\ncustomThing: 3\n"
	o, err := OptionsFromConfig("yaml", yml)
	if err != nil {
		t.Fatal(err)
	}
	o.BindPort = 7100
	if err := o.NormalizeAdopted(); err != nil {
		t.Fatal(err)
	}
	out, err := PatchServerConfig("yaml", yml, o)
	if err != nil || !strings.Contains(out, "customThing: 3") || !strings.Contains(out, "bindPort: 7100") {
		t.Fatalf("yaml: %v\n%s", err, out)
	}
	js := `{"bindPort": 7000, "auth": {"token": "abc"}, "x": {"y": true}}`
	o, _ = OptionsFromConfig("json", js)
	o.TLSForce = true
	_ = o.NormalizeAdopted()
	out, err = PatchServerConfig("json", js, o)
	if err != nil || !strings.Contains(out, `"y": true`) || !strings.Contains(out, `"force": true`) {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if _, err := OptionsFromConfig("ini", "[common]\n"); err == nil {
		t.Fatal("ini must not be form-editable")
	}
}

func TestNormalizeAdopted(t *testing.T) {
	o := ServerOptions{BindPort: 7000, VhostHTTPPort: 7000}
	if err := o.NormalizeAdopted(); err == nil {
		t.Fatal("duplicate ports accepted")
	}
	o = ServerOptions{BindPort: 7000, DashboardPort: 7500, DashboardPass: `a"b`}
	if err := o.NormalizeAdopted(); err == nil {
		t.Fatal("quote in api password accepted")
	}
	o = ServerOptions{BindPort: 7000, Token: "short"} // existing tokens may be anything
	if err := o.NormalizeAdopted(); err != nil {
		t.Fatal(err)
	}
}

func TestAdoptedApplyScript(t *testing.T) {
	d := ParseDetection("frps", "__UNIT__=frps.service|active|enabled|/etc/systemd/system/frps.service|no|{ path=/usr/bin/frps ; argv[]=/usr/bin/frps -c /etc/frp/frps.toml ; }\n__FILE__=/etc/frp/frps.toml|no\n")
	if d.HostBinary() != "/usr/bin/frps" {
		t.Fatalf("binary: %q", d.HostBinary())
	}
	s, err := RenderAdoptedApplyScript(d, "bindPort = 7000\n", ReadyCheck{APIHost: "127.0.0.1", APIPort: 7500, User: "admin", Pass: "pw", BindPort: 7000})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"systemctl restart 'frps.service'", `"$BIN" verify -c "$VER"`, `cat "$NEW" > "$CFG"`, "restore", "/api/serverinfo"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	if out, err := exec.Command("bash", "-n", "-c", s).CombinedOutput(); err != nil {
		t.Fatalf("syntax: %v %s", err, out)
	}

	// Docker on a bridge network: ports are not reachable from the host, only liveness is checked.
	dd := ParseDetection("frps", "__DOCKER__=frps|snowdreamtech/frps|running|bridge|/srv/frps.toml:/etc/frp/frps.toml,|-c /etc/frp/frps.toml\n")
	s, err = RenderAdoptedApplyScript(dd, "bindPort = 7000\n", ReadyCheck{APIHost: "127.0.0.1", APIPort: 7500, User: "a", Pass: "b", BindPort: 7000})
	if err != nil || strings.Contains(s, "/api/serverinfo") || strings.Contains(s, "ss -ltnH") || !strings.Contains(s, "docker restart 'frps'") {
		t.Fatalf("docker script: %v\n%s", err, s)
	}
	if out, err := exec.Command("bash", "-n", "-c", s).CombinedOutput(); err != nil {
		t.Fatalf("syntax: %v %s", err, out)
	}

	pd := ParseDetection("frps", "__PROC__=12|/usr/bin/frps|/usr/bin/frps -c /root/frps.toml\n")
	if _, err := RenderAdoptedApplyScript(pd, "x", ReadyCheck{}); err == nil {
		t.Fatal("bare process must not be restartable")
	}
}

func TestPortRanges(t *testing.T) {
	rs, err := ParsePortRanges(" 9000-9100 , 6000 ,")
	if err != nil || rs.String() != "6000,9000-9100" || !rs.Allows(9050) || rs.Allows(6001) || !(PortRanges{}).Allows(1) {
		t.Fatalf("%v %v", rs, err)
	}
	if _, err := ParsePortRanges("1-2-3"); err == nil {
		t.Fatal("bad range accepted")
	}
	o := ServerOptions{AllowPorts: "6000,7000-7100", Version: "latest"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(o.RenderConfig(), "allowPorts = [{ single = 6000 }, { start = 7000, end = 7100 }]") {
		t.Fatal(o.RenderConfig())
	}
}
