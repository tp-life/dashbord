package sshkit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"dashbord/modules/hostkit/model"
)

func newTestSSHServerConfig(t *testing.T, expectedUser, expectedPass string) *ssh.ServerConfig {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == expectedUser && string(pass) == expectedPass {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("bad creds for %s", c.User())
		},
	}
	cfg.AddHostKey(signer)
	return cfg
}

// serveMockSSH serves an in-memory SSH server supporting both `exec` and `direct-tcpip` forwarding.
func serveMockSSH(conn net.Conn, cfg *ssh.ServerConfig, onExec func(cmd string) string, onForward func(destAddr string) (net.Conn, error)) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		switch newCh.ChannelType() {
		case "direct-tcpip":
			var payload struct {
				DestAddr string
				DestPort uint32
				OrigAddr string
				OrigPort uint32
			}
			if err := ssh.Unmarshal(newCh.ExtraData(), &payload); err != nil {
				_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			dest := net.JoinHostPort(payload.DestAddr, fmt.Sprintf("%d", payload.DestPort))
			if onForward == nil {
				_ = newCh.Reject(ssh.Prohibited, "forwarding disabled")
				continue
			}
			nextConn, err := onForward(dest)
			if err != nil {
				_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				_ = nextConn.Close()
				continue
			}
			go ssh.DiscardRequests(chReqs)
			go func() {
				defer ch.Close()
				defer nextConn.Close()
				go func() {
					_, _ = io.Copy(nextConn, ch)
				}()
				_, _ = io.Copy(ch, nextConn)
			}()

		case "session":
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer ch.Close()
				for req := range chReqs {
					if req.Type == "exec" {
						var execPayload struct{ Command string }
						_ = ssh.Unmarshal(req.Payload, &execPayload)
						_ = req.Reply(true, nil)
						if onExec != nil {
							_, _ = io.WriteString(ch, onExec(execPayload.Command))
						}
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						return
					}
					_ = req.Reply(false, nil)
				}
			}()

		default:
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

// bufferedPipe returns a pair of in-memory net.Conns with async buffered writes
// (unlike net.Pipe which is unbuffered and deadlocks when both SSH peers send kexinit simultaneously).
func bufferedPipe() (net.Conn, net.Conn) {
	c2s := make(chan []byte, 64)
	s2c := make(chan []byte, 64)
	done := make(chan struct{})
	var closeOnce sync.Once
	closeFn := func() { closeOnce.Do(func() { close(done) }) }
	return &memConn{r: s2c, w: c2s, done: done, closeFn: closeFn},
		&memConn{r: c2s, w: s2c, done: done, closeFn: closeFn}
}

type memConn struct {
	r, w    chan []byte
	buf     []byte
	done    chan struct{}
	closeFn func()
}

func (m *memConn) Read(p []byte) (int, error) {
	if len(m.buf) > 0 {
		n := copy(p, m.buf)
		m.buf = m.buf[n:]
		return n, nil
	}
	select {
	case data := <-m.r:
		n := copy(p, data)
		if n < len(data) {
			m.buf = append(m.buf[:0], data[n:]...)
		}
		return n, nil
	case <-m.done:
		return 0, io.EOF
	}
}

func (m *memConn) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	select {
	case <-m.done:
		return 0, io.ErrClosedPipe
	case m.w <- cp:
		return len(p), nil
	}
}

func (m *memConn) Close() error                     { m.closeFn(); return nil }
func (m *memConn) LocalAddr() net.Addr              { return dummyAddr("local") }
func (m *memConn) RemoteAddr() net.Addr             { return dummyAddr("remote") }
func (m *memConn) SetDeadline(time.Time) error      { return nil }
func (m *memConn) SetReadDeadline(time.Time) error  { return nil }
func (m *memConn) SetWriteDeadline(time.Time) error { return nil }

type dummyAddr string

func (d dummyAddr) Network() string { return "mem" }
func (d dummyAddr) String() string  { return string(d) }

