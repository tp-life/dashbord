// SSH 客户端按给定的完整跳板链连接目标，建立连接前检查显式指定的跳板引用。
package sshkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"dashbord/modules/hostkit/model"
)

type Client struct {
	host          *model.Host
	client        *ssh.Client
	jumpClients   []*ssh.Client
	keepaliveStop chan struct{}
	closeOnce     sync.Once
}

func Dial(host *model.Host) (*Client, error) {
	return DialContext(context.Background(), host, 12*time.Second)
}

// DialContext 接收 ctx（context.Context，取消信号）、host（*model.Host，目标及跳板）和 timeout（time.Duration，连接超时）。
// 返回 SSH 客户端或链路、拨号、认证错误。任一跳失败都释放已建立的连接，禁止跳过缺失的跳板。
func DialContext(ctx context.Context, host *model.Host, timeout time.Duration) (*Client, error) {
	if host == nil {
		return nil, errors.New("缺少 SSH 目标")
	}
	// 调用方可直接提供显式链。若还指定了跳板标识，必须从目标逐层匹配到最外层，避免残缺快照直连。
	required := host.JumpHostID
	for i := len(host.JumpChain) - 1; i >= 0; i-- {
		hop := host.JumpChain[i]
		if hop == nil || (required != "" && hop.ID != required) {
			return nil, errors.New("SSH 跳板链与目标配置不一致")
		}
		required = hop.JumpHostID
	}
	if required != "" {
		return nil, errors.New("SSH 跳板链不完整，已停止连接")
	}
	if timeout <= 0 {
		timeout = 12 * time.Second
	}

	var opened []*ssh.Client
	// closeOpened 无参数与返回值，按相反顺序释放中间连接，关闭错误不覆盖最初的拨号错误。
	closeOpened := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}

	// 目标的代理设置只影响首次 TCP 拨号，后续各跳通过已建立的 SSH 隧道连接。
	viaProxy := host.ViaProxy
	var prev *ssh.Client
	for _, hop := range host.JumpChain {
		hopClient, err := dialHopSSH(ctx, hop, prev, timeout, viaProxy && prev == nil)
		if err != nil {
			closeOpened()
			return nil, fmt.Errorf("跳板机 [%s] 连接失败: %w", hop.Name, err)
		}
		opened = append(opened, hopClient)
		prev = hopClient
	}

	targetClient, err := dialHopSSH(ctx, host, prev, timeout, viaProxy && prev == nil)
	if err != nil {
		closeOpened()
		if len(host.JumpChain) > 0 {
			lastHop := host.JumpChain[len(host.JumpChain)-1]
			return nil, fmt.Errorf("经跳板机 [%s] 连接目标失败: %w", lastHop.Name, err)
		}
		return nil, err
	}

	cl := &Client{
		host:          host,
		client:        targetClient,
		jumpClients:   opened,
		keepaliveStop: make(chan struct{}),
	}
	go cl.keepaliveLoop()
	return cl, nil
}

// keepaliveLoop 定期发送 SSH 保活探测，防止长时间构建/打包后连接变成静默半开 TCP。
// 连续 3 次探测失败时主动关闭底层连接，使阻塞在读写上的会话立即返回错误。
func (c *Client) keepaliveLoop() {
	const (
		interval    = 20 * time.Second
		probeTimout = 10 * time.Second
		maxMissed   = 3
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case <-c.keepaliveStop:
			return
		case <-ticker.C:
			errCh := make(chan error, 1)
			go func() {
				_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
				errCh <- err
			}()
			timer := time.NewTimer(probeTimout)
			var err error
			select {
			case <-c.keepaliveStop:
				timer.Stop()
				return
			case err = <-errCh:
				timer.Stop()
			case <-timer.C:
				err = context.DeadlineExceeded
			}
			if err != nil {
				missed++
				if missed >= maxMissed {
					_ = c.Close()
					return
				}
			} else {
				missed = 0
			}
		}
	}
}

// dialRawTCP is overridable in unit tests to run full SSH jump-host handshakes over in-memory net.Pipe().
var dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "tcp", addr)
}

