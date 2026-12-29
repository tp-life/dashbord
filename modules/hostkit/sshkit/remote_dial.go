package sshkit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"dashbord/modules/hostkit/model"
)

// HostKeyChangedError 表示远端 SSH 主机公钥指纹与本地信任记录不一致。
type HostKeyChangedError struct {
	Expected string
	Actual   string
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("SSH 主机公钥指纹已变化（预期 %s，实际 %s），已阻断连接，请重新核验身份", e.Expected, e.Actual)
}

// StrictDialOptions 控制单次严格认证 SSH 拨号。
// 与普通主机拨号不同，此处禁止在认证失败后静默降级或自动轮试多种凭据，
// 并支持 Tailscale SSH 身份复核链接捕获与已验证跳板隧道。
type StrictDialOptions struct {
	Host             string
	Port             int
	Username         string
	AuthType         string // tailscale_ssh | password | key_file | managed_key | key_content
	Password         string
	KeyPath          string
	KeyContent       string
	KeyPassphrase    string
	ExpectedHostKey  string // 非空时必须完全匹配；为空且 RequireKnownHost=false 时回传首次指纹
	RequireKnownHost bool
	OnFirstHostKey   func(fp string)
	OnCheckURL       func(authURL string) // Tailscale SSH check 模式回调复核链接，仅交付给当前发起者
	JumpChain        []*model.Host        // 经由已验证跳板机（如远端 Tailscale 执行主机）拨号，不可达即失败，禁止回退直连
	ViaProxy         bool
	Timeout          time.Duration
}

var tailscaleCheckURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// DialStrict 执行单次严格认证 SSH 连接。
// 参数 ctx 控制拨号与复核等待取消；opts 指定目标地址、单一认证方式和主机指纹策略。
// 返回已建立的 *Client、对端主机指纹以及错误（指纹不匹配时返回 *HostKeyChangedError）。
func DialStrict(ctx context.Context, opts StrictDialOptions) (*Client, string, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	port := opts.Port
	if port <= 0 {
		port = 22
	}
	targetHost := strings.TrimSpace(opts.Host)
	if targetHost == "" {
		return nil, "", errors.New("目标地址不能为空")
	}
	user := strings.TrimSpace(opts.Username)
	if user == "" {
		return nil, "", errors.New("登录用户名不能为空")
	}

	var (
		opened   []*ssh.Client
		actualFP string
		fpMu     sync.Mutex
	)
	closeOpened := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}

	var prev *ssh.Client
	for _, hop := range opts.JumpChain {
		if hop == nil {
			continue
		}
		hopClient, err := dialHopSSH(ctx, hop, prev, timeout, opts.ViaProxy && prev == nil)
		if err != nil {
			closeOpened()
			return nil, "", fmt.Errorf("跳板机 [%s] 连接失败（禁止静默回退直连）: %w", hop.Name, err)
		}
		opened = append(opened, hopClient)
		prev = hopClient
	}

	methods, err := buildStrictAuthMethods(opts)
	if err != nil {
		closeOpened()
		return nil, "", err
	}

	addr := net.JoinHostPort(targetHost, fmt.Sprintf("%d", port))
	var rawConn net.Conn
	if prev == nil {
		rawConn, err = dialFirstHop(ctx, addr, opts.ViaProxy, timeout)
		if err != nil {
			closeOpened()
			return nil, "", fmt.Errorf("SSH 连接 %s 失败: %w%s", addr, err, refusedHint(err))
		}
	} else {
		rawConn, err = dialViaJump(ctx, prev, addr, timeout)
		if err != nil {
			closeOpened()
			return nil, "", fmt.Errorf("经跳板机连接 %s 失败: %w%s", addr, err, refusedHint(err))
		}
	}

	// 取消或超时立即关闭底层连接，避免 Tailscale SSH check 模式无限等待。
	stopCancel := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = rawConn.Close()
		case <-stopCancel:
		}
	}()

	handshakeTimeout := timeout
	if opts.AuthType == "tailscale_ssh" && handshakeTimeout < 2*time.Minute {
		// Tailscale SSH check 模式需等待用户在浏览器完成身份复核，由 ctx 取消提前释放。
		handshakeTimeout = 2 * time.Minute
	}
	_ = rawConn.SetDeadline(time.Now().Add(handshakeTimeout))

	cfg := &ssh.ClientConfig{
		User:    user,
		Auth:    methods,
		Timeout: handshakeTimeout,
		BannerCallback: func(message string) error {
			if opts.OnCheckURL != nil {
				if u := extractCheckURL(message); u != "" {
					opts.OnCheckURL(u)
				}
			}
			return nil
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			fpMu.Lock()
			actualFP = fp
			fpMu.Unlock()
			expected := strings.TrimSpace(opts.ExpectedHostKey)
			if expected == "" {
				if opts.RequireKnownHost {
					return &HostKeyChangedError{Expected: "(未核验)", Actual: fp}
				}
				if opts.OnFirstHostKey != nil {
					opts.OnFirstHostKey(fp)
				}
				return nil
			}
			if fp != expected {
				return &HostKeyChangedError{Expected: expected, Actual: fp}
			}
			return nil
		},
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	close(stopCancel)
	if err != nil {
		_ = rawConn.Close()
		closeOpened()
		var hkErr *HostKeyChangedError
		if errors.As(err, &hkErr) {
			return nil, hkErr.Actual, hkErr
		}
		if ctx.Err() != nil {
			return nil, actualFP, ctx.Err()
		}
		return nil, actualFP, fmt.Errorf("SSH 认证 %s@%s 失败: %w", user, addr, err)
	}
	_ = rawConn.SetDeadline(time.Time{})

	pseudoHost := &model.Host{
		Name:     targetHost,
		Host:     targetHost,
		Port:     port,
		Username: user,
		AuthType: opts.AuthType,
	}
	return &Client{
		host:        pseudoHost,
		client:      ssh.NewClient(sshConn, chans, reqs),
		jumpClients: opened,
	}, actualFP, nil
}

