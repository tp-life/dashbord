package localsvc

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"dashbord/internal/store"
)

func touchFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSplitWords(t *testing.T) {
	got := splitWords(`FOO=1 app --config "my dir/a.yaml" -x 'b c'&&next\ arg | tail -f x.log; z`)
	want := []string{"FOO=1", "app", "--config", "my dir/a.yaml", "-x", "b c", "&&", "next arg", "|", "tail", "-f", "x.log", ";", "z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestSniffArgv(t *testing.T) {
	dir := t.TempDir()
	yaml := touchFile(t, filepath.Join(dir, "conf/app.yaml"), "a: 1")
	envf := touchFile(t, filepath.Join(dir, ".env.prod"), "A=1")
	ini := touchFile(t, filepath.Join(dir, "php.ini"), "x=1")
	plain := touchFile(t, filepath.Join(dir, "data.txt"), "x")
	pgdata := filepath.Join(dir, "pg")
	pgconf := touchFile(t, filepath.Join(pgdata, "postgresql.conf"), "")
	hba := touchFile(t, filepath.Join(pgdata, "pg_hba.conf"), "")

	cases := []struct {
		name string
		argv []string
		cwd  string
		want []string
	}{
		{"flag with relative path", []string{"/usr/bin/app", "--config", "conf/app.yaml"}, dir, []string{yaml}},
		{"flag=value", []string{"app", "--config=" + yaml}, "", []string{yaml}},
		{"positional config", []string{"redis-server", yaml, "--port", "6379"}, "", []string{yaml}},
		{"relative without cwd is skipped", []string{"app", "-c", "conf/app.yaml"}, "", nil},
		{"missing file skipped", []string{"app", "-c", "/nope/x.conf"}, "", nil},
		{"-f must look like config", []string{"tail", "-f", plain}, "", nil},
		{"-f with config name", []string{"haproxy", "-f", yaml}, "", []string{yaml}},
		{"sh -c recursion", []string{"/bin/sh", "-c", "cd x && ENV_FILE=" + envf + " php -c " + ini + " -S 0:80"}, "", []string{envf, ini}},
		{"python -c code is not a file", []string{"python3", "-c", "print(1)"}, dir, nil},
		{"postgres data dir", []string{"/usr/lib/postgresql/16/bin/postgres", "-D", pgdata}, "", []string{pgconf, hba}},
		{"java -Dprop=file", []string{"java", "-Dconfig.file=" + yaml, "-jar", "app.jar"}, "", []string{yaml}},
	}
	for _, c := range cases {
		var got []string
		for _, d := range sniffArgv(c.argv, c.cwd, 0) {
			if d.Via != ViaArgs {
				t.Errorf("%s: via %s", c.name, d.Via)
			}
			got = append(got, d.Path)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestSniffEnvAndDefaults(t *testing.T) {
	dir := t.TempDir()
	toml := touchFile(t, filepath.Join(dir, "settings.toml"), "")
	got := sniffEnv(map[string]string{"APP_CONFIG": toml, "HOME": dir, "DASHBORD_X": toml, "REL": "settings.toml"}, dir)
	if len(got) != 2 || got[0].Path != toml || got[0].Via != ViaEnv {
		t.Fatalf("env: %+v", got)
	}
	if d := defaultConfigs("definitely-not-a-program"); d != nil {
		t.Fatalf("unknown program: %+v", d)
	}
}

func TestCommandName(t *testing.T) {
	cases := map[string][]string{
		"python3": {"/bin/sh", "-c", "FOO=1 python3 -m http.server"},
		"nginx":   {"/usr/bin/env", "-i", "A=1", "nginx", "-g", "daemon off;"},
		"sshd":    {"/usr/sbin/sshd", "-D"},
	}
	for want, argv := range cases {
		if got := commandName(argv); got != want {
			t.Errorf("%q: got %s want %s", argv, got, want)
		}
	}
}

func TestMergeDetectedKeepsStrongestEvidence(t *testing.T) {
	got := mergeDetected([]detectedConfig{
		{Path: "/a.conf", Via: ViaDefault},
		{Path: "/b.conf", Via: ViaEnv},
		{Path: "/a.conf", Via: ViaOpen, Reason: "open"},
	})
	if len(got) != 2 || got[0].Path != "/a.conf" || got[0].Via != ViaOpen || got[1].Via != ViaEnv {
		t.Fatalf("%+v", got)
	}
}

func TestParseSystemdLaunch(t *testing.T) {
	out := `ExecStart={ path=/usr/bin/sshd ; argv[]=/usr/bin/sshd -D -f /etc/ssh/custom_config ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }
WorkingDirectory=-/srv/app
EnvironmentFiles=/etc/default/ssh (ignore_errors=yes)
EnvironmentFiles=/etc/app.env (ignore_errors=no)
Environment=APP_CONFIG=/srv/app/c.yaml "B=x y"
`
	ls := parseSystemdLaunch([]byte(out))
	if !reflect.DeepEqual(ls.Argv, []string{"/usr/bin/sshd", "-D", "-f", "/etc/ssh/custom_config"}) {
		t.Fatalf("argv %q", ls.Argv)
	}
	if ls.Cwd != "/srv/app" || !reflect.DeepEqual(ls.EnvFiles, []string{"/etc/default/ssh", "/etc/app.env"}) {
		t.Fatalf("%+v", ls)
	}
	if ls.Env["APP_CONFIG"] != "/srv/app/c.yaml" || ls.Env["B"] != "x y" {
		t.Fatalf("env %+v", ls.Env)
	}
}

func TestParseDockerMounts(t *testing.T) {
	dir := t.TempDir()
	f := touchFile(t, filepath.Join(dir, "nginx.conf"), "")
	out := `[{"Type":"bind","Source":"` + f + `","Destination":"/etc/nginx/nginx.conf"},
{"Type":"bind","Source":"` + dir + `","Destination":"/data"},
{"Type":"volume","Source":"/var/lib/docker/volumes/x","Destination":"/v"}]`
	got := parseDockerMounts([]byte(out))
	if len(got) != 1 || got[0].Path != f || got[0].Via != ViaMount {
		t.Fatalf("%+v", got)
	}
}

// A config under a directory we cannot read (like /root/.config/proxyd/config.yaml) must still be
// detected when the command line names it, and verified through sudo.
func TestSniffRootOnlyConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "root")
	cfg := touchFile(t, filepath.Join(locked, ".config/proxyd/config.yaml"), "a: 1")
	if err := os.Chmod(locked, 0o700&^0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	got := sniffArgv([]string{"/usr/bin/proxyd", "serve", "-c", cfg}, "", 0)
	if len(got) != 1 || got[0].Path != cfg || !got[0].Unverified {
		t.Fatalf("denied path: %+v", got)
	}
	ghost := filepath.Join(locked, "ghost.yaml")

	r := newFakeRunner()
	m := &Module{r: r}
	r.on("test -f "+cfg, "")
	r.fail("test -f "+ghost, fmt.Errorf("exit status 1"))
	out := m.verifyPrivileged(context.Background(), []detectedConfig{
		{Path: cfg, Via: ViaArgs, Unverified: true},
		{Path: ghost, Via: ViaArgs, Unverified: true},
	})
	if len(out) != 1 || out[0].Path != cfg {
		t.Fatalf("verified: %+v", out)
	}
	if !r.calls[0].Sudo {
		t.Fatal("existence check must run through sudo")
	}
	// No sudo available: keep the explicitly named file.
	r2 := newFakeRunner()
	r2.fail("test -f "+cfg, ErrSudoRequired)
	if out := (&Module{r: r2}).verifyPrivileged(context.Background(), []detectedConfig{{Path: cfg, Unverified: true}}); len(out) != 1 {
		t.Fatalf("without sudo: %+v", out)
	}

	// Editing: size / mtime come from sudo stat so the conflict check works.
	r3 := newFakeRunner()
	r3.on("stat -c %s %.9Y -- "+cfg, "5 1795674802.939529726\n")
	cm := &configManager{r: r3}
	cf := ConfigFile{Path: cfg}
	fillStat(&cf)
	if cf.Exists || !cf.NeedSudo {
		t.Fatalf("fillStat: %+v", cf)
	}
	if runtime.GOOS == "linux" {
		cm.statPrivileged(context.Background(), &cf)
		if !cf.Exists || cf.Size != 5 || cf.MTime != "sudo:1795674802.939529726" {
			t.Fatalf("statPrivileged: %+v", cf)
		}
	}
}

type fakeSniffProvider struct {
	kind string
	st   *Status
	spec *launchSpec
}

func (f fakeSniffProvider) Kind() string                                                 { return f.kind }
func (f fakeSniffProvider) Available() bool                                              { return true }
func (f fakeSniffProvider) Discover(context.Context, string) ([]Candidate, error)        { return nil, nil }
func (f fakeSniffProvider) Status(context.Context, *store.LocalService) (*Status, error) { return f.st, nil }
func (f fakeSniffProvider) Control(context.Context, *store.LocalService, string) error   { return nil }
func (f fakeSniffProvider) Logs(context.Context, *store.LocalService, bool, int) (io.ReadCloser, error) {
	return nil, nil
}
func (f fakeSniffProvider) ConfigFiles(context.Context, *store.LocalService) ([]string, error) {
	return nil, nil
}
func (f fakeSniffProvider) LaunchSpec(context.Context, *store.LocalService) *launchSpec {
	return f.spec
}

// Regression: on macOS a non-root dashbord inspecting a root LaunchDaemon (like proxyd) gets
// Name()="proxyd" from kinfo_proc while argv/env/open files all fail with EPERM. detectConfigs
// must still fall back to the declared LaunchSpec (e.g. plist ProgramArguments).
func TestDetectConfigsFallsBackToSpecWhenProcUnreadable(t *testing.T) {
	dir := t.TempDir()
	cfg := touchFile(t, filepath.Join(dir, "config.yaml"), "port: 19091\n")
	pid := os.Getpid()

	m := &Module{
		r:   newFakeRunner(),
		col: newCollector(),
		procReader: func(context.Context, int32, bool) (procSnap, bool) {
			return procSnap{name: "proxyd", argErr: os.ErrPermission}, true
		},
	}
	p := fakeSniffProvider{
		kind: store.LocalKindLaunchd,
		st:   &Status{State: StateRunning, MainPID: pid, PIDs: []int{pid}},
		spec: &launchSpec{Argv: []string{"/opt/bin/proxyd", "serve", "-c", cfg}},
	}
	svc := &store.LocalService{ID: "svc-proxyd", Kind: store.LocalKindLaunchd, Ref: "com.proxyd", Scope: "system"}

	got := m.detectConfigs(context.Background(), p, svc, true)
	if len(got) != 1 || got[0].Path != cfg || got[0].Via != ViaArgs {
		t.Fatalf("expected fallback to spec argv config %s, got %+v", cfg, got)
	}
}