func dialHopSSH(ctx context.Context, host *model.Host, via *ssh.Client, timeout time.Duration, viaProxy bool) (*ssh.Client, error) {
	authMethods, err := buildAuthMethods(host)
	if err != nil {
		return nil, err
	}

	cfg := &ssh.ClientConfig{
		User:            host.Username,
		Auth:            authMethods,
		HostKeyCallback: buildHostKeyCallback(host),
		Timeout:         timeout,
	}

	port := host.Port
	if port <= 0 {
		port = 22
	}
	addr := net.JoinHostPort(host.Host, fmt.Sprintf("%d", port))

	var rawConn net.Conn
	if via == nil {
		rawConn, err = dialFirstHop(ctx, addr, viaProxy, timeout)
		if err != nil {
			return nil, fmt.Errorf("SSH 连接 %s 失败: %w%s", addr, err, refusedHint(err))
		}
	} else {
		rawConn, err = dialViaJump(ctx, via, addr, timeout)
		if err != nil {
			return nil, fmt.Errorf("SSH 隧道连接 %s 失败: %w%s", addr, err, refusedHint(err))
		}
	}

	// 同时通过 SetDeadline 与 context.AfterFunc 关闭连接，防止跳板隧道（不支持 SetDeadline）
	// 或用户主动取消时 ssh.NewClientConn 永久挂起。
	handshakeCtx, cancelHandshake := context.WithTimeout(ctx, timeout)
	defer cancelHandshake()
	_ = rawConn.SetDeadline(time.Now().Add(timeout))
	stopHandshake := context.AfterFunc(handshakeCtx, func() { _ = rawConn.Close() })
	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	stopHandshake()
	if err != nil {
		_ = rawConn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SSH 连接 %s@%s 已取消: %w", host.Username, addr, ctx.Err())
		}
		if handshakeCtx.Err() != nil {
			return nil, fmt.Errorf("SSH 握手 %s@%s 超时 (%s): %w", host.Username, addr, timeout, err)
		}
		return nil, fmt.Errorf("SSH 认证 %s@%s 失败: %w", host.Username, addr, err)
	}
	_ = rawConn.SetDeadline(time.Time{})

	return ssh.NewClient(sshConn, chans, reqs), nil
}

// buildHostKeyCallback implements Trust-On-First-Use (TOFU) SSH host key verification.
// On first connection (HostKeyFP == ""), it records the SHA256 fingerprint via SaveHostKeyFP if available.
// On subsequent connections, any fingerprint mismatch aborts the handshake with a clear security warning.
// refusedHint explains "connection refused": the machine answered, but nothing listens on the SSH
// port — most often macOS with 远程登录 off, or sshd not installed/started.
func refusedHint(err error) string {
	if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(strings.ToLower(err.Error()), "connection refused") {
		return "（网络已通，但目标机器的 SSH 端口没有服务在监听：macOS 请在 系统设置 → 通用 → 共享 中开启「远程登录」；Linux 请确认 sshd 已安装并启动，端口填写正确）"
	}
	return ""
}

func buildHostKeyCallback(host *model.Host) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		expected := strings.TrimSpace(host.HostKeyFP)
		if expected == "" {
			host.HostKeyFP = fp
			if host.SaveHostKeyFP != nil {
				_ = host.SaveHostKeyFP(fp)
			}
			return nil
		}
		if fp != expected {
			return fmt.Errorf("SSH 主机公钥指纹不匹配（可能重装过系统或存在中间人风险）！预期 %s，实际 %s；若确认安全请在「项目 · 机器」点击「重置指纹」", expected, fp)
		}
		return nil
	}
}

func dialViaJump(ctx context.Context, via *ssh.Client, addr string, timeout time.Duration) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type res struct {
		conn net.Conn
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := via.Dial("tcp", addr)
		ch <- res{conn: c, err: err}
	}()

	select {
	case <-dialCtx.Done():
		go func() {
			r := <-ch
			if r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, dialCtx.Err()
	case r := <-ch:
		return r.conn, r.err
	}
}

