package sshkit

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"dashbord/modules/hostkit/model"
)

// fakeSudo mimics `sudo -S -p ” ...` / `sudo -n ...`: with -S it reads exactly one line from stdin
// (byte by byte, like real sudo) and rejects a wrong password, then execs the remaining command.
const fakeSudo = `#!/bin/bash
while [ $# -gt 0 ]; do
  case "$1" in
    -S) IFS= read -r pw; if [ "$pw" != "$FAKE_SUDO_PASS" ]; then echo "sudo: wrong password" >&2; exit 1; fi; shift ;;
    -p) shift 2 ;;
    -n|-k) shift ;;
    *) break ;;
  esac
done
exec "$@"
`

// serveBashSSH is a mock SSH server that executes `exec` requests with the local bash,
// wiring the channel to stdin/stdout/stderr so stdin-based protocols are exercised for real.
func serveBashSSH(t *testing.T, conn net.Conn, cfg *ssh.ServerConfig, env []string) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range chReqs {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				_ = req.Reply(true, nil)

				cmd := exec.Command("bash", "-c", payload.Command)
				cmd.Env = env
				stdin, _ := cmd.StdinPipe()
				cmd.Stdout = ch
				cmd.Stderr = ch.Stderr()
				status := uint32(0)
				if err := cmd.Start(); err != nil {
					status = 127
				} else {
					go func() {
						_, _ = io.Copy(stdin, ch)
						_ = stdin.Close()
					}()
					if err := cmd.Wait(); err != nil {
						status = 1
						if ee, ok := err.(*exec.ExitError); ok {
							status = uint32(ee.ExitCode())
						}
					}
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				return
			}
		}()
	}
}

func newBashClient(t *testing.T, username string) (*Client, string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	binDir := t.TempDir()
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "sudo"), []byte(fakeSudo), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"TMPDIR=" + tmpDir,
		"HOME=" + tmpDir,
		"FAKE_SUDO_PASS=s3cr3t-pass",
	}
	cfg := newTestSSHServerConfig(t, username, "login-pass")

	origDial := dialRawTCP
	t.Cleanup(func() { dialRawTCP = origDial })
	dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		c, s := bufferedPipe()
		go serveBashSSH(t, s, cfg, env)
		return c, nil
	}

	client, err := DialContext(context.Background(), &model.Host{
		Name: "bash-mock", Host: "mock", Port: 22, Username: username,
		AuthType: "password", Password: "login-pass", SudoPassword: "s3cr3t-pass",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("dial mock: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, tmpDir
}

func TestRunSudoLargeScriptViaStagedFile(t *testing.T) {
	client, tmpDir := newBashClient(t, "deploy")

	// > 128 KiB: used to fail with "Argument list too long" when the script travelled in argv.
	var sb strings.Builder
	sb.WriteString("set -e\n")
	for i := 0; i < 6000; i++ {
		sb.WriteString("x_padding_variable_to_make_this_script_large=1234567890abcdefghij\n")
	}
	sb.WriteString("echo stdin-is:$(cat | wc -c | tr -d ' ')\necho done-ok\n")
	if sb.Len() < 300*1024 {
		t.Fatalf("test script too small: %d", sb.Len())
	}

	out, err := client.RunSudo(sb.String())
	if err != nil {
		t.Fatalf("RunSudo large script: %v (%s)", err, out)
	}
	if !strings.Contains(out, "done-ok") {
		t.Fatalf("unexpected output: %q", out)
	}
	// The sudo password must never be readable by the script itself.
	if !strings.Contains(out, "stdin-is:0") {
		t.Fatalf("script stdin was not isolated from the sudo password: %q", out)
	}
	if strings.Contains(out, "s3cr3t-pass") {
		t.Fatalf("password leaked into output: %q", out)
	}

	// Staged script files must be cleaned up.
	left, _ := filepath.Glob(filepath.Join(tmpDir, "dashbord-*"))
	if len(left) != 0 {
		t.Fatalf("staged script files left behind: %v", left)
	}
}

func TestRunSudoPropagatesFailure(t *testing.T) {
	client, _ := newBashClient(t, "deploy")
	out, err := client.RunSudo("echo before\nexit 7\n")
	if err == nil {
		t.Fatalf("expected error for exit 7, got nil (%q)", out)
	}
	if !strings.Contains(out, "before") {
		t.Fatalf("expected partial output, got %q", out)
	}
}

func TestRunSudoAsRoot(t *testing.T) {
	client, _ := newBashClient(t, "root")
	out, err := client.RunSudo("echo root-path-ok")
	if err != nil || !strings.Contains(out, "root-path-ok") {
		t.Fatalf("root RunSudo: err=%v out=%q", err, out)
	}
}

func TestRunSudoStdoutSeparatesStderrAndRedactsPassword(t *testing.T) {
	client, _ := newBashClient(t, "deploy")
	script := "echo 'sudo: unable to resolve host demo: s3cr3t-pass' >&2\necho clean-token\n"
	stdout, stderr, err := client.RunSudoStdout(context.Background(), script)
	if err != nil {
		t.Fatalf("RunSudoStdout: %v (stdout=%q stderr=%q)", err, stdout, stderr)
	}
	if strings.TrimSpace(stdout) != "clean-token" {
		t.Fatalf("stdout polluted by stderr: %q", stdout)
	}
	if !strings.Contains(stderr, "unable to resolve host") || strings.Contains(stderr, "s3cr3t-pass") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}
