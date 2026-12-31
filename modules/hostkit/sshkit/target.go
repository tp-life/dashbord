// 统一目标接口与本机执行适配器。远端认证与本机提权输入分别处理。
package sshkit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dashbord/modules/hostkit/internal/sudoinput"
	"dashbord/modules/hostkit/model"
)

// Target abstracts command and file execution across remote SSH hosts (*Client) and the local
// machine (*LocalClient), allowing deployer, svcmgr, caddy, and monitor to share a unified pipeline.
type Target interface {
	Host() *model.Host
	IsLocal() bool
	Run(cmd string) (string, error)
	RunStream(ctx context.Context, cmd string, onLine func(line string)) error
	RunSudo(script string) (string, error)
	RunSudoStream(ctx context.Context, script string, onLine func(line string)) (string, error)
	WriteRemoteFileSudo(remotePath, content, mode string) error
	ReadRemoteFile(remotePath string) (string, error)
	UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) error
	Close() error
}

// ConnectTarget returns a local execution client when host represents __local__, or dials SSH otherwise.
func ConnectTarget(ctx context.Context, host *model.Host, timeout time.Duration) (Target, error) {
	if host != nil && model.IsLocalHostID(host.ID) {
		return NewLocalClient(host), nil
	}
	return DialContext(ctx, host, timeout)
}

// LocalClient executes deployment, service, and file operations directly on the machine running Dashbord.
type LocalClient struct {
	host *model.Host
}

// NewLocalClient 接收 host（可空的本机目标），返回本机客户端，无错误。缺省目标只允许系统免密执行。
func NewLocalClient(host *model.Host) *LocalClient {
	if host == nil {
		host = model.LocalHost()
	}
	return &LocalClient{host: host}
}

func (c *LocalClient) Host() *model.Host { return c.host }
func (c *LocalClient) IsLocal() bool     { return true }
func (c *LocalClient) Close() error      { return nil }

func pickLocalBashOrSh() string {
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "/bin/sh"
}

const localUserPrelude = `export PATH="$HOME/Library/pnpm:$HOME/.local/share/pnpm:/opt/homebrew/sbin:/opt/homebrew/bin:/usr/local/sbin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin:$HOME/.cargo/bin:$PATH"
`

// ContextRunner 是可选的带上下文执行端口，供部署与巡检在不破坏既有 Target 合约的前提下施加超时和取消。
type ContextRunner interface {
	RunContext(ctx context.Context, cmd string) (string, error)
}

// SudoStdoutRunner 是可选的分流提权执行端口，将 stdout 与 stderr 严格分离，避免 sudo/shell 告警污染协议输出。
type SudoStdoutRunner interface {
	RunSudoStdout(ctx context.Context, script string) (stdout, stderr string, err error)
}

// RunTargetContext 优先经 ContextRunner 在 ctx 约束下执行非提权命令，自定义测试替身回退到 Target.Run。
func RunTargetContext(ctx context.Context, target Target, cmd string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if cr, ok := target.(ContextRunner); ok {
		return cr.RunContext(ctx, cmd)
	}
	return target.Run(cmd)
}

func (c *LocalClient) Run(cmdStr string) (string, error) {
	return c.RunContext(context.Background(), cmdStr)
}

func (c *LocalClient) RunContext(ctx context.Context, cmdStr string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sh := pickLocalBashOrSh()
	cmd := exec.CommandContext(ctx, sh, "-c", scriptPrelude+localUserPrelude+cmdStr)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (c *LocalClient) RunStream(ctx context.Context, cmdStr string, onLine func(line string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sh := pickLocalBashOrSh()
	cmd := exec.CommandContext(ctx, sh, "-c", scriptPrelude+localUserPrelude+cmdStr)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	readPipe := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			if onLine != nil {
				onLine(sc.Text())
			}
		}
	}
	wg.Add(2)
	go readPipe(stdout)
	go readPipe(stderr)
	wg.Wait()
	return cmd.Wait()
}

// RunSudo 接收 script（本机脚本文本），返回合并输出及认证或执行错误，不提供逐行回调。
func (c *LocalClient) RunSudo(script string) (string, error) {
	return c.RunSudoStream(context.Background(), script, nil)
}

// RunSudoStream 接收 ctx（执行上下文）、script（脚本）及 onLine（可空的逐行输出回调）。
// 返回脱敏的合并输出和认证、临时文件或进程错误。取消和拒绝授权时不重试。
func (c *LocalClient) RunSudoStream(ctx context.Context, script string, onLine func(line string)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sh := pickLocalBashOrSh()

	// 当前身份已满足权限要求，无需读取设备凭据。
	if os.Geteuid() == 0 {
		var combined strings.Builder
		var mu sync.Mutex
		err := c.RunStream(ctx, script, func(line string) {
			mu.Lock()
			combined.WriteString(line)
			combined.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		})
		return combined.String(), err
	}

	tmpFile, err := os.CreateTemp("", "dashbord-local-sudo-*")
	if err != nil {
		return "", err
	}
	scriptPath := tmpFile.Name()
	defer os.Remove(scriptPath)

	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if _, err := tmpFile.WriteString(scriptPrelude + script); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}

	sudoPass := ""
	if c.host != nil && c.host.LocalSudo != nil && model.IsLocalHostID(c.host.ID) {
		// 只在执行前请求本机输入。长时间的构建与文件准备期间不保存口令，撤权后不能回退到旧快照。
		sudoPass, err = sudoinput.Resolve(ctx, c.host.LocalSudo)
		if err != nil {
			return "", err
		}
	}
	// 即使传入包含远端登录字段的目标，也不能把 SSH 口令交给本机认证程序。

	var cmd *exec.Cmd
	var stdinBuf bytes.Buffer
	if sudoPass != "" {
		stdinBuf.WriteString(sudoPass)
		stdinBuf.WriteByte('\n')
		cmd = exec.CommandContext(ctx, "sudo", "-S", "-p", "", sh, "-c", `exec "`+sh+`" "$1" </dev/null`, "_", scriptPath)
		cmd.Stdin = &stdinBuf
	} else {
		cmd = exec.CommandContext(ctx, "sudo", "-n", sh, scriptPath)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	var mu sync.Mutex
	var combined strings.Builder
	var wg sync.WaitGroup
	readPipe := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if sudoPass != "" && strings.Contains(line, sudoPass) {
				line = strings.ReplaceAll(line, sudoPass, "***")
			}
			mu.Lock()
			combined.WriteString(line)
			combined.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		}
	}
	wg.Add(2)
	go readPipe(stdout)
	go readPipe(stderr)
	wg.Wait()

	waitErr := cmd.Wait()
	outStr := combined.String()
	if waitErr != nil && isSudoAuthError(outStr, sudoPass != "") {
		return outStr, fmt.Errorf("此操作需要本机管理员 (sudo) 权限：请在「本机服务 › 设置」中保存本机 sudo 密码，或改用免 sudo 的「本机托管进程」与用户目录 (~/.dashbord/apps/...): %w", waitErr)
	}
	return outStr, waitErr
}

