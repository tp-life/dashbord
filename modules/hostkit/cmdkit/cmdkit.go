// Package cmdkit runs external commands safely: argv arrays only (never a shell), optional sudo
// using the saved local sudo password, bounded output and timeouts. Shared by the local services
// module and CLI-based integrations.
package cmdkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cmd is an external command invocation. Arguments are always passed as an argv array — never through a shell.
type Cmd struct {
	Name  string
	Args  []string
	Stdin string
	Sudo  bool // run with root privileges (sudo) unless dashbord already runs as root
}

func (c Cmd) String() string {
	s := c.Name
	if len(c.Args) > 0 {
		s += " " + strings.Join(c.Args, " ")
	}
	if c.Sudo {
		s = "sudo " + s
	}
	return s
}

// Runner executes external commands. Tests substitute a fake implementation that replays fixtures.
type Runner interface {
	// Run executes the command and returns stdout. A non-zero exit returns an error carrying stderr.
	Run(ctx context.Context, c Cmd) ([]byte, error)
	// Stream starts the command and returns merged stdout+stderr; closing the reader kills the process.
	Stream(ctx context.Context, c Cmd) (io.ReadCloser, error)
	// LookPath reports whether a binary is available.
	LookPath(name string) bool
}

// ErrSudoRequired is returned when a privileged command could not obtain root.
var ErrSudoRequired = errors.New("该操作需要 root 权限：请在「本机服务 · 设置」中保存本机 sudo 密码，或为当前用户配置免密 sudo")

// IsSudoFailure reports whether stderr text indicates sudo could not authenticate.
func IsSudoFailure(stderr string) bool { return isSudoFailure(stderr) }

type execRunner struct {
	sudoPassword func() string

	lookMu sync.Mutex
	look   map[string]bool
}

// NewExecRunner returns a Runner backed by os/exec. sudoPassword supplies the saved local sudo
// password (may return ""); without one, privileged commands use `sudo -n` and fail fast.
func NewExecRunner(sudoPassword func() string) Runner {
	return newExecRunner(sudoPassword)
}

func newExecRunner(sudoPassword func() string) *execRunner {
	return &execRunner{sudoPassword: sudoPassword, look: map[string]bool{}}
}

func (r *execRunner) LookPath(name string) bool {
	r.lookMu.Lock()
	defer r.lookMu.Unlock()
	if v, ok := r.look[name]; ok {
		return v
	}
	_, err := exec.LookPath(name)
	r.look[name] = err == nil
	return err == nil
}

// build returns the concrete argv and stdin, wrapping in sudo when needed.
// passwordless reports whether `sudo -n true` already succeeds (NOPASSWD or cached credentials),
// in which case we must not inject a password line into stdin.
func (r *execRunner) build(c Cmd, passwordless bool) (string, []string, string, string) {
	if !c.Sudo || os.Geteuid() == 0 {
		return c.Name, c.Args, c.Stdin, ""
	}
	if passwordless {
		return "sudo", append([]string{"-n", "--", c.Name}, c.Args...), c.Stdin, ""
	}
	pw := ""
	if r.sudoPassword != nil {
		pw = r.sudoPassword()
	}
	if pw == "" {
		return "sudo", append([]string{"-n", "--", c.Name}, c.Args...), c.Stdin, ""
	}
	// -S reads the password from the first stdin line; the remaining stdin goes to the command.
	if c.Stdin == "" {
		// sudo skips the prompt when no password is needed (NOPASSWD, cached credentials) and then
		// leaves the password line on stdin for the command. Commands without input of their own
		// (e.g. a downloaded install script) therefore get /dev/null, as remote sudo does in sshkit.
		return "sudo", append([]string{"-S", "-p", "", "--", "/bin/sh", "-c", `exec "$0" "$@" </dev/null`, c.Name}, c.Args...), pw + "\n", pw
	}
	return "sudo", append([]string{"-S", "-p", "", "--", c.Name}, c.Args...), pw + "\n" + c.Stdin, pw
}

func (r *execRunner) sudoPasswordless(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(probeCtx, "sudo", "-n", "true").Run() == nil
}

func isSudoFailure(stderr string) bool {
	s := strings.ToLower(stderr)
	return strings.Contains(s, "a password is required") ||
		strings.Contains(s, "incorrect password") ||
		strings.Contains(s, "sorry, try again") ||
		strings.Contains(s, "no tty present") ||
		strings.Contains(s, "a terminal is required")
}

func (r *execRunner) Run(ctx context.Context, c Cmd) ([]byte, error) {
	passwordless := false
	if c.Sudo && os.Geteuid() != 0 && c.Stdin != "" && r.sudoPassword != nil && r.sudoPassword() != "" {
		passwordless = r.sudoPasswordless(ctx)
	}
	name, args, stdin, pw := r.build(c, passwordless)
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=", "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if pw != "" {
			msg = strings.ReplaceAll(msg, pw, "***")
		}
		if c.Sudo && isSudoFailure(msg) {
			return stdout.Bytes(), ErrSudoRequired
		}
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
			if pw != "" {
				msg = strings.ReplaceAll(msg, pw, "***")
			}
		}
		if len(msg) > 2000 {
			msg = msg[:2000] + "…"
		}
		if msg != "" {
			return stdout.Bytes(), fmt.Errorf("%s: %w: %s", c.Name, err, msg)
		}
		return stdout.Bytes(), fmt.Errorf("%s: %w", c.Name, err)
	}
	return stdout.Bytes(), nil
}

type streamReader struct {
	io.Reader
	cmd    *exec.Cmd
	cancel context.CancelFunc
	pw     *io.PipeWriter
}

func (s *streamReader) Close() error {
	s.cancel()
	_ = s.pw.Close()
	return nil
}

func (r *execRunner) Stream(ctx context.Context, c Cmd) (io.ReadCloser, error) {
	passwordless := false
	if c.Sudo && os.Geteuid() != 0 && c.Stdin != "" && r.sudoPassword != nil && r.sudoPassword() != "" {
		passwordless = r.sudoPasswordless(ctx)
	}
	name, args, stdin, _ := r.build(c, passwordless)
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	go func() {
		err := cmd.Wait()
		_ = pw.CloseWithError(err)
	}()
	return &streamReader{Reader: pr, cmd: cmd, cancel: cancel, pw: pw}, nil
}
