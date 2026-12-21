package deploy

import (
	"errors"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPickDNSTarget(t *testing.T) {
	detected := func() (string, error) { return "203.0.113.9", nil }
	failing := func() (string, error) { return "", errors.New("offline") }
	mustNotCall := func() (string, error) { t.Fatal("detect should not be called"); return "", nil }

	cases := []struct {
		name, addr, override, want string
		detect                     func() (string, error)
		wantErr                    bool
	}{
		{"override wins", "10.0.0.5", "198.51.100.7", "198.51.100.7", mustNotCall, false},
		{"public host address", "198.51.100.1", "", "198.51.100.1", mustNotCall, false},
		{"private address detects", "10.0.0.5", "", "203.0.113.9", detected, false},
		{"hostname detects", "my-vps.lan", "", "203.0.113.9", detected, false},
		{"detect failure", "192.168.1.2", "", "", failing, true},
	}
	for _, c := range cases {
		got, _, err := pickDNSTarget(&model.Host{Host: c.addr}, c.override, c.detect)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("%s: got %q err=%v", c.name, got, err)
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	for ip, want := range map[string]bool{"1.1.1.1": true, "2606:4700::1111": true, "10.1.2.3": false, "127.0.0.1": false, "100.64.0.1": false, "100.127.255.1": false, "100.128.0.1": true, "fe80::1": false, "abc": false} {
		if isPublicIP(ip) != want {
			t.Errorf("isPublicIP(%s) != %v", ip, want)
		}
	}
}

func TestDetectPublicIPScriptSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	p := filepath.Join(t.TempDir(), "detect.sh")
	if err := os.WriteFile(p, []byte(detectPublicIPScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}
