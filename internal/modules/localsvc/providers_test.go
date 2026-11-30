package localsvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestSystemdDiscoverAndStatus(t *testing.T) {
	f := newFakeRunner()
	f.on("systemctl list-unit-files --type=service --no-legend --plain --no-pager", `nginx.service                 enabled         disabled
getty@.service                enabled         enabled
sshd.service                  disabled        disabled
`)
	f.on("systemctl list-units --type=service --all --no-legend --plain --no-pager", `nginx.service  loaded active running A high performance web server
sshd.service   loaded inactive dead OpenSSH Daemon
`)
	f.on("systemctl --user list-unit-files --type=service --no-legend --plain --no-pager", "syncthing.service enabled enabled\n")
	f.on("systemctl --user list-units --type=service --all --no-legend --plain --no-pager", "syncthing.service loaded failed failed Syncthing\n")

	p := newSystemdProvider(f)
	cands, err := p.Discover(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Fatalf("want 3 candidates (template skipped), got %+v", cands)
	}
	byRef := map[string]Candidate{}
	for _, c := range cands {
		byRef[c.Scope+"/"+c.Ref] = c
	}
	if c := byRef["system/nginx.service"]; c.State != StateRunning || c.Enabled != "enabled" || c.Description != "A high performance web server" {
		t.Fatalf("nginx: %+v", c)
	}
	if c := byRef["user/syncthing.service"]; c.State != StateFailed {
		t.Fatalf("syncthing: %+v", c)
	}
	if got, _ := p.Discover(context.Background(), "web server"); len(got) != 1 {
		t.Fatalf("query by description: %+v", got)
	}

	// Status uses cgroup.procs for the full pid set.
	cg := t.TempDir()
	p.cgroupRoot = cg
	_ = os.MkdirAll(filepath.Join(cg, "system.slice/nginx.service"), 0o755)
	_ = os.WriteFile(filepath.Join(cg, "system.slice/nginx.service/cgroup.procs"), []byte("101\n102\n"), 0o644)
	f.on("systemctl show nginx.service -p "+systemdShowProps+" --timestamp=unix --no-pager", `Id=nginx.service
Description=nginx
LoadState=loaded
ActiveState=active
SubState=running
MainPID=101
ControlGroup=/system.slice/nginx.service
FragmentPath=/usr/lib/systemd/system/nginx.service
DropInPaths=/etc/systemd/system/nginx.service.d/override.conf
UnitFileState=enabled
ExecMainStartTimestamp=@1795873165
ExecMainStatus=0
`)
	svc := &store.LocalService{Kind: "systemd", Ref: "nginx.service", Scope: "system"}
	st, err := p.Status(context.Background(), svc)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateRunning || st.MainPID != 101 || len(st.PIDs) != 2 || st.Since.Unix() != 1795873165 {
		t.Fatalf("status: %+v", st)
	}
	files, _ := p.ConfigFiles(context.Background(), svc)
	if len(files) != 2 || files[1] != "/etc/systemd/system/nginx.service.d/override.conf" {
		t.Fatalf("config files: %v", files)
	}

	// Control: system scope needs sudo, user scope does not.
	f.on("systemctl --no-ask-password restart nginx.service", "")
	if err := p.Control(context.Background(), svc, "restart"); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCall(); !c.Sudo {
		t.Fatalf("system unit control must use sudo: %+v", c)
	}
	f.on("systemctl --user --no-ask-password stop syncthing.service", "")
	if err := p.Control(context.Background(), &store.LocalService{Ref: "syncthing.service", Scope: "user"}, "stop"); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCall(); c.Sudo {
		t.Fatalf("user unit control must not use sudo: %+v", c)
	}
	if err := p.Control(context.Background(), svc, "rm -rf"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("bad action should be rejected, got %v", err)
	}

	// Editing the unit file triggers daemon-reload.
	f.on("systemctl --no-ask-password daemon-reload", "")
	note, err := p.AfterConfigWrite(context.Background(), svc, "/usr/lib/systemd/system/nginx.service")
	if err != nil || !strings.Contains(note, "daemon-reload") {
		t.Fatalf("daemon-reload note=%q err=%v", note, err)
	}
}

