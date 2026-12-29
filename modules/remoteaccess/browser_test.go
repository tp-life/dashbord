// 浏览器回归使用回环地址、临时库和固定色块，不依赖用户网络、账号或实际桌面。
package remoteaccess

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"dashbord/modules/remoteaccess/domain"
)

// TestBrowserDesktop 在本地 Chrome 中经过真实准备、会话、票据和 WebSocket 路由读取桌面。
// 参数 t（*testing.T）负责资源回收和断言，无返回值。缺少显式浏览器路径时跳过，构建或像素断言失败时报错。
func TestBrowserDesktop(t *testing.T) {
	chrome := os.Getenv("RA_TEST_CHROME")
	if chrome == "" {
		t.Skip("设置 RA_TEST_CHROME 为 Chrome 可执行文件路径后运行浏览器回归")
	}
	m, _, router := newTestModule(t, false)
	defer m.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	snap, _ := m.Catalog.Snapshot(t.Context())
	snap.Peers = snap.Peers[:1]
	snap.Peers[0].IPs = []string{"127.0.0.1"}
	snap.Peers[0].OS = "macos"
	// 端口探测也会短暂连接，独立处理每个请求，避免探测抢占协议握手。
	var desktops atomic.Int32
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go sendTestDesktop(c, &desktops)
		}
	}()
	dir := t.TempDir()
	mux := http.NewServeMux()
	mux.Handle("/api/remote-access/", http.StripPrefix("/api", router))
	mux.Handle("/", http.FileServer(http.Dir(dir)))
	server := httptest.NewServer(mux)
	defer server.Close()
	startFixtureGuac(t, m)
	sshAddr := startFixtureSSH(t)
	cmd := exec.CommandContext(t.Context(), "node", "web/tests/browser/desktop.browser.mjs", dir, server.URL, ln.Addr().String(), chrome, sshAddr)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器断言失败 %v\n%s", err, b)
	} else {
		t.Log(string(b))
	}
}

// sendTestDesktop 通过回环连接 c（net.Conn）模拟标准 VNC 和 Apple 版本横幅，desktops（*atomic.Int32）只统计已握手的连接。
// 无返回值。探测连接、超时或非法帧直接结束，由浏览器验证真实画面像素是否到达。
func sendTestDesktop(c net.Conn, desktops *atomic.Int32) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(35 * time.Second))
	var b [16]byte
	version := "RFB 003.008\n"
	if desktops.Load() > 0 {
		version = "RFB 003.889\n"
	}
	if _, err := io.WriteString(c, version); err != nil {
		return
	}
	if _, err := io.ReadFull(c, b[:12]); err != nil {
		return
	}
	_, _ = c.Write([]byte{1, 2})
	if _, err := io.ReadFull(c, b[:1]); err != nil {
		return
	}
	// 模拟口令质询，仅检查客户端是否完成响应。测试端不保存或校验用户口令。
	_, _ = c.Write(make([]byte, 16))
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return
	}
	_, _ = c.Write([]byte{0, 0, 0, 0})
	if _, err := io.ReadFull(c, b[:1]); err != nil {
		return
	}
	// 首次连接正常返回，刷新后模拟没有首帧，再次重连模拟首帧全黑且只响应基础编码。
	round := desktops.Add(1)
	compatible := false
	fullRequests := 0
	// 画布为 320×180，客户端必须能将低分辨率画面放大到工作区。
	_, _ = c.Write([]byte{1, 64, 0, 180, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 2, 'R', 'A'})
	for {
		if _, err := io.ReadFull(c, b[:1]); err != nil {
			return
		}
		switch b[0] {
		case 0:
			_, _ = io.CopyN(io.Discard, c, 19)
		case 2:
			if _, err := io.ReadFull(c, b[:3]); err != nil {
				return
			}
			n := int(binary.BigEndian.Uint16(b[1:3]))
			compatible = n > 0
			for i := 0; i < n; i++ {
				if _, err := io.ReadFull(c, b[:4]); err != nil {
					return
				}
				encoding := int32(binary.BigEndian.Uint32(b[:4]))
				if encoding > 0 && encoding != 5 {
					compatible = false
				}
			}
		case 3:
			if _, err := io.ReadFull(c, b[:9]); err != nil {
				return
			}
			if b[0] != 0 {
				continue
			}
			if binary.BigEndian.Uint16(b[5:7]) != 320 || binary.BigEndian.Uint16(b[7:9]) != 180 {
				return
			}
			fullRequests++
			if round == 2 && fullRequests == 1 {
				continue
			}
			image := make([]byte, 16+320*180*4)
			copy(image, []byte{0, 0, 0, 1, 0, 0, 0, 0, 1, 64, 0, 180, 0, 0, 0, 0})
			for i := 16; (round != 3 || compatible) && i < len(image); i += 4 {
				image[i+1] = 211
				image[i+2] = 77
			}
			if _, err := c.Write(image); err != nil {
				return
			}
		default:
			return
		}
	}
}