func isSudoAuthError(out string, hadPass bool) bool {
	low := strings.ToLower(out)
	if !hadPass && (strings.Contains(low, "password is required") || strings.Contains(low, "no tty present") || strings.Contains(low, "terminal is required") || strings.Contains(low, "askpass")) {
		return true
	}
	return strings.Contains(low, "sorry, try again") || strings.Contains(low, "incorrect password") || strings.Contains(low, "authentication failure")
}

// IsLocalPathUserWritable reports whether targetPath (or its nearest existing parent directory) can be
// created/written directly by the current OS user without sudo privilege elevation.
func IsLocalPathUserWritable(targetPath string) bool {
	if os.Geteuid() == 0 {
		return true
	}
	p := filepath.Clean(model.ExpandLocalPath(targetPath))
	if p == "" || p == "." {
		return false
	}
	cur := p
	for {
		info, err := os.Stat(cur)
		if err == nil {
			checkDir := cur
			if !info.IsDir() {
				checkDir = filepath.Dir(cur)
			}
			f, createErr := os.CreateTemp(checkDir, ".dashbord-perm-*")
			if createErr != nil {
				return false
			}
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// LocalDockerNeedsSudo reports whether `docker info` fails for the current user and therefore needs sudo.
func LocalDockerNeedsSudo(client Target) bool {
	if client == nil || !client.IsLocal() || os.Geteuid() == 0 {
		return !client.IsLocal()
	}
	_, err := client.Run("command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1")
	return err != nil
}

func isPermErr(err error) bool {
	return os.IsPermission(err) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

// WriteRemoteFileSudo writes content to remotePath, preferring direct rootless file I/O when writable by
// the current user and escalating via sudo only when targeting root-owned system directories.
func (c *LocalClient) WriteRemoteFileSudo(remotePath, content, mode string) error {
	p := model.ExpandLocalPath(remotePath)
	if mode == "" {
		mode = "0644"
	}
	permUint, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		permUint = 0o644
	}
	fmode := os.FileMode(permUint)

	dir := filepath.Dir(p)
	if mkErr := os.MkdirAll(dir, 0o755); mkErr == nil {
		tmp := p + ".dashbord-tmp"
		if wErr := os.WriteFile(tmp, []byte(content), fmode); wErr == nil {
			_ = os.Chmod(tmp, fmode)
			if rErr := os.Rename(tmp, p); rErr == nil {
				return nil
			}
			_ = os.Remove(tmp)
		} else if !isPermErr(wErr) {
			return wErr
		}
	} else if !isPermErr(mkErr) {
		return mkErr
	}

	b64 := encodeBase64(content)
	script := fmt.Sprintf(
		"set -e\nmkdir -p %s\nprintf '%%s' %s | { base64 -d 2>/dev/null || base64 -D; } > %s\nchmod %s %s\n",
		ShellQuote(dir), ShellQuote(b64), ShellQuote(p), ShellQuote(mode), ShellQuote(p),
	)
	out, sErr := c.RunSudo(script)
	if sErr != nil {
		return fmt.Errorf("写入本机文件 %s 失败: %w (%s)", p, sErr, strings.TrimSpace(out))
	}
	return nil
}

func (c *LocalClient) ReadRemoteFile(remotePath string) (string, error) {
	p := model.ExpandLocalPath(remotePath)
	data, err := os.ReadFile(p)
	if err == nil {
		return string(data), nil
	}
	if os.IsNotExist(err) {
		return "", nil
	}
	if !isPermErr(err) {
		return "", err
	}
	return c.RunSudo(fmt.Sprintf("if [ -f %s ]; then cat %s; fi", ShellQuote(p), ShellQuote(p)))
}

func (c *LocalClient) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	srcPath := model.ExpandLocalPath(localPath)
	dstPath := model.ExpandLocalPath(remotePath)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	st, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	total := st.Size()
	// Fast hard-link when on the same filesystem, falling back to stream copy.
	if srcPath != dstPath {
		_ = os.Remove(dstPath)
		if err := os.Link(srcPath, dstPath); err == nil {
			if onProgress != nil {
				onProgress(total, total)
			}
			return nil
		}
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	if onProgress != nil {
		onProgress(total, total)
	}
	return dst.Close()
}
