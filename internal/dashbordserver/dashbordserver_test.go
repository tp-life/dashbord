package dashbordserver

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestNormalizeValidates(t *testing.T) {
	for _, bad := range []Options{
		{Domain: ""},
		{Domain: "1.2.3.4"},
		{Domain: "localhost"},
		{Domain: "dash.example.com", Port: 80},
		{Domain: "dash.example.com", TZ: "Mars/Olympus"},
		{Domain: "dash.example.com", TZ: "Asia/Shanghai; rm -rf /"},
		{Domain: "dash.example.com", Source: SourceURL, BinaryURL: "ftp://x"},
		{Domain: "dash.example.com", Source: "magic"},
	} {
		o := bad
		if err := o.Normalize(); err == nil {
			t.Errorf("Normalize(%+v) accepted invalid options", bad)
		}
	}
	o := Options{Domain: " Dash.Example.com. "}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	if o.Domain != "dash.example.com" || o.Port != 9527 || o.TZ != "Asia/Shanghai" || o.Source != SourceAuto {
		t.Fatalf("defaults = %+v", o)
	}
}

func TestRenderUnitAndCaddy(t *testing.T) {
	o := Options{Domain: "dash.example.com", TZ: "Europe/Berlin"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	unit := o.RenderUnit()
	for _, want := range []string{
		"Environment=DASHBORD_PROFILE=server",
		"Environment=DASHBORD_ADDR=127.0.0.1:9527",
		"Environment=DASHBORD_ALLOWED_HOSTS=dash.example.com",
		"Environment=TZ=Europe/Berlin",
		"User=dashbord",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit misses %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "DASHBORD_ALLOW_EXEC") {
		t.Error("exec capabilities must stay off unless asked for")
	}
	o.AllowExec = true
	if !strings.Contains(o.RenderUnit(), "Environment=DASHBORD_ALLOW_EXEC=1") {
		t.Error("AllowExec not rendered")
	}
	site := o.RenderCaddySite()
	if !strings.Contains(site, "dash.example.com {") || !strings.Contains(site, "reverse_proxy 127.0.0.1:9527") || !strings.Contains(site, "flush_interval -1") {
		t.Errorf("caddy site:\n%s", site)
	}
}

func TestGoArch(t *testing.T) {
	for in, want := range map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64\n": "arm64"} {
		if got, err := GoArch(in); err != nil || got != want {
			t.Errorf("GoArch(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := GoArch("riscv64"); err == nil {
		t.Error("riscv64 should be rejected")
	}
}

func TestAPICallKeepsTokenOffCommandLine(t *testing.T) {
	o := Options{Domain: "dash.example.com"}
	_ = o.Normalize()
	tok := "0123456789abcdef0123456789abcdef"
	script := o.APICallScript("PUT", "/api/settings/panel", tok, "/tmp/body.json", 30*time.Second)
	for _, line := range strings.Split(script, "\n") {
		if strings.Contains(line, tok) && !strings.HasPrefix(line, "Authorization: Bearer ") {
			t.Fatalf("token leaks outside the stdin header: %q", line)
		}
	}
}

func TestScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	o := Options{Domain: "dash.example.com"}
	_ = o.Normalize()
	u := Options{Domain: "dash.example.com", Source: SourceURL, BinaryURL: "https://example.com/dashbord.tar.gz"}
	_ = u.Normalize()
	for name, s := range map[string]string{
		"fetch-release": o.RenderFetchScript("amd64", "/tmp/x"),
		"fetch-url":     u.RenderFetchScript("arm64", "/tmp/x"),
		"install":       o.RenderInstallScript("/tmp/x"),
		"token":         SetupTokenScript(),
		"api":           o.APICallScript("PUT", "/api/sync/settings", "abc", "/tmp/b.json", time.Minute),
	} {
		cmd := exec.Command(bash, "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s script does not parse: %v\n%s\n%s", name, err, out, s)
		}
	}
}

func TestSetupTokenScriptExtractsNewest(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	// Replace journalctl with a fake log holding two starts; the newest token must win.
	log := "面板尚未设置访问口令。请用以下初始化令牌登录，然后在「设置 › 通用」中设置访问口令：aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n" +
		"other line\n" +
		"面板尚未设置访问口令。请用以下初始化令牌登录，然后在「设置 › 通用」中设置访问口令：bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n"
	script := "journalctl() { printf '%s' \"$LOG\"; }\n" + SetupTokenScript()
	cmd := exec.Command(bash, "-c", script)
	cmd.Env = append(cmd.Environ(), "LOG="+log, "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != strings.Repeat("b", 32) {
		t.Fatalf("token = %q", got)
	}
}