// startFixtureSSH 生成仅用于当前测试的随机主机密钥并启动回环 SSH 服务。
// 参数 t（*testing.T）接收启动错误并回收监听器，返回临时地址，不读取用户密钥或执行任何实际命令。
func startFixtureSSH(t *testing.T) string {
	t.Helper()
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		// 越过旧的 1.8 秒异步返回窗口，确认慢认证失败不会被当成已创建的终端。
		if string(pass) == "slow-invalid" {
			time.Sleep(2200 * time.Millisecond)
		}
		if string(pass) != "test-only" {
			return nil, fmt.Errorf("测试口令不匹配")
		}
		return nil, nil
	}}
	addr, _ := listenFixtureSSH(t, cfg)
	return addr
}

// listenFixtureSSH 使用 cfg（*ssh.ServerConfig）指定认证行为，返回回环地址和临时主机指纹。
// 参数 t（*testing.T）管理监听器生命周期，密钥生成和监听失败时终止测试。
func listenFixtureSSH(t *testing.T, cfg *ssh.ServerConfig) (string, string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(key)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFixtureSSH(c, cfg)
		}
	}()
	return ln.Addr().String(), ssh.FingerprintSHA256(key.PublicKey())
}

// serveFixtureSSH 以 cfg（*ssh.ServerConfig）处理回环连接 c（net.Conn）。
// 无返回值。只响应伪终端与模拟 shell 请求，拒绝执行命令，遇到探测、握手失败或连接关闭即退出。
func serveFixtureSSH(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(40 * time.Second))
	server, channels, requests, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(requests)
	for next := range channels {
		if next.ChannelType() != "session" {
			_ = next.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, reqs, err := next.Accept()
		if err != nil {
			return
		}
		for req := range reqs {
			// 只模拟安装检测和附着两类返回值。绝不将请求交给本机 shell。
			if req.Type == "exec" {
				var cmd struct{ Command string }
				if ssh.Unmarshal(req.Payload, &cmd) != nil {
					return
				}
				if strings.Contains(cmd.Command, "command -v tmux") {
					_ = req.Reply(true, nil)
					_, _ = io.WriteString(ch, "/fixture/tmux\n")
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
					_ = ch.Close()
					break
				}
				if strings.Contains(cmd.Command, "tmux new-session -A -s") {
					_ = req.Reply(true, nil)
					continue
				}
			}
			ok := req.Type == "pty-req" || req.Type == "shell" || req.Type == "window-change" || req.Type == "env"
			if req.WantReply {
				_ = req.Reply(ok, nil)
			}
			if req.Type == "shell" {
				_, _ = io.WriteString(ch, "RA-SHELL-READY\r\n")
				// 仅回显测试内容。收到测试用退出标记后正常结束通道，模拟远端 shell 主动退出。
				go func() {
					reader := bufio.NewReader(ch)
					for {
						b, err := reader.ReadByte()
						if err != nil {
							return
						}
						if b == '!' {
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
							_ = ch.Close()
							return
						}
						_, _ = ch.Write([]byte{b})
					}
				}()
			}
		}
		_ = ch.Close()
	}
}

