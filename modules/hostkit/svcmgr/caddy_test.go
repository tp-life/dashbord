package svcmgr

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/hostkit/model"
)

func TestCaddyScriptsParseCleanly(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	linuxHost := &model.Host{OSFamily: model.OSLinux}
	macHost := &model.Host{OSFamily: model.OSDarwin}
	scripts := map[string]string{
		"linux_probe":       CaddyProbeScript(linuxHost),
		"mac_probe":         CaddyProbeScript(macHost),
		"linux_reload":      CaddyReloadScript(linuxHost),
		"mac_reload":        CaddyReloadScript(macHost),
		"linux_reload_run":  CaddyReloadIfRunningScript(linuxHost),
		"mac_reload_run":    CaddyReloadIfRunningScript(macHost),
		"linux_diag":        CaddyDiagScript(linuxHost),
		"mac_diag":          CaddyDiagScript(macHost),
		"linux_apply_shell": "set -euo pipefail\nlog() { :; }\n" + CaddyApplySiteShell("/tmp/x.caddy", base64.StdEncoding.EncodeToString([]byte(":8080 {}\n")), ""),
	}
	for name, script := range scripts {
		if out, err := exec.Command(bash, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%s failed bash -n: %v\n%s\n%s", name, err, out, script)
		}
	}
}

type fakeCaddyHost struct {
	t        *testing.T
	root     string
	binDir   string
	procDir  string
	envExtra []string
}

func newFakeCaddyHost(t *testing.T) *fakeCaddyHost {
	t.Helper()
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	procDir := filepath.Join(root, "proc")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(procDir, "1", "ns"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mnt:[4026531841]", filepath.Join(procDir, "1", "ns", "mnt")); err != nil {
		t.Fatal(err)
	}
	f := &fakeCaddyHost{t: t, root: root, binDir: binDir, procDir: procDir}
	// Default stubs: caddy installed, systemctl inactive, no caddy pids, no curl response.
	f.writeBin("caddy", "#!/bin/sh\nexit 0\n")
	f.writeBin("systemctl", "#!/bin/sh\nexit 1\n")
	f.writeBin("pgrep", "#!/bin/sh\nexit 1\n")
	f.writeBin("pidof", "#!/bin/sh\nexit 1\n")
	f.writeBin("ps", "#!/bin/sh\necho ''\n")
	f.writeBin("curl", "#!/bin/sh\nexit 1\n")
	f.writeBin("wget", "#!/bin/sh\nexit 1\n")
	return f
}

