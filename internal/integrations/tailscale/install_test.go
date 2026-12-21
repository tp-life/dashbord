package tailscale

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/connector"
)

// installRunner fakes a machine where the daemon starts answering once `up` is set.
type installRunner struct {
	mu    sync.Mutex
	up    bool
	haveV bool
	cmds  []string
}

func (r *installRunner) log(c cmdkit.Cmd) {
	s := c.String()
	r.cmds = append(r.cmds, s)
}

func (r *installRunner) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log(c)
	switch {
	case len(c.Args) > 0 && c.Args[0] == "version":
		if !r.haveV {
			return nil, errors.New("not found")
		}
		return []byte("1.90.0\n"), nil
	case len(c.Args) > 0 && c.Args[0] == "status":
		if !r.up {
			return nil, errors.New("dial unix /var/run/tailscaled.socket: no such file")
		}
		return []byte(`{"BackendState":"NeedsLogin"}`), nil
	case len(c.Args) > 1 && c.Args[0] == "debug":
		return []byte(`{}`), nil
	}
	return nil, nil
}

func (r *installRunner) Stream(_ context.Context, c cmdkit.Cmd) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log(c)
	if strings.HasSuffix(c.Name, "tailscaled") || c.Name == "systemctl" {
		r.up = true
	}
	return io.NopCloser(strings.NewReader("ok\n")), nil
}

func (r *installRunner) LookPath(string) bool { return false }

func newInstallTest(goos string, files map[string]bool) (*Integration, *installRunner) {
	r := &installRunner{}
	ts := &Integration{local: r, GOOS: goos, statFile: func(p string) bool { return files[p] }, euid: func() int { return 501 }}
	ts.Configure(connector.Config{Settings: map[string]string{}})
	return ts, r
}

func TestDetectPlans(t *testing.T) {
	ctx := context.Background()

	ts, r := newInstallTest("darwin", map[string]bool{})
	if info := ts.Detect(ctx); info.Supported {
		t.Fatalf("mac without brew/app must be unsupported: %+v", info)
	}

	ts, r = newInstallTest("darwin", map[string]bool{"/opt/homebrew/bin/brew": true})
	if p, info := ts.plan(ctx); p != planMacBrew || info.Action != "install" {
		t.Fatalf("brew plan: %v %+v", p, info)
	}
	r.up = true
	if p, info := ts.plan(ctx); p != planAdopt || !info.Running {
		t.Fatalf("running daemon must be adopted: %v %+v", p, info)
	}

	ts, _ = newInstallTest("darwin", map[string]bool{macAppCLI: true})
	if p, _ := ts.plan(ctx); p != planMacApp {
		t.Fatalf("app plan: %v", p)
	}

	ts, _ = newInstallTest("linux", map[string]bool{"PATH:systemctl": true})
	if p, info := ts.plan(ctx); p != planLinux || !strings.Contains(info.Message, "install.sh") {
		t.Fatalf("linux plan: %v %+v", p, info)
	}

	ts, _ = newInstallTest("linux", map[string]bool{})
	ts.Configure(connector.Config{Settings: map[string]string{"target": "host:abc"}})
	if info := ts.Detect(ctx); info.Supported {
		t.Fatalf("remote target must be unsupported: %+v", info)
	}
}

func TestInstallMacBrew(t *testing.T) {
	ts, r := newInstallTest("darwin", map[string]bool{"/opt/homebrew/bin/brew": true})
	var logs []string
	res, err := ts.Install(context.Background(), func(f string, a ...any) { logs = append(logs, f) })
	if err != nil {
		t.Fatalf("install: %v\n%s", err, strings.Join(logs, "\n"))
	}
	all := strings.Join(r.cmds, "\n")
	for _, want := range []string{"/opt/homebrew/bin/brew install tailscale", "/opt/homebrew/bin/tailscaled install-system-daemon", "set --operator="} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in:\n%s", want, all)
		}
	}
	if res.Settings["target"] != connector.TargetLocal || !strings.Contains(res.Message, "登录") {
		t.Fatalf("result: %+v", res)
	}
}