// startFixtureGuac 为临时模块 m（*Module）登记回环网关，用 t（*testing.T）回收资源，无返回值。
// 配置或监听失败直接终止测试。模拟端只接收测试凭据，不访问真实 Windows 目标。
func startFixtureGuac(t *testing.T, m *Module) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if _, err := m.st.SaveGateway(&domain.GatewayConfig{ID: "browser-guac", Name: "回环测试", Kind: "existing", Addr: ln.Addr().String(), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFixtureGuac(c)
		}
	}()
}

// serveFixtureGuac 在连接 c（net.Conn）上检查 RDP 参数协商并发送橙色图层，无返回值。
// 目标、身份、证书策略或协议不符时结束连接，让浏览器的像素断言报告失败。测试端不解析真实 RDP。
func serveFixtureGuac(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(35 * time.Second))
	reader := bufio.NewReader(c)
	selectInst, err := readGuacInstruction(reader)
	if err != nil || len(selectInst) != 2 || selectInst[0] != "select" || selectInst[1] != "rdp" {
		return
	}
	_, _ = io.WriteString(c, guacInstruction("args", "VERSION_1_5_0", "hostname", "username", "password", "ignore-cert", "cert-fingerprints"))
	for _, op := range []string{"size", "audio", "video", "image", "connect"} {
		inst, err := readGuacInstruction(reader)
		if err != nil || len(inst) == 0 || inst[0] != op {
			return
		}
		if op == "connect" && (len(inst) != 7 || inst[2] != "127.0.0.1" || inst[3] != "fixture" || inst[4] != "test-only" || inst[5] != "false") {
			return
		}
	}
	_, _ = io.WriteString(c, guacInstruction("ready", "fixture")+
		guacInstruction("size", "0", "320", "180")+
		guacInstruction("rect", "0", "0", "0", "320", "180")+
		guacInstruction("cfill", "12", "0", "239", "139", "0", "255")+
		guacInstruction("sync", "1000"))
	_, _ = io.Copy(io.Discard, reader)
}

// TestFirstSSHTmuxProfile 验证首次指纹、错误口令不写档案、空名称自动生成及下次连接复用。
// t（*testing.T）报告错误，无返回值。所有请求均使用临时密钥、内存目录和回环模拟服务。
func TestFirstSSHTmuxProfile(t *testing.T) {
	m, _, r := newTestModule(t, false)
	defer m.Close()
	addr := startFixtureSSH(t)
	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Catalog.Snapshot(t.Context())
	snap.Peers[0].IPs = []string{"127.0.0.1"}
	_, devs, err := m.buildDeviceCatalog(t.Context())
	if err != nil || len(devs) < 2 {
		t.Fatal("需要两台模拟设备")
	}
	var id, other string
	for _, d := range devs {
		if d.PrimaryIP == "127.0.0.1" {
			id = d.ID
		} else {
			other = d.ID
		}
	}
	hdr := map[string]string{"X-RA-Client-Instance": "test-profile-browser-123"}
	path := "/remote-access/connections/prepare"
	params := map[string]any{"device_id": id, "purpose": "terminal", "protocol": "ssh", "port": port, "username": "fixture", "use_tmux": true}
	// 每次尝试都领取新许可，避免复用错误密码或已消费的许可。
	prepare := func() preparedConnection {
		t.Helper()
		w := doJSON(t, r, http.MethodPost, path, params, hdr)
		var prep preparedConnection
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &prep) != nil {
			t.Fatalf("准备失败 %s", w.Body)
		}
		return prep
	}
	var fp string
	for attempt := range 3 {
		prep := prepare()
		if prep.HostKeyVerified || prep.ProfileID != "" {
			t.Fatal("登录成功前不得写入信任或档案")
		}
		pass := "test-only"
		if attempt == 1 {
			pass = "slow-invalid"
		}
		w := doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{"prepare_id": prep.ID, "password": pass, "remember_profile": true, "confirmed_fingerprint": fp, "accept_new_host_key": fp != ""}, hdr)
		switch attempt {
		case 0:
			fp = regexp.MustCompile("SHA256:[A-Za-z0-9+/=]+").FindString(w.Body.String())
			if w.Code != 409 || fp == "" {
				t.Fatalf("首次未要求核验 %d %s", w.Code, w.Body)
			}
		case 1:
			if w.Code < 400 {
				t.Fatal("错误口令未被拒绝")
			}
		case 2:
			var sess domain.RemoteSession
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &sess) != nil || !strings.HasPrefix(sess.TmuxSession, "dashbord-") {
				t.Fatalf("登录失败或缺少自动名称 %d %s", w.Code, w.Body)
			}
			m.sessions.EndSession(sess.ID, "closed", false)
			params = map[string]any{"device_id": id, "purpose": "terminal"}
			next := prepare()
			if !next.HostKeyVerified || next.ProfileID == "" || !next.UseTmux || next.TmuxSessionName != sess.TmuxSession {
				t.Fatalf("重新准备时没有带回 tmux 名称或身份")
			}
			for _, pair := range [][2]string{{id, "desktop"}, {other, "terminal"}} {
				if _, err := m.st.SetDefaultProfile(pair[0], pair[1], next.ProfileID); err == nil {
					t.Fatal("跨用途或跨设备绑定默认档案")
				}
				denied := doJSON(t, r, http.MethodPost, path, map[string]any{"device_id": pair[0], "purpose": pair[1], "profile_id": next.ProfileID}, hdr)
				if denied.Code != 403 {
					t.Fatalf("错配档案返回 %d", denied.Code)
				}
			}
		}
	}
}