func buildAuthMethods(host *model.Host) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	switch host.AuthType {
	case "key_file":
		rawPath := host.KeyPath
		if strings.TrimSpace(host.LocalKeyPath) != "" {
			rawPath = host.LocalKeyPath
		}
		keyPath := expandHome(rawPath)
		pemBytes, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("读取私钥文件 %s 失败: %w", keyPath, err)
		}
		signer, err := parsePrivateKey(pemBytes, host.Password)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	case "managed_key":
		if strings.TrimSpace(host.KeyContent) == "" {
			return nil, errors.New("托管 SSH 密钥未加载或尚未同步凭据，请检查「SSH 密钥库」或同步设置中的「凭据加密同步」")
		}
		pass := host.ManagedKeyPassphrase
		if pass == "" {
			pass = host.Password
		}
		signer, err := parsePrivateKey([]byte(host.KeyContent), pass)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	case "key_content":
		signer, err := parsePrivateKey([]byte(host.KeyContent), host.Password)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	default:
		methods = append(methods, ssh.Password(host.Password))
		methods = append(methods, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = host.Password
			}
			return answers, nil
		}))
	}
	return methods, nil
}

// parsePrivateKey uses the passphrase only when the key is actually encrypted, so a passphrase saved
// by mistake for an unencrypted key does not break the login.
func parsePrivateKey(pemBytes []byte, passphrase string) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(pemBytes)
	var missing *ssh.PassphraseMissingError
	if err == nil || !errors.As(err, &missing) {
		return signer, err
	}
	if passphrase == "" {
		return nil, errors.New("私钥已加密，请在机器设置中填写私钥口令")
	}
	signer, err = ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(passphrase))
	if err != nil && strings.Contains(err.Error(), "decryption password incorrect") {
		return nil, errors.New("私钥口令不正确")
	}
	return signer, err
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func (c *Client) Close() error {
	var firstErr error
	c.closeOnce.Do(func() {
		if c.keepaliveStop != nil {
			close(c.keepaliveStop)
		}
		if c.client != nil {
			if err := c.client.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		for i := len(c.jumpClients) - 1; i >= 0; i-- {
			if c.jumpClients[i] != nil {
				if err := c.jumpClients[i].Close(); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
	})
	return firstErr
}

// Host 无参数，返回当前目标的独立只读投影，未初始化时返回 nil，无错误。
// 会话可能交给其他受信模块。连接凭据、密钥路径、跳板链和写入主机指纹的回调只能由建连及提权逻辑使用。
func (c *Client) Host() *model.Host {
	h := c.host
	if h == nil {
		return nil
	}
	return &model.Host{ID: h.ID, Name: h.Name, Host: h.Host, Port: h.Port, Username: h.Username, HostKeyFP: h.HostKeyFP, OSInfo: h.OSInfo, OSFamily: h.OSFamily, Arch: h.Arch}
}

func (c *Client) IsLocal() bool {
	return false
}

// NewSFTPClient opens a pipelined SFTP subsystem channel over the existing SSH (or jump-host) connection
// with concurrent reads & writes enabled so transfers are not bottlenecked by 32 KiB stop-and-wait ACKs.
func (c *Client) NewSFTPClient() (*sftp.Client, error) {
	sc, err := sftp.NewClient(
		c.client,
		sftp.UseConcurrentWrites(true),
		sftp.UseConcurrentReads(true),
		sftp.MaxConcurrentRequestsPerFile(64),
	)
	if err != nil {
		return nil, fmt.Errorf("打开 SFTP 失败: %w", err)
	}
	return sc, nil
}

// newSessionContext 在 ctx 约束下打开 SSH 会话。底层连接半开或卡死时，ctx 取消/超时会立即返回而不永久阻塞。
func (c *Client) newSessionContext(ctx context.Context) (*ssh.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type res struct {
		sess *ssh.Session
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := c.client.NewSession()
		ch <- res{sess: s, err: err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			r := <-ch
			if r.sess != nil {
				_ = r.sess.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		return r.sess, r.err
	}
}

// Run executes a non-privileged command and returns combined output.
func (c *Client) Run(cmd string) (string, error) {
	return c.RunContext(context.Background(), cmd)
}

// RunContext 在 ctx 约束下执行非提权命令，超时或取消时主动关闭会话，防止半开连接永久卡住。
func (c *Client) RunContext(ctx context.Context, cmd string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := c.newSessionContext(ctx)
	if err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
	})
	defer func() {
		stop()
		_ = sess.Close()
	}()
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, runErr := sess.CombinedOutput(POSIX(cmd))
		done <- result{out: out, err: runErr}
	}()
	select {
	case r := <-done:
		if ctx.Err() != nil {
			return string(r.out), ctx.Err()
		}
		return string(r.out), r.err
	case <-ctx.Done():
		select {
		case r := <-done:
			return string(r.out), ctx.Err()
		case <-time.After(500 * time.Millisecond):
			return "", ctx.Err()
		}
	}
}

// RunPOSIXScript 接收 script（脚本文本），返回合并输出及建连或命令错误。沿用调用方管理连接的行为。
func (c *Client) RunPOSIXScript(script string) (string, error) {
	return c.RunPOSIXScriptContext(context.Background(), script)
}

// RunPOSIXScriptContext 接收 ctx（执行上下文）和 script（脚本文本），返回合并输出或取消、会话及命令错误。
// 同一 SSH 连接可能复用于其他检查，取消时只关闭本次会话。关闭操作只执行一次，不与回收路径重复发送。
func (c *Client) RunPOSIXScriptContext(ctx context.Context, script string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := c.newSessionContext(ctx)
	if err != nil {
		return "", err
	}
	// 使用关闭会话中断等待，命令返回后撤销回调，避免长期持有父上下文。
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer func() {
		if stop() {
			_ = sess.Close()
		}
	}()
	sess.Stdin = strings.NewReader(script)
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, runErr := sess.CombinedOutput("sh -s")
		done <- result{out: out, err: runErr}
	}()
	select {
	case r := <-done:
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return string(r.out), r.err
	case <-ctx.Done():
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
		return "", ctx.Err()
	}
}

// RunSudo executes a bash script with sudo privilege escalation using stored sudo password via stdin.
// If the login user is already root, runs directly without sudo.
func (c *Client) RunSudo(script string) (string, error) {
	return c.RunSudoStream(context.Background(), script, nil)
}

// stageRemoteScriptContext writes script into a fresh 0600 temp file owned by the login user and returns its path.
// The script travels over the session's stdin, so it is never subject to the kernel's per-argument
// length limit (MAX_ARG_STRLEN = 128 KiB) and never shows up in `ps` output on the remote host.
// Honors ctx cancellation/timeout so a half-open SSH connection cannot hang indefinitely.
func (c *Client) stageRemoteScriptContext(ctx context.Context, script string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := c.newSessionContext(ctx)
	if err != nil {
		return "", fmt.Errorf("上传远端脚本失败: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer func() {
		stop()
		_ = sess.Close()
	}()
	// The script deletes itself as its first action (bash keeps reading the already-open file),
	// so the file is gone as soon as it starts even if the session is killed mid-run.
	sess.Stdin = strings.NewReader("rm -f -- \"$0\"\n" + scriptPrelude + script)
	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	cmd := `umask 077 && f=$(mktemp "${TMPDIR:-/tmp}/dashbord-XXXXXXXXXX") && cat > "$f" && printf '%s' "$f"`
	runDone := make(chan error, 1)
	go func() {
		runDone <- sess.Run(POSIX(cmd))
	}()
	var runErr error
	select {
	case runErr = <-runDone:
	case <-ctx.Done():
		select {
		case <-runDone:
		case <-time.After(500 * time.Millisecond):
		}
		return "", fmt.Errorf("上传远端脚本超时或已取消: %w", ctx.Err())
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("上传远端脚本超时或已取消: %w", ctx.Err())
		}
		return "", fmt.Errorf("上传远端脚本失败: %w (%s)", runErr, strings.TrimSpace(stderr.String()))
	}
	remotePath := strings.TrimSpace(stdout.String())
	if remotePath == "" {
		return "", fmt.Errorf("上传远端脚本失败: 未返回临时文件路径")
	}
	return remotePath, nil
}

// scriptPrelude is prepended to every staged script. It is a no-op on a typical Linux server and makes macOS
// targets usable: non-interactive SSH on a Mac only has /usr/bin:/bin:/usr/sbin:/sbin on PATH, so Homebrew
// tools (caddy, docker, node, uv) would be invisible, and colima / OrbStack / Docker Desktop expose their Docker
// socket inside the login user's home rather than at /var/run/docker.sock.
const scriptPrelude = `export PATH="$PATH:/usr/local/sbin:/usr/local/bin:/opt/homebrew/sbin:/opt/homebrew/bin:/Applications/Tailscale.app/Contents/MacOS"
if [ -z "${DOCKER_HOST:-}" ] && [ ! -S /var/run/docker.sock ] && [ -n "${SUDO_USER:-$USER}" ] && [ -d /Users ]; then
  for __s in "/Users/${SUDO_USER:-$USER}/.colima/default/docker.sock" "/Users/${SUDO_USER:-$USER}/.orbstack/run/docker.sock" "/Users/${SUDO_USER:-$USER}/.docker/run/docker.sock"; do
    if [ -S "$__s" ]; then export DOCKER_HOST="unix://$__s"; break; fi
  done
  unset __s
fi
`

// RunSudoStream runs a bash script under sudo and streams stdout/stderr lines in real time.
func (c *Client) RunSudoStream(ctx context.Context, script string, onLine func(line string)) (string, error) {
	combined, _, _, err := c.runSudo(ctx, script, onLine)
	return combined, err
}

// RunSudoStdout executes a bash script under sudo and returns stdout and stderr separately,
// preventing sudo/PAM/locale warnings on stderr from corrupting structured stdout protocols.
func (c *Client) RunSudoStdout(ctx context.Context, script string) (string, string, error) {
	_, stdout, stderr, err := c.runSudo(ctx, script, nil)
	return stdout, stderr, err
}

func (c *Client) runSudo(ctx context.Context, script string, onLine func(line string)) (string, string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", "", "", err
	}
	scriptPath, err := c.stageRemoteScriptContext(ctx, script)
	if err != nil {
		return "", "", "", err
	}

	sess, err := c.newSessionContext(ctx)
	if err != nil {
		return "", "", "", err
	}
	defer sess.Close()

	isRoot := c.host.Username == "root"
	sudoPass := c.host.EffectiveSudoPassword()

	qPath := ShellQuote(scriptPath)
	var fullCmd string
	var stdinBuf bytes.Buffer
	switch {
	case isRoot:
		fullCmd = fmt.Sprintf("bash %s </dev/null", qPath)
	case sudoPass != "":
		// sudo -S reads the password from the first stdin line. The script itself gets /dev/null as stdin,
		// so the password can never leak into it when sudo skips the prompt (cached credentials / NOPASSWD).
		stdinBuf.WriteString(sudoPass)
		stdinBuf.WriteByte('\n')
		fullCmd = fmt.Sprintf(`sudo -S -p '' bash -c 'exec bash "$1" </dev/null' _ %s`, qPath)
	default:
		fullCmd = fmt.Sprintf("sudo -n bash %s </dev/null", qPath)
	}
	// Remove the staged file if sudo/bash never got to run it (the script normally deletes itself).
	fullCmd = fmt.Sprintf("%s; rc=$?; rm -f %s; exit $rc", fullCmd, qPath)

	sess.Stdin = &stdinBuf
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return "", "", "", err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return "", "", "", err
	}

	if err := sess.Start(POSIX(fullCmd)); err != nil {
		return "", "", "", err
	}

	stop := context.AfterFunc(ctx, func() {
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
	})
	defer stop()

	var mu sync.Mutex
	var combined, stdoutBuf, stderrBuf strings.Builder
	var wg sync.WaitGroup

	readPipe := func(r io.Reader, dst *strings.Builder) {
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
			dst.WriteString(line)
			dst.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		}
	}

	wg.Add(2)
	go readPipe(stdout, &stdoutBuf)
	go readPipe(stderr, &stderrBuf)

	waitDone := make(chan error, 1)
	go func() {
		wg.Wait()
		waitDone <- sess.Wait()
	}()

	select {
	case waitErr := <-waitDone:
		mu.Lock()
		allOut, stdOut, stdErr := combined.String(), stdoutBuf.String(), stderrBuf.String()
		mu.Unlock()
		if ctx.Err() != nil {
			return allOut, stdOut, stdErr, ctx.Err()
		}
		return allOut, stdOut, stdErr, waitErr
	case <-ctx.Done():
		// 给予短暂宽限收集关闭前的尾行，若远端半开连接或子进程占用 stdout 不退出，不再无限阻塞。
		select {
		case <-waitDone:
		case <-time.After(500 * time.Millisecond):
		}
		mu.Lock()
		allOut, stdOut, stdErr := combined.String(), stdoutBuf.String(), stderrBuf.String()
		mu.Unlock()
		return allOut, stdOut, stdErr, ctx.Err()
	}
}

