package autostart

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

type fakeRunner struct{ calls []string }

func (f *fakeRunner) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, line)
	if strings.Contains(line, "is-enabled") {
		for _, l := range f.calls {
			if strings.Contains(l, " enable dashbord.service") {
				return []byte("enabled\n"), nil
			}
		}
		return []byte("disabled\n"), nil
	}
	return nil, nil
}
func (f *fakeRunner) Stream(context.Context, cmdkit.Cmd) (io.ReadCloser, error) { return nil, nil }
func (f *fakeRunner) LookPath(string) bool                                      { return true }

func newTest(t *testing.T, goos string) (*Manager, *fakeRunner, string) {
	home := t.TempDir()
	f := &fakeRunner{}
	m := New(f, filepath.Join(home, ".dashbord"))
	m.GOOS, m.Home, m.Euid, m.Exe = goos, home, 1000, "/usr/local/bin/dashbord"
	m.Environ = []string{"PATH=/usr/bin:/bin", "DASHBORD_ADDR=0.0.0.0:9527", "HOME=" + home, "SECRET=x"}
	return m, f, home
}

func TestSystemdUser(t *testing.T) {
	m, f, home := newTest(t, "linux")
	ctx := context.Background()
	if st := m.Status(ctx); !st.Supported || st.Enabled || st.Mode != "systemd-user" {
		t.Fatalf("status %+v", st)
	}
	if _, err := m.Enable(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, ".config/systemd/user/dashbord.service"))
	if err != nil {
		t.Fatal(err)
	}
	unit := string(b)
	for _, want := range []string{`ExecStart="/usr/local/bin/dashbord"`, `Environment="DASHBORD_ADDR=0.0.0.0:9527"`, `Environment="PATH=/usr/bin:/bin"`, "WantedBy=default.target", "KillMode=process"} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "SECRET") {
		t.Fatal("unrelated env leaked into unit")
	}
	all := strings.Join(f.calls, "\n")
	if !strings.Contains(all, "systemctl --user enable dashbord.service") || !strings.Contains(all, "loginctl enable-linger") {
		t.Fatalf("calls:\n%s", all)
	}
	if st := m.Status(ctx); !st.Enabled {
		t.Fatalf("should be enabled: %+v", st)
	}
	if _, err := m.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/systemd/user/dashbord.service")); !os.IsNotExist(err) {
		t.Fatal("unit not removed")
	}
}

func TestLaunchd(t *testing.T) {
	m, _, home := newTest(t, "darwin")
	ctx := context.Background()
	if _, err := m.Enable(ctx); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, "Library/LaunchAgents/com.dashbord.panel.plist")
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "<string>/usr/local/bin/dashbord</string>") || !strings.Contains(string(b), "<key>DASHBORD_ADDR</key>") {
		t.Fatalf("plist %v:\n%s", err, b)
	}
	if st := m.Status(ctx); !st.Enabled || st.Mode != "launchd" {
		t.Fatalf("status %+v", st)
	}
	_, _ = m.Disable(ctx)
	if st := m.Status(ctx); st.Enabled {
		t.Fatal("still enabled")
	}
}

func TestLaunchdTakesOverLegacyAgent(t *testing.T) {
	m, _, home := newTest(t, "darwin")
	ctx := context.Background()
	legacy := filepath.Join(home, "Library/LaunchAgents/com.local.dashbord.plist")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(ctx); !st.Enabled || st.Message == "" {
		t.Fatalf("legacy agent should count as enabled: %+v", st)
	}
	if _, err := m.Enable(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("legacy agent not removed: two panels would start at login")
	}
	if _, err := os.Stat(filepath.Join(home, "Library/LaunchAgents/com.dashbord.panel.plist")); err != nil {
		t.Fatal(err)
	}
}

func TestGoRunRefused(t *testing.T) {
	m, _, _ := newTest(t, "linux")
	m.Exe = "/tmp/go-build123/b001/exe/dashbord"
	if st := m.Status(context.Background()); st.Supported {
		t.Fatal("go run binary must be refused")
	}
}
