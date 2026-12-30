// 包 cmdkit 使用参数数组执行外部命令。本机凭据按单次操作提供，普通命令不请求提权。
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

// Cmd 描述一次外部命令，参数按数组传递，避免把用户输入拼入脚本。
type Cmd struct {
	Name  string
	Args  []string
	Stdin string
	Sudo  bool // 当前用户权限不足时使用系统提权工具。
}

// String 无参数，返回用于展示的命令文本，不包含标准输入，无错误。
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

// Runner 定义命令执行端口，测试可注入替身。
type Runner interface {
	// Run 接收上下文及命令，返回输出与执行错误。
	Run(ctx context.Context, c Cmd) ([]byte, error)
	// Stream 接收上下文及命令，返回合并输出流或启动错误，关闭流终止进程。
	Stream(ctx context.Context, c Cmd) (io.ReadCloser, error)
	// LookPath 接收程序名，返回可执行性，无错误。
	LookPath(name string) bool
}

// ErrSudoRequired 表示当前命令无法取得所需权限。
var ErrSudoRequired = errors.New("该操作需要 root 权限：请在「本机服务 · 设置」中保存本机 sudo 密码，或为当前用户配置免密 sudo")

// IsSudoFailure 接收 stderr（标准错误文本），返回是否为提权认证失败，无错误。
func IsSudoFailure(stderr string) bool { return isSudoFailure(stderr) }

// execRunner 缓存可执行文件的查找结果，凭据只在本次调用栈上使用。
type execRunner struct {
	source SudoSource

	lookMu sync.Mutex
	look   map[string]bool
}

// NewExecRunner 接收 sudoPassword（本模块内部的无参本机口令读取函数），返回命令执行器，无错误。
// 无回调时保持原有免密行为。外部提供者使用 NewAuthorizedRunner 传递授权失败。
func NewExecRunner(sudoPassword func() string) Runner {
	if sudoPassword == nil {
		return NewAuthorizedRunner(nil)
	}
	// 接收调用上下文和单次输入槽，返回写入错误。旧读取函数只在实际请求认证时调用。
	return NewAuthorizedRunner(func(_ context.Context, input SudoInput) error {
		return input.Set(sudoPassword())
	})
}

// LookPath 接收 name（程序名），返回查找是否成功，查找错误记为不可用。互斥锁保护共享缓存。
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

// buildCommand 接收 c（命令）及 pw（本次认证值），返回程序、参数、标准输入和脱敏值，无错误。
// 有业务输入时认证已独立完成，执行阶段始终禁止提示，防止系统免密状态变化时命令读到密码。
func buildCommand(c Cmd, pw string) (string, []string, string, string) {
	if !c.Sudo || os.Geteuid() == 0 {
		return c.Name, c.Args, c.Stdin, ""
	}
	if pw == "" || c.Stdin != "" {
		return "sudo", append([]string{"-n", "--", c.Name}, c.Args...), c.Stdin, ""
	}
	// 无业务输入时只给认证程序一行口令。固定脚本关闭后续输入，命令和参数始终独立传递。
	return "sudo", append([]string{"-S", "-p", "", "--", "/bin/sh", "-c", `exec "$0" "$@" </dev/null`, c.Name}, c.Args...), pw + "\n", pw
}

// isSudoFailure 接收 stderr（标准错误文本），返回是否为认证失败，无错误。
func isSudoFailure(stderr string) bool {
	s := strings.ToLower(stderr)
	return strings.Contains(s, "a password is required") ||
		strings.Contains(s, "incorrect password") ||
		strings.Contains(s, "sorry, try again") ||
		strings.Contains(s, "no tty present") ||
		strings.Contains(s, "a terminal is required")
}

// Run 接收 ctx（命令上下文）与 c（命令参数），返回标准输出和启动或执行错误。没有截止时间时限制执行时长。
func (r *execRunner) Run(ctx context.Context, c Cmd) ([]byte, error) {
	name, args, stdin, pw, err := r.prepare(ctx, c)
	if err != nil {
		return nil, err
	}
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
	err = cmd.Run()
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

// streamReader 将进程生命周期绑定到输出流，避免关闭面板后进程继续占用管道。
type streamReader struct {
	io.Reader
	cmd    *exec.Cmd
	cancel context.CancelFunc
	pw     *io.PipeWriter
}

// Close 无参数，取消执行并关闭写端，重复关闭不返回额外错误。
func (s *streamReader) Close() error {
	s.cancel()
	_ = s.pw.Close()
	return nil
}

// Stream 接收 ctx（命令上下文）与 c（命令参数），返回由调用者关闭的合并输出流或启动错误，取消时终止进程组。
func (r *execRunner) Stream(ctx context.Context, c Cmd) (io.ReadCloser, error) {
	name, args, stdin, _, err := r.prepare(ctx, c)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// 无参数，结束整个进程组，返回系统终止错误，避免遗留子进程持有输出管道。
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
	// 无参数、无返回值。后台回收进程，退出错误随管道交付给读取方。
	go func() {
		err := cmd.Wait()
		_ = pw.CloseWithError(err)
	}()
	return &streamReader{Reader: pr, cmd: cmd, cancel: cancel, pw: pw}, nil
}