func buildStrictAuthMethods(opts StrictDialOptions) ([]ssh.AuthMethod, error) {
	switch opts.AuthType {
	case "tailscale_ssh":
		// Tailscale SSH 通过 Tailnet 节点身份完成认证；check 模式会通过 banner 或 keyboard-interactive
		// 提示浏览器复核链接，绝不附带密码或私钥以免静默轮试其他凭据。
		return []ssh.AuthMethod{
			ssh.KeyboardInteractive(func(_, instruction string, questions []string, _ []bool) ([]string, error) {
				if opts.OnCheckURL != nil {
					if u := extractCheckURL(instruction); u != "" {
						opts.OnCheckURL(u)
					} else {
						for _, q := range questions {
							if u := extractCheckURL(q); u != "" {
								opts.OnCheckURL(u)
								break
							}
						}
					}
				}
				return make([]string, len(questions)), nil
			}),
		}, nil
	case "password":
		if opts.Password == "" {
			return nil, errors.New("密码认证需要提供登录密码")
		}
		return []ssh.AuthMethod{
			ssh.Password(opts.Password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = opts.Password
				}
				return answers, nil
			}),
		}, nil
	case "key_file":
		if strings.TrimSpace(opts.KeyPath) == "" {
			return nil, errors.New("本机私钥认证需要指定私钥路径")
		}
		keyPath := expandHome(strings.TrimSpace(opts.KeyPath))
		pemBytes, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("读取私钥文件 %s 失败: %w", keyPath, err)
		}
		signer, err := parsePrivateKey(pemBytes, opts.KeyPassphrase)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	case "managed_key", "key_content":
		if strings.TrimSpace(opts.KeyContent) == "" {
			return nil, errors.New("私钥内容为空，请重新选择或提供私钥")
		}
		signer, err := parsePrivateKey([]byte(opts.KeyContent), opts.KeyPassphrase)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		return nil, fmt.Errorf("不支持的 SSH 认证方式: %s", opts.AuthType)
	}
}

func extractCheckURL(text string) string {
	for _, m := range tailscaleCheckURLRe.FindAllString(text, -1) {
		trimmed := strings.TrimRight(m, ".,;)]")
		if strings.Contains(trimmed, "tailscale") || strings.Contains(trimmed, "/a/") || strings.Contains(trimmed, "login") || strings.Contains(trimmed, "check") {
			return trimmed
		}
	}
	return ""
}

// DialTCP 通过当前已建立的 SSH 连接建立到远端 addr 的 TCP 隧道（用于跳板连接 VNC、RDP 或远端 guacd）。
func (c *Client) DialTCP(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH 连接尚未建立")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return dialViaJump(ctx, c.client, addr, timeout)
}

// OpenPTYCommand 打开交互式 PTY 并直接运行指定命令（例如 tmux attach-session），命令为空则启动登录 Shell。
func (c *Client) OpenPTYCommand(cols, rows int, command string) (*PTYSession, error) {
	if strings.TrimSpace(command) == "" {
		return c.OpenPTY(cols, rows)
	}
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 36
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
	if err := sess.Start(command); err != nil {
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
