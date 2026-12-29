// 连接器命令执行端口。本地使用参数数组，远端只使用当前宿主能力授予的连接。
package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
)

const (
	connectorTargetV1 = "deploy.connector_target.v1"
	hostDialV1        = "deploy.host_dial.v1"
)

// targetInfo 为执行器自己的原生回执，连接版本不持久化、不作为日志内容。
type targetInfo = struct {
	Name, Address, Revision string
	Darwin                  bool
}

// CommandPool 归当前连接器实例所有，零值可用。不同宿主的同名主机绝不共享会话。
type CommandPool struct {
	mu      sync.Mutex
	entries map[string]*pooledSSHConn
	closed  bool
}

// pooledSSHConn 用单独的锁串行使用目标会话。定时器只在命令完成后启动，避免中途回收。
type pooledSSHConn struct {
	mu      sync.Mutex
	client  *sshkit.Client
	hostKey string
	timer   *time.Timer
	closed  bool
}

const sshPoolIdleTTL = 45 * time.Second

// entry 接收 id（主机标识），返回当前宿主下的连接槽。池关闭后返回 nil，不能再登记会话。
// 只在分配槽位时持有池锁，不在锁内等待网络或其他主机的命令。
func (p *CommandPool) entry(id string) *pooledSSHConn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.entries == nil {
		p.entries = make(map[string]*pooledSSHConn)
	}
	if p.entries[id] == nil {
		p.entries[id] = &pooledSSHConn{}
	}
	return p.entries[id]
}

// Close 无参数，停止登记并在在途命令结束后关闭所有会话。重复关闭安全，返回底层关闭错误。
func (p *CommandPool) Close() error {
	p.mu.Lock()
	p.closed = true
	entries := p.entries
	p.entries = nil
	p.mu.Unlock()
	var result error
	for _, entry := range entries {
		entry.mu.Lock()
		entry.closed = true
		if entry.timer != nil {
			entry.timer.Stop()
			entry.timer = nil
		}
		if entry.client != nil {
			result = errors.Join(result, entry.client.Close())
			entry.client = nil
		}
		entry.mu.Unlock()
	}
	return result
}

// release 无参数，调用方持有槽锁。归还时重新计算空闲期，超时关闭只影响当前租约，无返回值。
// 定时器回调可能已在等待槽锁，必须校验所属轮次，避免上一轮回调误关刚刚复用的会话。
func (entry *pooledSSHConn) release() {
	defer entry.mu.Unlock()
	if entry.client == nil {
		return
	}
	var timer *time.Timer
	// 回调无参数和返回值。只释放仍空闲的会话，连接关闭失败不再重试。
	timer = time.AfterFunc(sshPoolIdleTTL, func() {
		entry.mu.Lock()
		defer entry.mu.Unlock()
		if entry.timer == timer && entry.client != nil {
			_ = entry.client.Close()
			entry.client = nil
			entry.timer = nil
		}
	})
	entry.timer = timer
}

// Executor 以结构化命令参数调用本机或远端工具。
type Executor interface {
	Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error)
	// Where 无参数，返回日志所用的位置说明，不包含凭据。
	Where() string
}

// TargetLocal 表示当前设备。
const TargetLocal = "local"

// HostTarget 接收 hostID（主机标识），返回连接器目标字符串，无错误。
func HostTarget(hostID string) string { return "host:" + hostID }

// LocalExecutor 使用宿主注入的本地执行器。
type LocalExecutor struct{ Runner cmdkit.Runner }

// Where 无参数，返回本机名称，无错误。
func (e LocalExecutor) Where() string { return "本机" }

// Run 接收 ctx（命令上下文）与 c（命令参数），返回输出、参数或执行错误。
func (e LocalExecutor) Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error) {
	if err := validateArgv(c); err != nil {
		return nil, err
	}
	return e.Runner.Run(ctx, c)
}

// SSHExecutor 每次执行前重新查询授权和目标版本，不能通过复用会话绕过模块停用。
type SSHExecutor struct {
	pool   *CommandPool
	Bus    *broker.Broker
	HostID string
}

// target 接收 ctx（查询上下文），返回不含凭据的主机摘要。停用、无权、引用失效或协议错误时返回错误。
func (e SSHExecutor) target(ctx context.Context) (targetInfo, error) {
	if e.Bus == nil {
		return targetInfo{}, broker.ErrCapabilityUnavailable
	}
	raw, err := e.Bus.CallLocal(ctx, broker.BuiltinCaller("connectors"), connectorTargetV1, struct{ HostID string }{e.HostID})
	if err != nil {
		return targetInfo{}, err
	}
	h, ok := raw.(targetInfo)
	if !ok || h.Revision == "" {
		return targetInfo{}, errors.New("远端执行目标无效")
	}
	return h, nil
}

