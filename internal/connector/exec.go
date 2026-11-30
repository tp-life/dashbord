package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/internal/cmdkit"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// Executor runs a CLI tool's commands either on this machine or on a managed host over SSH.
// Commands are always argv arrays: locally they never pass through a shell, and over SSH every
// argument is shell-quoted.
type Executor interface {
	Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error)
	// Where describes the target for logs and error messages.
	Where() string
}

// TargetLocal is the execution target for this machine; managed hosts are "host:<hostID>".
const TargetLocal = "local"

// HostTarget builds the target string for a managed host.
func HostTarget(hostID string) string { return "host:" + hostID }

// LocalExecutor runs commands on this machine through cmdkit (supports the saved sudo password).
type LocalExecutor struct{ Runner cmdkit.Runner }

func (e LocalExecutor) Where() string { return "本机" }

func (e LocalExecutor) Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error) {
	if err := validateArgv(c); err != nil {
		return nil, err
	}
	return e.Runner.Run(ctx, c)
}

// SSHExecutor runs commands on a managed host. It dials per call so a broken connection never
// sticks; CLI integrations issue few, short commands.
type SSHExecutor struct {
	Store  *store.Store
	HostID string
}

func (e SSHExecutor) Where() string {
	if h, err := e.Store.GetHost(e.HostID); err == nil {
		return fmt.Sprintf("%s (%s)", h.Name, h.Host)
	}
	return e.HostID
}

func (e SSHExecutor) Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error) {
	if err := validateArgv(c); err != nil {
		return nil, err
	}
	if c.Stdin != "" {
		return nil, errors.New("远程执行不支持 stdin")
	}
	host, err := e.Store.GetHost(e.HostID)
	if err != nil {
		return nil, fmt.Errorf("未找到目标机器: %w", err)
	}
	client, err := sshkit.DialContext(ctx, host, 15*time.Second)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	parts := make([]string, 0, len(c.Args)+1)
	parts = append(parts, sshkit.ShellQuote(c.Name))
	for _, a := range c.Args {
		parts = append(parts, sshkit.ShellQuote(a))
	}
	line := strings.Join(parts, " ")
	if host.IsDarwin() && !c.Sudo {
		// Non-interactive SSH on macOS only has the system PATH; add Homebrew and the Tailscale app's
		// bundled CLI (APFS is case-insensitive, so `tailscale` resolves to .../MacOS/Tailscale).
		line = `export PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:/Applications/Tailscale.app/Contents/MacOS"; ` + line
	}

	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		var out string
		var err error
		if c.Sudo {
			out, err = client.RunSudo(line)
		} else {
			out, err = client.Run(line)
		}
		done <- result{out, err}
	}()
	select {
	case <-ctx.Done():
		_ = client.Close()
		return nil, ctx.Err()
	case r := <-done:
		if r.err != nil {
			msg := strings.TrimSpace(r.out)
			if len(msg) > 2000 {
				msg = msg[:2000] + "…"
			}
			if msg != "" {
				return []byte(r.out), fmt.Errorf("%s: %w: %s", c.Name, r.err, msg)
			}
			return []byte(r.out), fmt.Errorf("%s: %w", c.Name, r.err)
		}
		return []byte(r.out), nil
	}
}

// ResolveExecutor returns the executor for target ("local" / "" or "host:<id>").
func ResolveExecutor(target string, st *store.Store, local cmdkit.Runner) (Executor, error) {
	target = strings.TrimSpace(target)
	if target == "" || target == TargetLocal {
		return LocalExecutor{Runner: local}, nil
	}
	if id, ok := strings.CutPrefix(target, "host:"); ok && id != "" {
		if _, err := st.GetHost(id); err != nil {
			return nil, fmt.Errorf("执行位置指向的机器不存在: %s", id)
		}
		return SSHExecutor{Store: st, HostID: id}, nil
	}
	return nil, fmt.Errorf("无效的执行位置: %s", target)
}

func validateArgv(c cmdkit.Cmd) error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("命令为空")
	}
	for _, a := range append([]string{c.Name}, c.Args...) {
		if strings.ContainsRune(a, 0) {
			return errors.New("命令参数包含非法字符")
		}
	}
	return nil
}