func (f *fakeCaddyHost) writeBin(name, body string) {
	f.t.Helper()
	p := filepath.Join(f.binDir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeCaddyHost) writeFile(rel, content string) string {
	f.t.Helper()
	p := filepath.Join(f.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fakeCaddyHost) addProc(pid string, argv []string, cwd, mntNS string) {
	f.t.Helper()
	dir := filepath.Join(f.procDir, pid)
	if err := os.MkdirAll(filepath.Join(dir, "ns"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	cmdline := strings.Join(argv, "\x00") + "\x00"
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if cwd != "" {
		if err := os.Symlink(cwd, filepath.Join(dir, "cwd")); err != nil {
			f.t.Fatal(err)
		}
	}
	if mntNS == "" {
		mntNS = "mnt:[4026531841]"
	}
	if err := os.Symlink(mntNS, filepath.Join(dir, "ns", "mnt")); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeCaddyHost) runProbe() CaddyEnv {
	f.t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		f.t.Skip("bash not available")
	}
	script := "set -euo pipefail\n" + CaddyProbeScript(&model.Host{OSFamily: model.OSLinux})
	cmd := exec.Command(bash, "-c", script)
	defaultCfg := filepath.Join(f.root, "etc/caddy/Caddyfile")
	confD := filepath.Join(f.root, "etc/caddy/conf.d")
	searchPaths := strings.Join([]string{
		defaultCfg,
		filepath.Join(f.root, "etc/Caddyfile"),
		filepath.Join(f.root, "usr/local/etc/caddy/Caddyfile"),
	}, ":")
	cmd.Env = append([]string{
		"PATH=" + f.binDir + ":/usr/bin:/bin",
		"DASHBORD_CADDY_PROC_ROOT=" + f.procDir,
		"DASHBORD_CADDY_DEFAULT_CONFIG=" + defaultCfg,
		"DASHBORD_CADDY_CONF_D=" + confD,
		"DASHBORD_CADDY_SEARCH_PATHS=" + searchPaths,
	}, f.envExtra...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("probe failed: %v\noutput:\n%s", err, out)
	}
	return ParseCaddyEnv(string(out))
}

func TestDetectManualCaddyWithExplicitConfig(t *testing.T) {
	f := newFakeCaddyHost(t)
	cfg := f.writeFile("etc/Caddyfile", "example.com {\n  respond \"ok\"\n}\n")
	f.addProc("3217142", []string{"/usr/bin/caddy", "run", "--config", cfg}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 3217142\n")
	f.writeBin("ps", "#!/bin/sh\ncase \"$*\" in *unit=*) echo 'session-1.scope';; *user=*) echo 'root';; esac\n")

	env := f.runProbe()
	if env.Mode != "manual" || env.PID != "3217142" || env.Config != cfg || env.User != "root" || env.Err != "" {
		t.Fatalf("unexpected env: %+v", env)
	}
}

func TestDetectManualCaddyRelativeConfigResolvedByCwd(t *testing.T) {
	f := newFakeCaddyHost(t)
	cfg := f.writeFile("etc/Caddyfile", "example.com {\n  respond \"ok\"\n}\n")
	f.addProc("9001", []string{"caddy", "run", "-c", "Caddyfile"}, filepath.Dir(cfg), "")
	f.writeBin("pgrep", "#!/bin/sh\necho 9001\n")

	env := f.runProbe()
	wantCfg := cfg
	if real, err := filepath.EvalSymlinks(cfg); err == nil {
		wantCfg = real
	}
	if env.Mode != "manual" || (env.Config != cfg && env.Config != wantCfg) || env.Err != "" {
		t.Fatalf("unexpected env: %+v (want config %s or %s)", env, cfg, wantCfg)
	}
}

func TestDetectCaddyStartWithoutCmdlineConfigSkipsDashbordStub(t *testing.T) {
	// Simulates `caddy start --config /etc/Caddyfile` run from /home/ubuntu after a previous
	// failed Dashbord deploy created a 2-line stub at /etc/caddy/Caddyfile.
	f := newFakeCaddyHost(t)
	f.writeFile("etc/caddy/Caddyfile", "# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n")
	realCfg := f.writeFile("etc/Caddyfile", "api.example.com {\n  reverse_proxy 127.0.0.1:8000\n}\n")
	home := filepath.Join(f.root, "home/ubuntu")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	f.addProc("3217142", []string{"/usr/bin/caddy", "run", "--environ", "--pingback", "127.0.0.1:41234"}, home, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 3217142\n")

	env := f.runProbe()
	if env.Mode != "manual" || env.Config != realCfg || env.Err != "" {
		t.Fatalf("expected real %s, got %+v", realCfg, env)
	}
}

func TestDetectCaddyStartDisambiguatesTwoRealCaddyfilesViaLiveAPI(t *testing.T) {
	f := newFakeCaddyHost(t)
	f.writeFile("etc/caddy/Caddyfile", "old.example.com {\n  respond 200\n}\n")
	liveCfg := f.writeFile("etc/Caddyfile", "prod.example.com {\n  reverse_proxy 127.0.0.1:9000\n}\n")
	f.addProc("4242", []string{"caddy", "run", "--pingback", "127.0.0.1:50000"}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 4242\n")
	f.writeBin("curl", "#!/bin/sh\nprintf '%s' '{\"apps\":{\"http\":{\"servers\":{\"srv0\":{\"routes\":[{\"match\":[{\"host\":[\"prod.example.com\"]}]}]}}}}}'\n")

	env := f.runProbe()
	if env.Mode != "manual" || env.Config != liveCfg || env.Err != "" {
		t.Fatalf("expected live %s, got %+v", liveCfg, env)
	}
}

func TestDetectCaddyStartRefusesToOverwriteUnknownLiveConfig(t *testing.T) {
	f := newFakeCaddyHost(t)
	f.addProc("5555", []string{"caddy", "run", "--pingback", "127.0.0.1:50000"}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 5555\n")
	f.writeBin("curl", "#!/bin/sh\nprintf '%s' '{\"apps\":{\"http\":{\"servers\":{\"srv0\":{}}}}}'\n")

	env := f.runProbe()
	if env.Err != "unknown_live_config" {
		t.Fatalf("expected unknown_live_config error, got %+v", env)
	}
	if !strings.Contains(env.FormatErr(), "为避免重载覆盖现有站点") {
		t.Fatalf("unexpected FormatErr: %s", env.FormatErr())
	}
}

func TestDetectJSONConfigRejected(t *testing.T) {
	f := newFakeCaddyHost(t)
	jsonCfg := f.writeFile("etc/caddy/config.json", "{}")
	f.addProc("7777", []string{"caddy", "run", "--config", jsonCfg}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 7777\n")

	env := f.runProbe()
	if env.Err != "json_config:"+jsonCfg {
		t.Fatalf("expected json_config error, got %+v", env)
	}
}

func TestDetectCustomSystemdUnit(t *testing.T) {
	f := newFakeCaddyHost(t)
	cfg := f.writeFile("opt/caddy/Caddyfile", "a.test {\n  respond ok\n}\n")
	f.addProc("8888", []string{"/usr/bin/caddy", "run", "--config", cfg}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 8888\n")
	f.writeBin("ps", "#!/bin/sh\ncase \"$*\" in *unit=*) echo 'my-caddy.service';; *user=*) echo 'caddy';; esac\n")
	f.writeBin("systemctl", `#!/bin/sh
case "$*" in
  "is-active --quiet caddy") exit 3 ;;
  "show -p MainPID --value my-caddy.service") echo 8888 ;;
  "show -p ExecStart --value my-caddy.service") echo "{ path=/usr/bin/caddy ; argv[]=/usr/bin/caddy run --config `+cfg+` ; }" ;;
  *) exit 1 ;;
esac
`)

	env := f.runProbe()
	if env.Mode != "custom_systemd" || env.Unit != "my-caddy.service" || env.Config != cfg || env.Err != "" {
		t.Fatalf("unexpected env: %+v", env)
	}
}

func TestDetectStandardSystemdWithCustomConfig(t *testing.T) {
	f := newFakeCaddyHost(t)
	cfg := f.writeFile("etc/Caddyfile", "a.test {\n  respond ok\n}\n")
	f.addProc("1010", []string{"/usr/bin/caddy", "run", "--config", cfg}, f.root, "")
	f.writeBin("systemctl", `#!/bin/sh
case "$*" in
  "is-active --quiet caddy") exit 0 ;;
  "show -p MainPID --value caddy") echo 1010 ;;
  *) exit 1 ;;
esac
`)

	env := f.runProbe()
	if env.Mode != "systemd" || env.Config != cfg {
		t.Fatalf("unexpected env: %+v", env)
	}
	reload := CaddyReloadWithEnvScript(&model.Host{OSFamily: model.OSLinux}, env)
	if !strings.Contains(reload, "caddy reload --config") || !strings.Contains(reload, cfg) {
		t.Fatalf("expected direct caddy reload for non-default config, got:\n%s", reload)
	}
}

func TestDetectContainerizedCaddy(t *testing.T) {
	f := newFakeCaddyHost(t)
	f.addProc("4444", []string{"caddy", "run", "--config", "/etc/caddy/Caddyfile"}, f.root, "mnt:[4026539999]")
	f.writeBin("pgrep", "#!/bin/sh\necho 4444\n")

	env := f.runProbe()
	if env.Mode != "container" || env.Err != "container_caddy" {
		t.Fatalf("expected container_caddy, got %+v", env)
	}
}

func TestCaddyApplySiteShellReusesNonStandardPathAndRollsBackOnError(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	f := newFakeCaddyHost(t)
	origMain := "existing.example.com {\n  respond \"keep-me\"\n}\n"
	mainCfg := f.writeFile("etc/Caddyfile", origMain)
	sitePath := filepath.Join(f.root, "etc/caddy/conf.d/app.caddy")
	caddyLog := filepath.Join(f.root, "caddy.calls")

	f.addProc("3217142", []string{"/usr/bin/caddy", "run", "--config", mainCfg}, f.root, "")
	f.writeBin("pgrep", "#!/bin/sh\necho 3217142\n")
	f.writeBin("systemctl", "#!/bin/sh\necho \"UNEXPECTED systemctl $*\" >&2\nexit 99\n")
	f.writeBin("caddy", `#!/bin/sh
echo "$*" >> `+caddyLog+`
if [ "${FAIL_VALIDATE:-0}" = "1" ] && [ "$1" = "validate" ]; then
  echo "syntax error in snippet" >&2
  exit 1
fi
exit 0
`)

	runApply := func(failValidate bool) (string, error) {
		script := "set -euo pipefail\nlog() { echo \"$*\"; }\n" +
			strings.ReplaceAll(
				CaddyApplySiteShell("/etc/caddy/conf.d/app.caddy", base64.StdEncoding.EncodeToString([]byte("new.example.com {\n  reverse_proxy 127.0.0.1:3000\n}\n")), ""),
				"/etc/caddy/conf.d",
				filepath.Dir(sitePath),
			)
		cmd := exec.Command(bash, "-c", script)
		cmd.Env = []string{
			"PATH=" + f.binDir + ":/usr/bin:/bin",
			"DASHBORD_CADDY_PROC_ROOT=" + f.procDir,
			"DASHBORD_CADDY_DEFAULT_CONFIG=" + filepath.Join(f.root, "etc/caddy/Caddyfile"),
			"DASHBORD_CADDY_CONF_D=" + filepath.Dir(sitePath),
			"DASHBORD_CADDY_SEARCH_PATHS=" + mainCfg,
		}
		if failValidate {
			cmd.Env = append(cmd.Env, "FAIL_VALIDATE=1")
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Validation failure must restore BOTH sitePath and mainCfg untouched.
	out, err := runApply(true)
	if err == nil {
		t.Fatalf("expected validation failure, got success:\n%s", out)
	}
	if !strings.Contains(out, "syntax error in snippet") {
		t.Fatalf("expected validation stderr to be surfaced, got:\n%s", out)
	}
	if _, statErr := os.Stat(sitePath); !os.IsNotExist(statErr) {
		t.Fatalf("expected site file to be removed on rollback, statErr=%v", statErr)
	}
	gotMain, _ := os.ReadFile(mainCfg)
	if string(gotMain) != origMain {
		t.Fatalf("expected main Caddyfile to be rolled back, got:\n%s", gotMain)
	}

	// 2. Successful apply injects import into /etc/Caddyfile, validates & reloads via `caddy reload` (not systemctl).
	_ = os.Remove(caddyLog)
	out, err = runApply(false)
	if err != nil {
		t.Fatalf("expected apply success, got %v:\n%s", err, out)
	}
	gotMain, _ = os.ReadFile(mainCfg)
	if !strings.Contains(string(gotMain), "existing.example.com") || !strings.Contains(string(gotMain), "import "+filepath.Dir(sitePath)+"/*.caddy") {
		t.Fatalf("expected original content + import in main Caddyfile, got:\n%s", gotMain)
	}
	calls, _ := os.ReadFile(caddyLog)
	if !strings.Contains(string(calls), "validate --config "+mainCfg+" --adapter caddyfile") {
		t.Fatalf("expected validate against %s, got:\n%s", mainCfg, calls)
	}
	if !strings.Contains(string(calls), "reload --config "+mainCfg+" --adapter caddyfile") {
		t.Fatalf("expected reload against %s, got:\n%s", mainCfg, calls)
	}
}