// RunStream executes a regular shell command and streams lines until ctx is cancelled or command exits.
func (c *Client) RunStream(ctx context.Context, cmd string, onLine func(line string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := c.newSessionContext(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return err
	}

	if err := sess.Start(POSIX(cmd)); err != nil {
		return err
	}

	stop := context.AfterFunc(ctx, func() {
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
	})
	defer stop()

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

	waitDone := make(chan error, 1)
	go func() {
		wg.Wait()
		waitDone <- sess.Wait()
	}()
	select {
	case err = <-waitDone:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	case <-ctx.Done():
		select {
		case <-waitDone:
		case <-time.After(500 * time.Millisecond):
		}
		return ctx.Err()
	}
}

type onlyReader struct {
	io.Reader
}

// StreamReaderToRemoteFile streams raw bytes directly over an SSH exec stdin channel into a temporary
// file on the remote host and atomically renames it into place, bypassing SFTP's 32 KiB packet framing.
func (c *Client) StreamReaderToRemoteFile(
	ctx context.Context,
	r io.Reader,
	total int64,
	remotePath string,
	mode string,
	onProgress func(sent, total int64),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if mode == "" {
		mode = "0644"
	}
	sess, err := c.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()

	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	sess.Stderr = &stderr

	remoteDir := filepath.ToSlash(filepath.Dir(remotePath))
	script := fmt.Sprintf(`set -e
dir=%s
dst=%s
mkdir -p "$dir"
tmp="$dst.dashbord-up-$$"
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
chmod %s "$tmp" 2>/dev/null || true
mv -f "$tmp" "$dst"
trap - EXIT
`, ShellQuote(remoteDir), ShellQuote(remotePath), ShellQuote(mode))

	if err := sess.Start(POSIX(script)); err != nil {
		return err
	}

	stop := context.AfterFunc(ctx, func() {
		_ = stdin.Close()
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
	})
	defer stop()

	pr := &progressReader{r: r, total: total, onProgress: onProgress}
	buf := make([]byte, 256*1024)
	_, copyErr := io.CopyBuffer(stdin, pr, buf)
	closeErr := stdin.Close()
	waitErr := sess.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if copyErr != nil {
		return fmt.Errorf("SSH 流式传输失败: %w (%s)", copyErr, strings.TrimSpace(stderr.String()))
	}
	if closeErr != nil {
		return closeErr
	}
	if waitErr != nil {
		return fmt.Errorf("远端写入文件 %s 失败: %w (%s)", remotePath, waitErr, strings.TrimSpace(stderr.String()))
	}
	if onProgress != nil && total > 0 {
		onProgress(total, total)
	}
	return nil
}

// UploadFile transfers a local file to a user-writable remote path with live progress callbacks.
// It prefers raw SSH stdin streaming (full TCP/SSH window line-rate without 32 KiB SFTP packet round-trips)
// and automatically falls back to pipelined concurrent SFTP if the remote login shell restricts sh/cat.
func (c *Client) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	st, err := src.Stat()
	if err != nil {
		_ = src.Close()
		return err
	}
	total := st.Size()

	streamErr := c.StreamReaderToRemoteFile(ctx, src, total, remotePath, "0644", onProgress)
	_ = src.Close()
	if streamErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	return c.uploadFileSFTP(ctx, localPath, remotePath, total, onProgress)
}

