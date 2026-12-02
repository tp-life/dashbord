package localsvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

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

	// A running launchd job with a live PID populates Since from process creation time.
	selfPID := strconv.Itoa(os.Getpid())
	f.on("launchctl print system/com.example.live", "system/com.example.live = {\n\tstate = running\n\tpid = "+selfPID+"\n}\n")
	st, err = p.Status(context.Background(), &store.LocalService{Ref: "com.example.live", Scope: "system"})
	if err != nil || st.State != StateRunning || st.Since.IsZero() {
		t.Fatalf("live launchd status should populate Since: %+v %v", st, err)
	}
}

// fakeProcs replaces the process table; kill(pid) removes a process, as SIGTERM would.
type fakeProcs struct {
	mu    sync.Mutex
	procs map[int][]string
}

func stubProcs(t *testing.T, procs map[int][]string) *fakeProcs {
	fp := &fakeProcs{procs: procs}
	old := processArgvs
	processArgvs = func(context.Context) map[int][]string {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		out := map[int][]string{}
		for k, v := range fp.procs {
			out[k] = v
		}
		return out
	}
	t.Cleanup(func() { processArgvs = old })
	return fp
}

func (fp *fakeProcs) exit(pid int) {
	fp.mu.Lock()
	delete(fp.procs, pid)
	fp.mu.Unlock()
}

// killingRunner makes `kill <pid>` end the fake process.
type killingRunner struct {
	*fakeRunner
	procs *fakeProcs
}

func (k killingRunner) Run(ctx context.Context, c Cmd) ([]byte, error) {
	if c.Name == "kill" && len(c.Args) == 1 {
		if pid, err := strconv.Atoi(c.Args[0]); err == nil {
			k.procs.exit(pid)
		}
	}
	return k.fakeRunner.Run(ctx, c)
}

func controlSeq(t *testing.T, f *fakeRunner, names ...string) string {
	var seq []string
	for _, c := range f.calls {
		if slices.Contains(names, c.Name) && !(len(c.Args) > 0 && (c.Args[0] == "print" || c.Args[0] == "show")) {
			seq = append(seq, key(c))
			if !c.Sudo {
				t.Fatalf("%s must use sudo", key(c))
			}
		}
	}
	return strings.Join(seq, ";")
}