// dial 接收 ctx（命令上下文），返回调用方负责关闭的 SSH 连接或拨号错误。部署模块独占密钥解析和超时控制。
func (e SSHExecutor) dial(ctx context.Context) (*sshkit.Client, error) {
	raw, err := e.Bus.CallLocal(ctx, broker.BuiltinCaller("connectors"), hostDialV1, struct{ HostID string }{e.HostID})
	if err != nil {
		return nil, err
	}
	client, ok := raw.(*sshkit.Client)
	if !ok || client == nil {
		return nil, errors.New("远端连接无效")
	}
	return client, nil
}

// Where 无参数，返回目标描述。主机不可用时回退到稳定标识，不展示底层错误。
func (e SSHExecutor) Where() string {
	if h, err := e.target(context.Background()); err == nil {
		return fmt.Sprintf("%s (%s)", h.Name, h.Address)
	}
	return e.HostID
}

// Run 接收 ctx（命令上下文）和 c（固定命令与参数），返回标准输出或校验、授权和执行错误。
// 每台主机独立串行，进入临界区后重新解析目标，防止排队期间的配置变化导致错用旧会话。
func (e SSHExecutor) Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error) {
	if err := validateArgv(c); err != nil {
		return nil, err
	}
	if c.Stdin != "" {
		return nil, errors.New("远程执行不支持 stdin")
	}
	if e.pool == nil {
		return nil, errors.New("远端连接池不可用")
	}
	entry := e.pool.entry(e.HostID)
	if entry == nil {
		return nil, errors.New("远端连接池已关闭")
	}
	entry.mu.Lock()
	defer entry.release()
	if entry.closed {
		return nil, errors.New("远端连接池已关闭")
	}
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, err := e.target(ctx)
	if err != nil {
		return nil, fmt.Errorf("目标机器不可用: %w", err)
	}

	parts := make([]string, 0, len(c.Args)+1)
	parts = append(parts, sshkit.ShellQuote(c.Name))
	for _, a := range c.Args {
		parts = append(parts, sshkit.ShellQuote(a))
	}
	line := strings.Join(parts, " ")
	if host.Darwin && !c.Sudo {
		// 非交互会话通常只加载系统目录，补充苹果系统的常用安装路径。
		line = `export PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:/Applications/Tailscale.app/Contents/MacOS"; ` + line
	}

	fp := host.Revision
	// 接收独占连接，返回输出、执行错误及取消标志。取消时关闭该连接，容量为一的结果通道允许后台命令退出。
	runOnClient := func(client *sshkit.Client) (string, error, bool) {
		type result struct {
			out string
			err error
		}
		done := make(chan result, 1)
		// 执行当前命令，无参数和返回值，通过通道报告输出及错误。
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

	// 版本变更或空闲超过 45 秒时先关闭旧连接，再请求新的授权会话。
	reused := false
	if entry.client != nil && entry.hostKey != fp {
		_ = entry.client.Close()
		entry.client = nil
	}
	if entry.client == nil {
		client, derr := e.dial(ctx)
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
	// 只有复用会话断开且未产生输出时重连一次，禁止在取消后继续尝试。
	if rerr != nil && reused && ctx.Err() == nil && strings.TrimSpace(out) == "" {
		_ = entry.client.Close()
		entry.client = nil
		client, derr := e.dial(ctx)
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

// ResolveExecutor 按 target（目标描述）、bus（宿主能力总线）和 local（本地命令端口）返回执行器或配置、授权错误。
func (p *CommandPool) ResolveExecutor(target string, bus *broker.Broker, local cmdkit.Runner) (Executor, error) {
	target = strings.TrimSpace(target)
	if target == "" || target == TargetLocal {
		return LocalExecutor{Runner: local}, nil
	}
	if id, ok := strings.CutPrefix(target, "host:"); ok && id != "" {
		e := SSHExecutor{Bus: bus, HostID: id, pool: p}
		if _, err := e.target(context.Background()); err != nil {
			return nil, fmt.Errorf("执行位置不可用 %s: %w", id, err)
		}
		return e, nil
	}
	return nil, fmt.Errorf("无效的执行位置: %s", target)
}

// validateArgv 接收 c（结构化命令），返回空命令或非法字符错误，合法时返回 nil。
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