func TestDialContextThroughJumpHostChain(t *testing.T) {
	bastionCfg := newTestSSHServerConfig(t, "jumpuser", "jumppass")
	targetCfg := newTestSSHServerConfig(t, "appuser", "apppass")

	var forwardedTo string
	origDial := dialRawTCP
	t.Cleanup(func() { dialRawTCP = origDial })

	dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		if addr != "bastion.internal:2222" {
			return nil, fmt.Errorf("unexpected direct dial to %s (should go via bastion)", addr)
		}
		clientEnd, serverEnd := bufferedPipe()
		go serveMockSSH(serverEnd, bastionCfg, nil, func(destAddr string) (net.Conn, error) {
			forwardedTo = destAddr
			if destAddr != "10.10.0.8:22" {
				return nil, fmt.Errorf("unexpected forward dest %s", destAddr)
			}
			tClient, tServer := bufferedPipe()
			go serveMockSSH(tServer, targetCfg, func(cmd string) string {
				return "target-ok:" + cmd + "\n"
			}, nil)
			return tClient, nil
		})
		return clientEnd, nil
	}

	bastion := &model.Host{
		ID:       "bastion-1",
		Name:     "HK-Bastion",
		Host:     "bastion.internal",
		Port:     2222,
		Username: "jumpuser",
		AuthType: "password",
		Password: "jumppass",
	}
	target := &model.Host{
		ID:         "target-1",
		Name:       "Private-App",
		Host:       "10.10.0.8",
		Port:       22,
		Username:   "appuser",
		AuthType:   "password",
		Password:   "apppass",
		JumpHostID: bastion.ID,
		JumpChain:  []*model.Host{bastion},
	}

	client, err := DialContext(context.Background(), target, 5*time.Second)
	if err != nil {
		t.Fatalf("DialContext via jump host failed: %v", err)
	}
	defer client.Close()

	if forwardedTo != "10.10.0.8:22" {
		t.Fatalf("expected bastion forward to 10.10.0.8:22, got %q", forwardedTo)
	}

	out, err := client.Run("uname -m")
	if err != nil {
		t.Fatalf("Run over jump host failed: %v", err)
	}
	if !strings.Contains(out, "target-ok:"+POSIX("uname -m")) {
		t.Fatalf("unexpected command output: %q", out)
	}

	// Verify TOFU recorded fingerprints on both bastion and target
	if bastion.HostKeyFP == "" || target.HostKeyFP == "" {
		t.Fatalf("expected TOFU fingerprints recorded: bastion=%q target=%q", bastion.HostKeyFP, target.HostKeyFP)
	}

	// Verify host key mismatch triggers immediate rejection
	tamperedTarget := *target
	tamperedTarget.HostKeyFP = "SHA256:0000000000000000000000000000000000000000000"
	if _, err := DialContext(context.Background(), &tamperedTarget, 5*time.Second); err == nil || !strings.Contains(err.Error(), "指纹不匹配") {
		t.Fatalf("expected TOFU mismatch error, got: %v", err)
	}
}

func TestDialContextHonorsCancelDuringStalledHandshake(t *testing.T) {
	origDial := dialRawTCP
	t.Cleanup(func() { dialRawTCP = origDial })

	// 模拟已建立 TCP 连接但远端不回任何 SSH 握手字节的场景。
	dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		clientEnd, serverEnd := bufferedPipe()
		t.Cleanup(func() { _ = serverEnd.Close() })
		return clientEnd, nil
	}

	host := &model.Host{
		ID:       "stall-1",
		Name:     "Stalled-Host",
		Host:     "192.0.2.10",
		Port:     22,
		Username: "root",
		AuthType: "password",
		Password: "secret",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	start := time.Now()
	if _, err := DialContext(ctx, host, 15*time.Second); err == nil {
		t.Fatal("expected stalled handshake to fail on context timeout")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("DialContext took too long to abort stalled handshake: %v", elapsed)
	}
}

func TestRunContextAndRunSudoStreamUnblockOnCancel(t *testing.T) {
	serverCfg := newTestSSHServerConfig(t, "root", "secret")
	origDial := dialRawTCP
	t.Cleanup(func() { dialRawTCP = origDial })

	// 模拟 SSH 会话接受 exec 但远端命令永久阻塞（既不输出也不返回 exit-status）的场景。
	blockExec := make(chan struct{})
	t.Cleanup(func() { close(blockExec) })

	dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		clientEnd, serverEnd := bufferedPipe()
		go func() {
			defer serverEnd.Close()
			_, chans, reqs, err := ssh.NewServerConn(serverEnd, serverCfg)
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
						if req.Type == "exec" {
							_ = req.Reply(true, nil)
							<-blockExec
							return
						}
						_ = req.Reply(false, nil)
					}
				}()
			}
		}()
		return clientEnd, nil
	}

	host := &model.Host{
		ID:       "hang-cmd",
		Name:     "Hang-Cmd",
		Host:     "192.0.2.11",
		Port:     22,
		Username: "root",
		AuthType: "password",
		Password: "secret",
	}

	cl, err := DialContext(context.Background(), host, 5*time.Second)
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	defer cl.Close()

	runCtx, cancelRun := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelRun()
	start := time.Now()
	if _, err := cl.RunContext(runCtx, "sleep 60"); err == nil {
		t.Fatal("expected RunContext to abort on timeout")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("RunContext blocked too long after cancel: %v", elapsed)
	}

	sudoCtx, cancelSudo := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelSudo()
	start = time.Now()
	if _, err := cl.RunSudoStream(sudoCtx, "sleep 60", nil); err == nil {
		t.Fatal("expected RunSudoStream to abort when staging or remote command stalls")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("RunSudoStream blocked too long after cancel: %v", elapsed)
	}
}