// TestTailscaleSSHCheckCancellation 验证等待普通认证时仍能立即展示组网复核链接，取消后清除链接。
// t（*testing.T）接收断言失败，无返回值。所有认证均在回环模拟服务内，不访问真实复核站点。
func TestTailscaleSSHCheckCancellation(t *testing.T) {
	m, _, r := newTestModule(t, false)
	defer m.Close()
	const link = "https://login.tailscale.com/a/fixture"
	release := make(chan struct{})
	defer close(release)
	addr, fp := listenFixtureSSH(t, &ssh.ServerConfig{
		// 返回固定横幅，忽略模拟连接元数据，不访问外部网络。
		BannerCallback: func(ssh.ConnMetadata) string { return link },
		// 挂起后续认证直到测试回收。若没有及时交付链接，超时失败以免卡住测试进程。
		KeyboardInteractiveCallback: func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			select {
			case <-release:
				return nil, nil
			case <-time.After(4 * time.Second):
				return nil, fmt.Errorf("未及时返回复核链接")
			}
		},
	})
	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Catalog.Snapshot(t.Context())
	snap.Peers = snap.Peers[:1]
	snap.Peers[0].IPs = []string{"127.0.0.1"}
	_, devices, err := m.buildDeviceCatalog(t.Context())
	if err != nil || len(devices) != 1 {
		t.Fatal("模拟目录不可用")
	}
	hdr := map[string]string{"X-RA-Client-Instance": "test-check-browser-123"}
	w := doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{
		"device_id": devices[0].ID, "purpose": "terminal", "protocol": "tailscale_ssh", "port": port, "username": "fixture",
	}, hdr)
	var prep preparedConnection
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &prep) != nil {
		t.Fatalf("准备失败 %s", w.Body)
	}
	w = doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{
		"prepare_id": prep.ID, "accept_new_host_key": true, "confirmed_fingerprint": fp,
	}, hdr)
	var sess domain.RemoteSession
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &sess) != nil || sess.State != domain.SessionPendingConfirm || sess.CheckURL != link {
		t.Fatalf("复核状态错误 %d %s", w.Code, w.Body)
	}
	path := "/remote-access/sessions/" + sess.ID
	if w = doJSON(t, r, http.MethodDelete, path, nil, hdr); w.Code != 200 {
		t.Fatalf("取消失败 %s", w.Body)
	}
	var ended domain.RemoteSession
	w = doJSON(t, r, http.MethodGet, path, nil, hdr)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ended) != nil || ended.State != domain.SessionEnded || ended.CheckURL != "" {
		t.Fatalf("取消后未清理复核状态 %d %s", w.Code, w.Body)
	}
}
