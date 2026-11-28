package sshkit

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type Client struct {
	host        *store.Host
	client      *ssh.Client
	jumpClients []*ssh.Client
}

func Dial(host *store.Host) (*Client, error) {
	return DialContext(context.Background(), host, 12*time.Second)
}

func DialContext(ctx context.Context, host *store.Host, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 12 * time.Second
	}

	var opened []*ssh.Client
	closeOpened := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}

	var prev *ssh.Client
	for _, hop := range host.JumpChain {
		if hop == nil {
			continue
		}
		hopClient, err := dialHopSSH(ctx, hop, prev, timeout)
		if err != nil {
			closeOpened()
			return nil, fmt.Errorf("跳板机 [%s] 连接失败: %w", hop.Name, err)
		}
		opened = append(opened, hopClient)
		prev = hopClient
	}

	targetClient, err := dialHopSSH(ctx, host, prev, timeout)
	if err != nil {
		closeOpened()
		if len(host.JumpChain) > 0 {
			lastHop := host.JumpChain[len(host.JumpChain)-1]
			return nil, fmt.Errorf("经跳板机 [%s] 连接目标失败: %w", lastHop.Name, err)
		}
		return nil, err
	}

	return &Client{
		host:        host,
		client:      targetClient,
		jumpClients: opened,
	}, nil
}

// dialRawTCP is overridable in unit tests to run full SSH jump-host handshakes over in-memory net.Pipe().
var dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "tcp", addr)
}

func dialHopSSH(ctx context.Context, host *store.Host, via *ssh.Client, timeout time.Duration) (*ssh.Client, error) {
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
		rawConn, err = dialRawTCP(ctx, addr, timeout)
		if err != nil {
			return nil, fmt.Errorf("SSH 连接 %s 失败: %w", addr, err)
		}
	} else {
		rawConn, err = dialViaJump(ctx, via, addr, timeout)
		if err != nil {
			return nil, fmt.Errorf("SSH 隧道连接 %s 失败: %w", addr, err)
		}
	}

	// Enforce deadline during SSH handshake so dead tunnels never hang
	_ = rawConn.SetDeadline(time.Now().Add(timeout))
	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("SSH 认证 %s@%s 失败: %w", host.Username, addr, err)
	}
	_ = rawConn.SetDeadline(time.Time{})

	return ssh.NewClient(sshConn, chans, reqs), nil
}

// buildHostKeyCallback implements Trust-On-First-Use (TOFU) SSH host key verification.
// On first connection (HostKeyFP == ""), it records the SHA256 fingerprint via SaveHostKeyFP if available.
// On subsequent connections, any fingerprint mismatch aborts the handshake with a clear security warning.
func buildHostKeyCallback(host *store.Host) ssh.HostKeyCallback {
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
			return fmt.Errorf("SSH 主机公钥指纹不匹配（可能重装过系统或存在中间人风险）！预期 %s，实际 %s；若确认安全请在「机器管理」点击「重置指纹」", expected, fp)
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

func buildAuthMethods(host *store.Host) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	switch host.AuthType {
	case "key_file":
		keyPath := expandHome(host.KeyPath)
		pemBytes, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("读取私钥文件 %s 失败: %w", keyPath, err)
		}
		signer, err := parsePrivateKey(pemBytes, host.Password)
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

func parsePrivateKey(pemBytes []byte, passphrase string) (ssh.Signer, error) {
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(passphrase))
	}
	return ssh.ParsePrivateKey(pemBytes)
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
	return firstErr
}

func (c *Client) Host() *store.Host {
	return c.host
}

// Run executes a non-privileged command and returns combined output.
func (c *Client) Run(cmd string) (string, error) {
	sess, err := c.client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}

// RunSudo executes a bash script with sudo privilege escalation using stored sudo password via stdin.
// If the login user is already root, runs directly without sudo.
func (c *Client) RunSudo(script string) (string, error) {
	return c.RunSudoStream(context.Background(), script, nil)
}