// A launchd system job whose command runs detached from launchd (launchd's own instance exited
// because the detached one holds the instance lock) shows as running, and restarting it ends the
// detached process before launchd starts its own instance.
func TestLaunchdDetachedProcess(t *testing.T) {
	ctx := context.Background()
	argv := []string{"/Users/tp/bin/proxyd", "serve", "-c", "/Users/tp/.config/proxyd/config.yaml"}
	procs := stubProcs(t, map[int][]string{52410: argv, 99: {"/Users/tp/bin/proxyd", "status"}})
	f := newFakeRunner()
	p := newLaunchdProvider(killingRunner{f, procs})
	pp := filepath.Join(t.TempDir(), "com.proxyd.plist")
	if err := os.WriteFile(pp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &store.LocalService{Ref: "com.proxyd", Scope: "system", ConfigPaths: []string{pp}}
	f.on("launchctl print system/com.proxyd", "system/com.proxyd = {\n\tstate = not running\n\tlast exit code = 3\n}\n")
	f.on("plutil -convert json -o - "+pp, `{"ProgramArguments":["/Users/tp/bin/proxyd","serve","-c","/Users/tp/.config/proxyd/config.yaml"]}`)

	st, err := p.Status(ctx, svc)
	if err != nil || st.State != StateRunning || st.MainPID != 52410 || st.ExitCode != nil || st.Error == "" {
		t.Fatalf("detached status: %+v %v", st, err)
	}

	f.on("kill 52410", "")
	f.on("launchctl kickstart system/com.proxyd", "")
	if err := p.Control(ctx, svc, "restart"); err != nil {
		t.Fatal(err)
	}
	if got := controlSeq(t, f, "kill", "launchctl"); got != "kill 52410;launchctl kickstart system/com.proxyd" {
		t.Fatalf("calls: %s", got)
	}
}

// The same on Linux: proxyd.service is inactive because a hand-started copy holds the lock.
func TestSystemdDetachedProcess(t *testing.T) {
	ctx := context.Background()
	argv := []string{"/home/tp/Work/proxyd/bin/proxyd", "serve", "-c", "/root/.config/proxyd/config.yaml"}
	procs := stubProcs(t, map[int][]string{447514: argv})
	f := newFakeRunner()
	p := newSystemdProvider(killingRunner{f, procs})
	svc := &store.LocalService{Kind: "systemd", Ref: "proxyd.service", Scope: "system"}
	show := "systemctl show proxyd.service -p " + systemdShowProps + " --timestamp=unix --no-pager"
	f.on(show, "Id=proxyd.service\nLoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\nExecMainStatus=0\n")
	f.on("systemctl show proxyd.service -p ExecStart,WorkingDirectory,EnvironmentFiles,Environment --no-pager",
		"ExecStart={ path=/home/tp/Work/proxyd/bin/proxyd ; argv[]=/home/tp/Work/proxyd/bin/proxyd serve -c /root/.config/proxyd/config.yaml ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }\n")

	st, err := p.Status(ctx, svc)
	if err != nil || st.State != StateRunning || st.MainPID != 447514 || st.Error == "" {
		t.Fatalf("detached status: %+v %v", st, err)
	}

	f.on("kill 447514", "")
	f.on("systemctl --no-ask-password start proxyd.service", "")
	if err := p.Control(ctx, svc, "restart"); err != nil {
		t.Fatal(err)
	}
	if got := controlSeq(t, f, "kill", "systemctl"); got != "kill 447514;systemctl --no-ask-password start proxyd.service" {
		t.Fatalf("calls: %s", got)
	}

	// When systemd runs the unit itself, its process (same command line) is never killed.
	f2 := newFakeRunner()
	p2 := newSystemdProvider(killingRunner{f2, stubProcs(t, map[int][]string{447514: argv})})
	f2.on(show, "Id=proxyd.service\nLoadState=loaded\nActiveState=active\nSubState=running\nMainPID=447514\n")
	f2.on("systemctl --no-ask-password restart proxyd.service", "")
	if err := p2.Control(ctx, svc, "restart"); err != nil {
		t.Fatal(err)
	}
	if got := controlSeq(t, f2, "kill", "systemctl"); got != "systemctl --no-ask-password restart proxyd.service" {
		t.Fatalf("supervised restart calls: %s", got)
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
	p.goos = "darwin"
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

	f = newFakeRunner()
	plist := "/Library/LaunchDaemons/homebrew.mxcl.tailscale.plist"
	f.fail("launchctl print system/homebrew.mxcl.tailscale", errors.New("not privileged"))
	f.on("plutil -convert json -o - "+plist, `{"ProgramArguments":["/opt/homebrew/opt/tailscale/bin/tailscaled"]}`)
	f.on(`pgrep -f ^/opt/homebrew/opt/tailscale/bin/tailscaled( |$)`, "4321\n")
	if st := systemJobStatus(ctx, f, "homebrew.mxcl.tailscale", plist); st == nil || st.State != StateRunning || st.MainPID != 4321 {
		t.Fatalf("pgrep fallback: %+v", st)
	}
}

func TestSystemdLogsUseSudoWhenJournalUnreadable(t *testing.T) {
	f := newFakeRunner()
	p := &systemdProvider{r: f, journalReadable: func() bool { return false }}
	svc := &store.LocalService{Kind: store.LocalKindSystemd, Scope: "system", Ref: "nginx.service"}
	logs := "journalctl -u nginx.service -n 50 --no-pager -o short-iso"

	f.fail("true", ErrSudoRequired)
	if _, err := p.Logs(context.Background(), svc, false, 50); err != errJournalDenied {
		t.Fatalf("want errJournalDenied, got %v", err)
	}

	delete(f.errs, "true")
	f.on("true", "")
	f.on(logs, "line\n")
	if _, err := p.Logs(context.Background(), svc, false, 50); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCall(); key(c) != logs || !c.Sudo {
		t.Fatalf("journalctl should run with sudo: %+v", c)
	}

	// --user units never need sudo.
	user := &store.LocalService{Kind: store.LocalKindSystemd, Scope: "user", Ref: "app.service"}
	f.on("journalctl --user -u app.service -n 50 --no-pager -o short-iso", "")
	if _, err := p.Logs(context.Background(), user, false, 50); err != nil {
		t.Fatal(err)
	}
	if f.lastCall().Sudo {
		t.Fatal("user unit logs must not use sudo")
	}
}

// Linuxbrew: `sudo brew services start` registers a system unit the user's brew cannot see.
func TestBrewLinuxRootServiceStatus(t *testing.T) {
	f := newFakeRunner()
	f.fail("brew services info redis --json", errors.New("not found"))
	f.on("systemctl show homebrew.redis.service -p LoadState,ActiveState,SubState,MainPID,UnitFileState --no-pager",
		"LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=4321\nUnitFileState=enabled\n")
	p := newTestBrew(f, map[string]bool{"/usr/lib/systemd/system/homebrew.redis.service": true})
	p.goos = "linux"
	st, err := p.Status(context.Background(), &store.LocalService{Kind: store.LocalKindBrew, Ref: "redis"})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateRunning || st.MainPID != 4321 {
		t.Fatalf("status %+v", st)
	}
	if !p.asRoot(context.Background(), &store.LocalService{Ref: "redis"}) {
		t.Fatal("a system unit means the service is controlled with sudo")
	}
}
