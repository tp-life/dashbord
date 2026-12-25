package frp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigArg(t *testing.T) {
	cases := map[string]string{
		"/usr/bin/frps -c /etc/frp/frps.ini":                                "/etc/frp/frps.ini",
		"frps --config=/opt/frp/frps.toml":                                  "/opt/frp/frps.toml",
		"frps -c=/x.toml":                                                   "/x.toml",
		"{ path=/usr/bin/frps ; argv[]=/usr/bin/frps -c /etc/frps.toml ; }": "/etc/frps.toml",
		"frps": "",
	}
	for in, want := range cases {
		if got := ConfigArg(in); got != want {
			t.Errorf("ConfigArg(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDetectionForeignSystemd(t *testing.T) {
	out := strings.Join([]string{
		"__PROC__=1234|/usr/bin/frps|/usr/bin/frps -c /etc/frp/frps.ini ",
		"__UNIT__=frps.service|active|enabled|/etc/systemd/system/frps.service|no|{ path=/usr/bin/frps ; argv[]=/usr/bin/frps -c /etc/frp/frps.ini ; }",
		"__FILE__=/etc/frp/frps.ini|no",
		"__BIN__=/usr/bin/frps|0.51.3",
	}, "\n")
	d := ParseDetection("frps", out)
	if !d.Foreign || d.Managed || !d.Running {
		t.Fatalf("flags: %+v", d)
	}
	if d.Service != "systemd:frps.service" || d.ConfigPath != "/etc/frp/frps.ini" || d.Version != "0.51.3" {
		t.Fatalf("derived: service=%q cfg=%q ver=%q", d.Service, d.ConfigPath, d.Version)
	}
	if !strings.Contains(d.Summary, "服务名与 Dashbord") {
		t.Errorf("summary should warn about unit name clash: %s", d.Summary)
	}
}

func TestParseDetectionManagedOnly(t *testing.T) {
	out := "__PROC__=9|/usr/local/bin/frps|/usr/local/bin/frps -c /etc/frp/frps.toml\n" +
		"__UNIT__=frps.service|active|enabled|/etc/systemd/system/frps.service|yes|x\n" +
		"__FILE__=/etc/frp/frps.toml|yes\n"
	d := ParseDetection("frps", out)
	if d.Foreign || !d.Managed {
		t.Fatalf("expected managed only: %+v", d)
	}
}

func TestParseDetectionDocker(t *testing.T) {
	out := "__DOCKER__=frps|snowdreamtech/frps|running|host|/srv/frp/frps.toml:/etc/frp/frps.toml,|-c /etc/frp/frps.toml\n"
	d := ParseDetection("frps", out)
	if d.Service != "docker:frps" || d.ConfigPath != "/srv/frp/frps.toml" {
		t.Fatalf("docker: %+v", d)
	}
	d = ParseDetection("frps", "__DOCKER__=f|img|running|bridge|/data/frp:/etc/frp,|\n")
	if d.ConfigPath != "" {
		// directory mount and no -c: unknown
		t.Fatalf("expected unknown config, got %q", d.ConfigPath)
	}
	d = ParseDetection("frps", "__DOCKER__=f|img|running|bridge|/data/frp:/etc/frp,|-c /etc/frp/frps.ini\n")
	if d.ConfigPath != "/data/frp/frps.ini" {
		t.Fatalf("dir mount mapping: %q", d.ConfigPath)
	}
}

func TestParseServerConfigFormats(t *testing.T) {
	toml := `bindPort = 7001
auth.token = "abc"
subDomainHost = "frp.example.com"
vhostHTTPPort = 8081
allowPorts = [{ start = 20000, end = 30000 }]
[webServer]
addr = "0.0.0.0"
port = 7500
user = "admin"
password = "pw"
`
	st, err := ParseServerConfig("toml", toml)
	if err != nil {
		t.Fatal(err)
	}
	if st.BindPort != 7001 || st.Token != "abc" || st.AllowPorts != "20000-30000" || st.DashboardPort != 7500 || st.DashboardAddr != "0.0.0.0" || st.DashboardPass != "pw" {
		t.Fatalf("toml: %+v", st)
	}
	ini := "[common]\nbind_port = 7000\ntoken = t0k\ndashboard_port = 7500\ndashboard_user = a\ndashboard_pwd = b\nallow_ports = 2000-3000,3001\n[other]\ntoken=no\n"
	st, _ = ParseServerConfig("ini", ini)
	if st.Token != "t0k" || st.DashboardAddr != "0.0.0.0" || st.AllowPorts != "2000-3000,3001" {
		t.Fatalf("ini: %+v", st)
	}
	st, err = ParseServerConfig("yaml", "bindPort: 7000\nauth:\n  token: y\n")
	if err != nil || st.Token != "y" || st.DashboardPort != 0 {
		t.Fatalf("yaml: %+v %v", st, err)
	}
	st, err = ParseServerConfig("yaml", "bindPort: 7000\nauth:\n  token: 12345678\n")
	if err != nil || st.Token != "12345678" || !st.HasToken {
		t.Fatalf("yaml numeric token: %+v %v", st, err)
	}
	st, err = ParseServerConfig("ini", "\uFEFF[common]\nbind_port = 7000\ntoken = bomtok\n")
	if err != nil || st.Token != "bomtok" {
		t.Fatalf("ini BOM: %+v %v", st, err)
	}
	if _, err := ParseServerConfig("json", "{"); err == nil {
		t.Fatal("bad json should fail")
	}
}

func TestEnableAPIScript(t *testing.T) {
	d := &Detection{Bin: "frps", Service: "systemd:frps.service", ConfigPath: "/etc/frp/frps.toml"}
	s, err := RenderEnableAPIScript(d, "bindPort = 7000\n", 7500, "dashbord", "secret")
	if err != nil {
		t.Fatal(err)
	}
	bashSyntax(t, s)
	if _, err := RenderEnableAPIScript(d, "[webServer]\nport=1\n", 7500, "u", "p"); err == nil {
		t.Fatal("table form should be refused")
	}
	d2 := &Detection{Bin: "frps", Service: "docker:f", ConfigPath: "/srv/frps.toml", Containers: []DetectedContainer{{Name: "f", NetworkMode: "bridge"}}}
	if _, err := RenderEnableAPIScript(d2, "", 7500, "u", "p"); err == nil {
		t.Fatal("bridge container should be refused")
	}
	d3 := &Detection{Bin: "frps", Service: "process", ConfigPath: "/x.toml"}
	if _, err := RenderEnableAPIScript(d3, "", 7500, "u", "p"); err == nil {
		t.Fatal("bare process should be refused")
	}
}

// The awk program that inserts the API block must put dotted keys before the first table.
func TestEnableAPIInsertion(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "frps.toml")
	os.WriteFile(cfg, []byte("bindPort = 7000\nwebServer.port = 1\n[[httpPlugins]]\nname = \"x\"\n"), 0o600)
	blk := filepath.Join(dir, "blk")
	os.WriteFile(blk, []byte("webServer.port = 7500\n"), 0o600)
	prog := `!done && /^[[:space:]]*\[/ {printf "%s", blk; done=1} {print} END {if (!done) printf "%s", blk}`
	cmd := exec.Command("sh", "-c", `grep -Ev '^[[:space:]]*webServer\.(addr|port|user|password)[[:space:]]*=' "$1" | awk 'NR==FNR {blk = blk $0 "\n"; next} `+prog+`' "$2" -`, "sh", cfg, blk)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "bindPort = 7000\nwebServer.port = 7500\n[[httpPlugins]]\nname = \"x\"\n"
	if string(out) != want {
		t.Fatalf("got:\n%s", out)
	}
	st, err := ParseServerConfig("toml", string(out))
	if err != nil || st.DashboardPort != 7500 {
		t.Fatalf("result not parseable: %v %+v", err, st)
	}
}

func TestStopAndDetectScriptsSyntax(t *testing.T) {
	bashSyntax(t, DetectScript("frps"))
	d := ParseDetection("frps", "__UNIT__=frps.service|active|enabled|/etc/systemd/system/frps.service|no|x\n__DOCKER__=c|i|running|host||\n__PROC__=5|/b|/b\n")
	s := RenderStopScript(d)
	bashSyntax(t, s)
	if !strings.Contains(s, "bak-dashbord") || !strings.Contains(s, "kill 5") {
		t.Fatalf("stop script: %s", s)
	}
	o := ServerOptions{Token: "tokentoken", DashboardPass: "passpass"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	bashSyntax(t, o.RenderServerApplyScript())
}

func TestServerAdvancedOptions(t *testing.T) {
	mux := false
	o := ServerOptions{Token: "tokentoken", DashboardPass: "passpass", MaxPortsPerClient: 5, TLSForce: true, TCPMux: &mux, LogLevel: "warn", Custom: "[[httpPlugins]]\nname = \"a\""}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	c := o.RenderConfig()
	for _, s := range []string{"maxPortsPerClient = 5", "transport.tls.force = true", "transport.tcpMux = false", `log.level = "warn"`, "[[httpPlugins]]"} {
		if !strings.Contains(c, s) {
			t.Errorf("missing %q in\n%s", s, c)
		}
	}
	bad := ServerOptions{Token: "tokentoken", DashboardPass: "passpass", Custom: "bindPort = 1"}
	if err := bad.Normalize(); err == nil {
		t.Error("custom bindPort should be rejected")
	}
	if strings.Contains(o.SavedJSON(), `"tokentoken"`) {
		t.Error("SavedJSON leaked token")
	}
}

func bashSyntax(t *testing.T, script string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	p := filepath.Join(t.TempDir(), "s.sh")
	os.WriteFile(p, []byte(script), 0o600)
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("syntax: %v\n%s\n%s", err, out, script)
	}
}

func TestParseDetectionListening(t *testing.T) {
	d := ParseDetection("frps", "__LISTEN__=8080|node\n__LISTEN__=8080|\n__LISTEN__=22|sshd\n__LISTEN__=x|y\n")
	if d.Listening[8080] != "node" || d.Listening[22] != "sshd" || len(d.Listening) != 2 {
		t.Fatalf("%v", d.Listening)
	}
}