// RunSudoStream runs a bash script under sudo and streams stdout/stderr lines in real time.
func (c *Client) RunSudoStream(ctx context.Context, script string, onLine func(line string)) (string, error) {
	sess, err := c.client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	isRoot := c.host.Username == "root"
	sudoPass := c.host.EffectiveSudoPassword()

	var fullCmd string
	var stdinBuf bytes.Buffer
	if isRoot {
		fullCmd = "bash -s"
		stdinBuf.WriteString(script)
	} else {
		// Read sudo password from stdin first line via sudo -S -p '', then run bash with escaped command.
		// Using base64 avoids every shell quoting/escaping edge case!
		b64 := encodeBase64(script)
		if sudoPass != "" {
			stdinBuf.WriteString(sudoPass)
			stdinBuf.WriteByte('\n')
			fullCmd = fmt.Sprintf("sudo -S -p '' bash -c 'eval \"$(echo %s | base64 -d)\"'", b64)
		} else {
			fullCmd = fmt.Sprintf("sudo -n bash -c 'eval \"$(echo %s | base64 -d)\"'", b64)
		}
	}

	sess.Stdin = &stdinBuf
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := sess.Start(fullCmd); err != nil {
		return "", err
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Signal(ssh.SIGTERM)
			_ = sess.Close()
		case <-done:
		}
	}()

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

	waitErr := sess.Wait()
	close(done)
	return combined.String(), waitErr
}

// RunStream executes a regular shell command and streams lines until ctx is cancelled or command exits.
func (c *Client) RunStream(ctx context.Context, cmd string, onLine func(line string)) error {
	sess, err := c.client.NewSession()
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

	if err := sess.Start(cmd); err != nil {
		return err
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Signal(ssh.SIGTERM)
			_ = sess.Close()
		case <-done:
		}
	}()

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
	err = sess.Wait()
	close(done)
	return err
}

// UploadFile transfers a local file over SFTP to a user-writable remote staging path with live progress callbacks.
func (c *Client) UploadFile(localPath, remotePath string, onProgress func(sent, total int64)) error {
	sftpClient, err := sftp.NewClient(c.client)
	if err != nil {
		return fmt.Errorf("打开 SFTP 失败: %w", err)
	}
	defer sftpClient.Close()

	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()

	st, err := src.Stat()
	if err != nil {
		return err
	}
	total := st.Size()

	remoteDir := filepath.ToSlash(filepath.Dir(remotePath))
	if err := sftpClient.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("创建远端临时目录 %s 失败: %w", remoteDir, err)
	}

	dst, err := sftpClient.Create(remotePath)
	if err != nil {
		return fmt.Errorf("创建远端文件 %s 失败: %w", remotePath, err)
	}
	defer dst.Close()

	buf := make([]byte, 64*1024)
	var sent int64
	lastReport := time.Now()
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			sent += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 150*time.Millisecond || sent == total) {
				onProgress(sent, total)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if onProgress != nil {
		onProgress(total, total)
	}
	return nil
}

// WriteRemoteFileSudo safely writes text content to any privileged path via base64 + sudo.
func (c *Client) WriteRemoteFileSudo(remotePath, content string, mode string) error {
	if mode == "" {
		mode = "0644"
	}
	b64 := encodeBase64(content)
	dir := filepath.ToSlash(filepath.Dir(remotePath))
	script := fmt.Sprintf(
		"set -e\nmkdir -p %s\necho %s | base64 -d > %s\nchmod %s %s\n",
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
// without echoing the base64 password onto the terminal screen.
func (p *PTYSession) ElevateRoot() error {
	if p.client.host.Username == "root" {
		return nil
	}
	pass := p.client.host.EffectiveSudoPassword()
	if pass == "" {
		_, err := p.Stdin.Write([]byte(" sudo -i\n"))
		return err
	}
	// Step 1: Disable terminal echo first (contains zero secrets).
	if _, err := p.Stdin.Write([]byte(" stty -echo\n")); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)
	// Step 2: While echo is off, validate sudo credential from stdin, restore echo, and enter interactive root shell.
	b64Pass := encodeBase64(pass)
	cmd := fmt.Sprintf(" echo %s | base64 -d | sudo -S -p '' -v && stty echo && sudo -i || stty echo\n", b64Pass)
	_, err := p.Stdin.Write([]byte(cmd))
	return err
}

func (p *PTYSession) Close() error {
	return p.Session.Close()
}

func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func encodeBase64(s string) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	src := []byte(s)
	var out strings.Builder
	out.Grow(((len(src) + 2) / 3) * 4)
	for i := 0; i < len(src); i += 3 {
		var b0, b1, b2 byte
		b0 = src[i]
		rem := len(src) - i
		if rem > 1 {
			b1 = src[i+1]
		}
		if rem > 2 {
			b2 = src[i+2]
		}
		out.WriteByte(table[b0>>2])
		out.WriteByte(table[((b0&0x03)<<4)|(b1>>4)])
		if rem > 1 {
			out.WriteByte(table[((b1&0x0f)<<2)|(b2>>6)])
		} else {
			out.WriteByte('=')
		}
		if rem > 2 {
			out.WriteByte(table[b2&0x3f])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}
