package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/hostkit/cmdkit"
	hostmodel "dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// pooledSSHConn holds a short-lived SSH client per managed host so CLI integrations (e.g.
// remote Tailscale polling) reuse an existing TCP+SSH session instead of opening a fresh
// handshake on every single command.
type pooledSSHConn struct {
	mu       sync.Mutex
	client   *sshkit.Client
	hostKey  string
	lastUsed time.Time
}

var (
	sshPoolMu sync.Mutex
	sshPool   = map[string]*pooledSSHConn{}
)

const sshPoolIdleTTL = 45 * time.Second

func getSSHPoolEntry(hostID string) *pooledSSHConn {
	sshPoolMu.Lock()
	defer sshPoolMu.Unlock()
	now := time.Now()
	// Opportunistically reap stale entries.
	for k, v := range sshPool {
		if k != hostID && v.mu.TryLock() {
			if v.client != nil && now.Sub(v.lastUsed) > sshPoolIdleTTL {
				_ = v.client.Close()
				v.client = nil
			}
			v.mu.Unlock()
		}
	}
	e, ok := sshPool[hostID]
	if !ok {
		e = &pooledSSHConn{}
		sshPool[hostID] = e
	}
	return e
}

func sshHostFingerprint(h *hostmodel.Host) string {
	return fmt.Sprintf("%s:%d@%s:%s:%s:%v:%s:%s:%d",
		h.Host, h.Port, h.Username, h.AuthType, h.JumpHostID,
		h.ViaProxy, h.SSHKeyID, h.KeyPath, h.UpdatedAt.UnixNano())
}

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

// SSHExecutor runs commands on a managed host, reusing a short-lived pooled SSH connection
// (idle 45s TTL) with automatic transparent redial on stale/broken transport.
type SSHExecutor struct {
	Store  *store.Store
	HostID string
}

func (e SSHExecutor) Where() string {
	if h, err := e.Store.DeployStore().GetHost(e.HostID); err == nil {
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
	host, err := e.Store.DeployStore().GetHost(e.HostID)
	if err != nil {
		return nil, fmt.Errorf("未找到目标机器: %w", err)
	}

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

	entry := getSSHPoolEntry(e.HostID)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	fp := sshHostFingerprint(host)
	runOnClient := func(client *sshkit.Client) (string, error, bool) {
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
			return "", ctx.Err(), true
		case r := <-done:
			return r.out, r.err, false
		}
	}

	// Reuse pooled client when fresh and host parameters are unchanged; redial once if stale.
	reused := false
	if entry.client != nil && (entry.hostKey != fp || time.Since(entry.lastUsed) > sshPoolIdleTTL) {
		_ = entry.client.Close()
		entry.client = nil
	}
	if entry.client == nil {
		client, derr := sshkit.DialContext(ctx, host, 15*time.Second)
		if derr != nil {
			return nil, derr
		}
		entry.client = client
		entry.hostKey = fp
	} else {
		reused = true
	}

	out, rerr, cancelled := runOnClient(entry.client)
	if cancelled {
		entry.client = nil
		return nil, rerr
	}
	// If a reused connection died mid-flight (EOF / broken pipe / no command output), redial once.
	if rerr != nil && reused && strings.TrimSpace(out) == "" {
		_ = entry.client.Close()
		entry.client = nil
		client, derr := sshkit.DialContext(ctx, host, 15*time.Second)
		if derr == nil {
			entry.client = client
			entry.hostKey = fp
			out, rerr, cancelled = runOnClient(entry.client)
			if cancelled {
				entry.client = nil
				return nil, rerr
			}
		}
	}
	entry.lastUsed = time.Now()
	if rerr != nil {
		msg := strings.TrimSpace(out)
		if len(msg) > 2000 {
			msg = msg[:2000] + "…"
		}
		if msg != "" {
			return []byte(out), fmt.Errorf("%s: %w: %s", c.Name, rerr, msg)
		}
		return []byte(out), fmt.Errorf("%s: %w", c.Name, rerr)
	}
	return []byte(out), nil
}

// ResolveExecutor returns the executor for target ("local" / "" or "host:<id>").
func ResolveExecutor(target string, st *store.Store, local cmdkit.Runner) (Executor, error) {
	target = strings.TrimSpace(target)
	if target == "" || target == TargetLocal {
		return LocalExecutor{Runner: local}, nil
	}
	if id, ok := strings.CutPrefix(target, "host:"); ok && id != "" {
		if _, err := st.DeployStore().GetHost(id); err != nil {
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