func TestSystemdNotFound(t *testing.T) {
	f := newFakeRunner()
	f.on("systemctl show gone.service -p "+systemdShowProps+" --timestamp=unix --no-pager", "LoadState=not-found\nActiveState=inactive\nMainPID=0\n")
	st, err := newSystemdProvider(f).Status(context.Background(), &store.LocalService{Ref: "gone.service", Scope: "system"})
	if err != nil || st.State != StateNotFound {
		t.Fatalf("got %+v %v", st, err)
	}
}

func TestDockerParsing(t *testing.T) {
	dockerOut := `{"Command":"\"docker-entrypoint.s…\"","ID":"a1","Image":"redis:7","Labels":"com.docker.compose.project=app,com.docker.compose.project.config_files=/srv/app/compose.yml","Names":"app-redis-1","Ports":"0.0.0.0:6379->6379/tcp","State":"running","Status":"Up 2 hours"}
{"ID":"b2","Image":"postgres:16","Labels":"","Names":"pg","State":"exited","Status":"Exited (0) 3 days ago"}
`
	podmanOut := `{"Id":"c3","Image":"docker.io/library/nginx:latest","Names":["web"],"State":"running","Status":"Up 5 minutes","Labels":{"io.podman":"1"},"Ports":[{"host_port":8080}]}
`
	c := parseDockerPS([]byte(dockerOut), "docker")
	if len(c) != 2 || c[0].Ref != "app-redis-1" || c[0].State != StateRunning || c[0].ConfigPaths[0] != "/srv/app/compose.yml" || c[1].State != StateStopped {
		t.Fatalf("docker: %+v", c)
	}
	c = parseDockerPS([]byte(podmanOut), "podman")
	if len(c) != 1 || c[0].Ref != "web" || c[0].State != StateRunning || c[0].Engine != "podman" {
		t.Fatalf("podman: %+v", c)
	}

	f := newFakeRunner()
	f.paths["docker"] = true
	f.on("docker inspect --type container --format {{json .State}} pg", `{"Status":"exited","Running":false,"Pid":0,"ExitCode":137,"StartedAt":"2026-11-25T10:00:00Z"}`)
	st, err := newDockerProvider(f).Status(context.Background(), &store.LocalService{Ref: "pg"})
	if err != nil || st.State != StateFailed || st.ExitCode == nil || *st.ExitCode != 137 {
		t.Fatalf("status: %+v %v", st, err)
	}
	f.fail("docker inspect --type container --format {{json .State}} nope", errors.New("Error: No such container: nope"))
	st, _ = newDockerProvider(f).Status(context.Background(), &store.LocalService{Ref: "nope"})
	if st.State != StateNotFound {
		t.Fatalf("missing container: %+v", st)
	}
	f.on("docker update --restart unless-stopped pg", "pg\n")
	if err := newDockerProvider(f).Control(context.Background(), &store.LocalService{Ref: "pg"}, "enable"); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchdParsing(t *testing.T) {
	list := parseLaunchctlList([]byte("PID\tStatus\tLabel\n123\t0\tcom.example.agent\n-\t78\tcom.example.broken\n"))
	if list["com.example.agent"] != 123 || list["com.example.broken"] != 0 {
		t.Fatalf("list: %v", list)
	}
	out := `gui/501/com.example.agent = {
	active count = 1
	path = /Users/me/Library/LaunchAgents/com.example.agent.plist
	type = LaunchAgent
	state = running

	program = /usr/local/bin/agent
	arguments = {
		/usr/local/bin/agent
		--state = nested
	}

	pid = 123
	last exit code = (never exited)
}
`
	m := parseLaunchctlPrint([]byte(out))
	if m["state"] != "running" || m["pid"] != "123" || m["path"] != "/Users/me/Library/LaunchAgents/com.example.agent.plist" || m["--state"] != "" {
		t.Fatalf("print: %v", m)
	}

	f := newFakeRunner()
	p := newLaunchdProvider(f)
	p.uid = 501
	f.on("launchctl print gui/501/com.example.agent", out)
	st, err := p.Status(context.Background(), &store.LocalService{Ref: "com.example.agent", Scope: "user"})
	if err != nil || st.State != StateRunning || st.MainPID != 123 {
		t.Fatalf("status %+v %v", st, err)
	}
	f.on("launchctl print system/com.example.daemon", "system/com.example.daemon = {\n\tstate = not running\n\tlast exit code = 78: EX_CONFIG\n}\n")
	st, _ = p.Status(context.Background(), &store.LocalService{Ref: "com.example.daemon", Scope: "system"})
	if st.State != StateFailed || *st.ExitCode != 78 {
		t.Fatalf("failed daemon %+v", st)
	}
	f.on("launchctl kickstart -k system/com.example.daemon", "")
	if err := p.Control(context.Background(), &store.LocalService{Ref: "com.example.daemon", Scope: "system"}, "restart"); err != nil {
		t.Fatal(err)
	}
	if !f.lastCall().Sudo {
		t.Fatal("system domain control must use sudo")
	}
}

// Restarting a system job whose command runs detached from launchd ends that process first and
// then starts launchd's own instance.
func TestLaunchdRestartHandsDetachedProcessBack(t *testing.T) {
	ctx := context.Background()
	f := newFakeRunner()
	p := newLaunchdProvider(f)
	pp := filepath.Join(t.TempDir(), "com.proxyd.plist")
	if err := os.WriteFile(pp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &store.LocalService{Ref: "com.proxyd", Scope: "system", ConfigPaths: []string{pp}}

	f.on("launchctl print system/com.proxyd", "system/com.proxyd = {\n\tstate = not running\n\tlast exit code = 0\n}\n")
	f.on("plutil -convert json -o - -- "+pp, `{"ProgramArguments":["/bin/proxyd","serve","-c","/c.yaml"]}`)
	pg := `pgrep -f ^/bin/proxyd serve -c /c\.yaml$`
	f.on(pg, "52410\n")
	f.on("kill 52410", "")
	f.on("launchctl kickstart system/com.proxyd", "")
	go func() {
		// The process exits after SIGTERM.
		for {
			f.mu.Lock()
			killed := false
			for _, c := range f.calls {
				if key(c) == "kill 52410" {
					killed = true
				}
			}
			if killed {
				delete(f.outputs, pg)
				f.errs[pg] = errors.New("exit status 1")
				f.mu.Unlock()
				return
			}
			f.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if err := p.Control(ctx, svc, "restart"); err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, c := range f.calls {
		if c.Name == "kill" || (c.Name == "launchctl" && c.Args[0] != "print") {
			seq = append(seq, key(c))
			if !c.Sudo {
				t.Fatalf("%s must use sudo", key(c))
			}
		}
	}
	if strings.Join(seq, ";") != "kill 52410;launchctl kickstart system/com.proxyd" {
		t.Fatalf("calls: %v", seq)
	}
}

func TestBrewParsing(t *testing.T) {
	f := newFakeRunner()
	f.on("brew services list --json", `[{"name":"postgresql@16","status":"started","user":"me","file":"/Users/me/Library/LaunchAgents/homebrew.mxcl.postgresql@16.plist","exit_code":0},{"name":"redis","status":"none","user":null,"file":null,"exit_code":null}]`)
	f.on("brew services info redis --json", `[{"name":"redis","service_name":"homebrew.mxcl.redis","running":false,"loaded":false,"pid":null,"status":"error","exit_code":1}]`)
	p := newBrewProvider(f)
	c, err := p.Discover(context.Background(), "")
	if err != nil || len(c) != 2 || c[0].State != StateRunning || c[0].ConfigPaths[0] == "" || c[1].State != StateStopped {
		t.Fatalf("discover %+v %v", c, err)
	}
	st, err := p.Status(context.Background(), &store.LocalService{Ref: "redis"})
	if err != nil || st.State != StateFailed || *st.ExitCode != 1 {
		t.Fatalf("status %+v %v", st, err)
	}
	if brewBaseName("postgresql@16") != "postgresql" {
		t.Fatal("base name")
	}
}

func TestProcTableExpand(t *testing.T) {
	tb := &procTable{parent: map[int32]int32{1: 0, 10: 1, 11: 10, 12: 11, 20: 1}, children: map[int32][]int32{0: {1}, 1: {10, 20}, 10: {11}, 11: {12}}}
	got := tb.expand([]int{10, 999})
	if len(got) != 3 || got[0] != 10 || got[2] != 12 {
		t.Fatalf("expand: %v", got)
	}
}

func TestAttachDiscoverRunningOverview(t *testing.T) {
	p := &attachProvider{r: newFakeRunner(), col: newCollector()}
	all, err := p.Discover(context.Background(), "")
	if err != nil || len(all) == 0 {
		t.Fatalf("empty query should list running processes: %v %d", err, len(all))
	}
	seenPortless := false
	for _, c := range all {
		if c.Kind != store.LocalKindAttach || c.Match == nil || c.Match.Name != c.Name || c.Procs < 1 || c.PID <= 0 {
			t.Fatalf("bad candidate %+v", c)
		}
		if len(c.Ports) == 0 {
			seenPortless = true
		} else if seenPortless {
			t.Fatalf("processes with listening ports must come first: %+v", c)
		}
	}
	// A query by name finds a process we start.
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	got, _ := p.Discover(context.Background(), "sleep")
	found := false
	for _, c := range got {
		found = found || (c.Name == "sleep" && c.Procs >= 1 && c.RSS > 0)
	}
	if !found {
		t.Fatalf("query by name: %+v", got)
	}
}

func newTestBrew(f *fakeRunner, files map[string]bool) *brewProvider {
	p := newBrewProvider(f)
	p.fileExists = func(s string) bool { return files[s] }
	p.brewBin = func() string { return "/opt/homebrew/bin/brew" }
	return p
}

// Formulas whose service declares require_root (tailscale) must be started with sudo.
func TestBrewRequireRootUsesSudo(t *testing.T) {
	f := newFakeRunner()
	f.on("brew services info tailscale --json", `[{"name":"tailscale","status":"none","user":null}]`)
	f.on("brew info --json=v2 --formula tailscale", `{"formulae":[{"name":"tailscale","service":{"run":["tailscaled"],"require_root":true}}]}`)
	f.on("/opt/homebrew/bin/brew services start tailscale", "")
	p := newTestBrew(f, map[string]bool{})
	if err := p.Control(context.Background(), &store.LocalService{Ref: "tailscale"}, "start"); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCall(); !c.Sudo || key(c) != "/opt/homebrew/bin/brew services start tailscale" {
		t.Fatalf("last call %+v", c)
	}
}

// When brew itself reports the root requirement, the half-registered agent is dropped and the
// start retried with sudo.
func TestBrewRootErrorRetriesWithSudo(t *testing.T) {
	f := newFakeRunner()
	f.on("brew services info tailscale --json", `[{"name":"tailscale","status":"none","user":null}]`)
	f.fail("brew info --json=v2 --formula tailscale", errors.New("offline"))
	f.fail("brew services start tailscale", errors.New("brew: exit status 1: Warning: `tailscale` must be run as root to start at system startup!"))
	f.on("brew services stop tailscale", "")
	f.on("/opt/homebrew/bin/brew services start tailscale", "")
	p := newTestBrew(f, map[string]bool{})
	if err := p.Control(context.Background(), &store.LocalService{Ref: "tailscale"}, "start"); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCall(); !c.Sudo {
		t.Fatalf("retry must use sudo: %+v", c)
	}
}

func TestBrewRootServiceStatusFromLaunchd(t *testing.T) {
	f := newFakeRunner()
	f.on("brew services info tailscale --json", `[{"name":"tailscale","status":"none","user":null}]`)
	f.on("launchctl print system/homebrew.mxcl.tailscale", "system/homebrew.mxcl.tailscale = {\n\tstate = running\n\tprogram = /opt/homebrew/opt/tailscale/bin/tailscaled\n\tpid = 321\n}\n")
	p := newTestBrew(f, map[string]bool{systemPlist("tailscale"): true})
	st, err := p.Status(context.Background(), &store.LocalService{Ref: "tailscale"})
	if err != nil || st.State != StateRunning || st.MainPID != 321 {
		t.Fatalf("status %+v %v", st, err)
	}
}

func TestBrewRootStartRemovesStaleUserAgent(t *testing.T) {
	f := newFakeRunner()
	f.on("brew services info tailscale --json", `[{"name":"tailscale","status":"error","user":"tp"}]`)
	f.on("brew info --json=v2 --formula tailscale", `{"formulae":[{"service":{"require_root":true}}]}`)
	f.on("brew services stop tailscale", "")
	f.on("/opt/homebrew/bin/brew services start tailscale", "")
	p := newTestBrew(f, map[string]bool{userPlist("tailscale"): true})
	if err := p.Control(context.Background(), &store.LocalService{Ref: "tailscale"}, "start"); err != nil {
		t.Fatal(err)
	}
	var stopped bool
	for _, c := range f.calls {
		if key(c) == "brew services stop tailscale" && !c.Sudo {
			stopped = true
		}
	}
	if !stopped || !f.lastCall().Sudo {
		t.Fatalf("calls %+v", f.calls)
	}
}

// A normal user's `launchctl list` never shows system daemons; their state comes from
// `launchctl print system/<label>`, or from the process table when print is refused.
func TestSystemJobStatus(t *testing.T) {
	ctx := context.Background()
	f := newFakeRunner()
	f.on("launchctl print system/com.dashbord.proxyd", "system/com.dashbord.proxyd = {\n\tstate = running\n\tpid = 88\n}\n")
	if st := systemJobStatus(ctx, f, "com.dashbord.proxyd", "/Library/LaunchDaemons/com.dashbord.proxyd.plist"); st == nil || st.State != StateRunning || st.MainPID != 88 {
		t.Fatalf("print: %+v", st)
	}

	// launchd's job exited, but the same command runs detached from it (PPID 1, not supervised).
	f = newFakeRunner()
	pp := "/Library/LaunchDaemons/com.proxyd.plist"
	f.on("launchctl print system/com.proxyd", "system/com.proxyd = {\n\tstate = not running\n\tlast exit code = 3\n}\n")
	f.on("plutil -convert json -o - -- "+pp, `{"ProgramArguments":["/Users/tp/bin/proxyd","serve","-c","/Users/tp/.config/proxyd/config.yaml"]}`)
	f.on(`pgrep -f ^/Users/tp/bin/proxyd serve -c /Users/tp/\.config/proxyd/config\.yaml$`, "52410\n")
	if st := systemJobStatus(ctx, f, "com.proxyd", pp); st == nil || st.State != StateRunning || st.MainPID != 52410 || st.Error == "" {
		t.Fatalf("detached instance: %+v", st)
	}

	f = newFakeRunner()
	plist := "/Library/LaunchDaemons/homebrew.mxcl.tailscale.plist"
	f.fail("launchctl print system/homebrew.mxcl.tailscale", errors.New("not privileged"))
	f.on("plutil -convert json -o - -- "+plist, `{"ProgramArguments":["/opt/homebrew/opt/tailscale/bin/tailscaled"]}`)
	f.on(`pgrep -f ^/opt/homebrew/opt/tailscale/bin/tailscaled( |$)`, "4321\n")
	if st := systemJobStatus(ctx, f, "homebrew.mxcl.tailscale", plist); st == nil || st.State != StateRunning || st.MainPID != 4321 {
		t.Fatalf("pgrep fallback: %+v", st)
	}
}