func (c *Client) uploadFileSFTP(ctx context.Context, localPath, remotePath string, total int64, onProgress func(sent, total int64)) error {
	sftpClient, err := c.NewSFTPClient()
	if err != nil {
		return err
	}
	defer sftpClient.Close()

	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()

	remoteDir := filepath.ToSlash(filepath.Dir(remotePath))
	if err := sftpClient.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("创建远端临时目录 %s 失败: %w", remoteDir, err)
	}

	dst, err := sftpClient.Create(remotePath)
	if err != nil {
		return fmt.Errorf("创建远端文件 %s 失败: %w", remotePath, err)
	}
	defer dst.Close()

	stop := context.AfterFunc(ctx, func() { _ = sftpClient.Close() })
	defer stop()

	pr := &progressReader{r: src, total: total, onProgress: onProgress}
	if _, err := dst.ReadFrom(onlyReader{Reader: pr}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := dst.Close(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("写入远端文件 %s 失败: %w", remotePath, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if onProgress != nil {
		onProgress(total, total)
	}
	return nil
}

type progressReader struct {
	r          io.Reader
	sent       int64
	total      int64
	lastReport time.Time
	onProgress func(sent, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.sent += int64(n)
	if p.onProgress != nil && n > 0 && time.Since(p.lastReport) >= 150*time.Millisecond {
		p.lastReport = time.Now()
		p.onProgress(p.sent, p.total)
	}
	return n, err
}

// WriteRemoteFileSudo safely writes text content to any privileged path via base64 + sudo.
func (c *Client) WriteRemoteFileSudo(remotePath, content string, mode string) error {
	if mode == "" {
		mode = "0644"
	}
	b64 := encodeBase64(content)
	dir := filepath.ToSlash(filepath.Dir(remotePath))
	script := fmt.Sprintf(
		"set -e\nmkdir -p %s\nprintf '%%s' %s | { base64 -d 2>/dev/null || base64 -D; } > %s\nchmod %s %s\n",
		ShellQuote(dir), ShellQuote(b64), ShellQuote(remotePath), ShellQuote(mode), ShellQuote(remotePath),
	)
	out, err := c.RunSudo(script)
	if err != nil {
		return fmt.Errorf("写入远端文件 %s 失败: %w (%s)", remotePath, err, strings.TrimSpace(out))
	}
	return nil
}

// ReadRemoteFile reads a remote file (trying sudo if needed).
func (c *Client) ReadRemoteFile(remotePath string) (string, error) {
	out, err := c.RunSudo(fmt.Sprintf("if [ -f %s ]; then cat %s; fi", ShellQuote(remotePath), ShellQuote(remotePath)))
	return out, err
}

// PTYSession wraps an interactive SSH shell for xterm.js WebSocket streaming.
type PTYSession struct {
	Session *ssh.Session
	Stdin   io.WriteCloser
	Stdout  io.Reader
	Stderr  io.Reader
	client  *Client
}

func (c *Client) OpenPTY(cols, rows int) (*PTYSession, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 32
	}
	sess, err := c.client.NewSession()
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sess.Close()
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		return nil, err
	}
	return &PTYSession{
		Session: sess,
		Stdin:   stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		client:  c,
	}, nil
}

func (p *PTYSession) Resize(cols, rows int) error {
	return p.Session.WindowChange(rows, cols)
}

// ElevateRoot triggers `sudo -i` inside the interactive PTY using the stored sudo password
// without echoing it onto the terminal screen.
func (p *PTYSession) ElevateRoot() error {
	if p.client.host.Username == "root" {
		return nil
	}
	pass := p.client.host.EffectiveSudoPassword()
	if pass == "" {
		_, err := p.Stdin.Write([]byte(" sudo -i\n"))
		return err
	}
	// The password is read by the shell builtin `read -s` (no echo) and piped through the builtin printf,
	// so it never appears on screen, in shell history or in the remote process list.
	if _, err := p.Stdin.Write([]byte(" read -rs __dbp; printf '%s\\n' \"$__dbp\" | sudo -S -p '' -v; unset __dbp; sudo -i\n")); err != nil {
		return err
	}
	time.Sleep(150 * time.Millisecond)
	_, err := p.Stdin.Write([]byte(pass + "\n"))
	return err
}

func (p *PTYSession) Close() error {
	return p.Session.Close()
}

// POSIX wraps a POSIX sh command line so it runs the same whatever the account's login shell is.
// SSH always hands the command to the login shell, and fish / csh reject sh syntax such as
// `f=$(...)` or `rc=$?`; `sh -c '<cmd>'` parses identically in sh, bash, zsh and fish.
func POSIX(cmd string) string { return "sh -c " + anyShellQuote(cmd) }

// anyShellQuote single-quotes s for both POSIX shells and fish. Inside single quotes fish still
// treats a backslash before ' or another backslash as an escape, so both characters are emitted
// outside the quotes, as "'" and "\\", which every one of these shells reads the same way.
func anyShellQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'':
			b.WriteString(`'"'"'`)
		case '\\':
			b.WriteString(`'"\\"'`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func encodeBase64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// WriteFile writes data to remotePath over SFTP as the login user, creating parent directories.
// A leading "~/" is relative to the login user's home directory. The content goes to a temporary
// file first and is renamed into place, so readers never see a half-written file.
func (c *Client) WriteFile(ctx context.Context, remotePath string, data []byte, mode os.FileMode) (string, error) {
	sc, err := sftp.NewClient(c.client)
	if err != nil {
		return "", fmt.Errorf("打开 SFTP 失败: %w", err)
	}
	defer sc.Close()
	stop := context.AfterFunc(ctx, func() { _ = sc.Close() })
	defer stop()

	p := strings.TrimSpace(remotePath)
	if p == "~" || p == "" {
		return "", errors.New("远端路径需要包含文件名")
	}
	if strings.HasPrefix(p, "~/") {
		home, err := sc.Getwd()
		if err != nil {
			return "", fmt.Errorf("获取远端家目录失败: %w", err)
		}
		p = strings.TrimSuffix(home, "/") + "/" + strings.TrimPrefix(p, "~/")
	}
	dir := filepath.ToSlash(filepath.Dir(p))
	if err := sc.MkdirAll(dir); err != nil {
		return p, fmt.Errorf("创建远端目录 %s 失败: %w", dir, err)
	}
	tmp := p + ".dashbord-tmp"
	f, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return p, fmt.Errorf("创建远端文件 %s 失败: %w", p, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = sc.Remove(tmp)
		return p, fmt.Errorf("写入远端文件 %s 失败: %w", p, err)
	}
	if err := f.Close(); err != nil {
		_ = sc.Remove(tmp)
		return p, fmt.Errorf("写入远端文件 %s 失败: %w", p, err)
	}
	_ = sc.Chmod(tmp, mode)
	if err := sc.PosixRename(tmp, p); err != nil {
		// Servers without the posix-rename extension refuse to overwrite with a plain rename.
		_ = sc.Remove(p)
		if err := sc.Rename(tmp, p); err != nil {
			_ = sc.Remove(tmp)
			return p, fmt.Errorf("替换远端文件 %s 失败: %w", p, err)
		}
	}
	if ctx.Err() != nil {
		return p, ctx.Err()
	}
	return p, nil
}
