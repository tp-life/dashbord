package remoteaccess

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

// serveVNCStream 为内嵌 noVNC 提供同源二进制 WebSocket 到目标 VNC 服务的受控转发。
// 特点：
//  1. 绝不直接复用已完成握手的 VNC 字节流，每次附着均向目标建立全新 RFB 握手连接；
//  2. 若组网运行于远端主机，严格经已验证 SSH 跳板机拨号，禁止静默直连；
//  3. 当 ReadOnly=true 时，在服务端过滤 RFB 客户端输入消息（KeyEvent=4, PointerEvent=5, ClientCutText=6），
//     确保只读观看不仅依赖前端界面，而在后端真正阻止写入和输入。
func (m *Module) serveVNCStream(ctx context.Context, conn *websocket.Conn, ls *liveSession) {
	wsID := fmt.Sprintf("vnc-%d", time.Now().UnixNano())

	ls.mu.Lock()
	if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		return
	}
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
		ls.detachTimer = nil
	}
	oldWS := ls.activeWS
	ls.activeWS = conn
	ls.activeWSID = wsID
	targetAddr := ls.TargetAddr
	targetPort := ls.TargetPort
	execMode := ls.Meta.Route.ExecMode
	execHostID := ls.Meta.Route.ExecHostID
	ls.mu.Unlock()

	if oldWS != nil {
		_ = oldWS.Close()
	}

	addr := net.JoinHostPort(targetAddr, fmt.Sprintf("%d", targetPort))
	var (
		tcpConn   net.Conn
		jumpCli   *sshkit.Client
		err       error
		dialCtx   context.Context
		dialClose context.CancelFunc
	)
	dialCtx, dialClose = context.WithTimeout(ctx, 10*time.Second)
	defer dialClose()

	if execMode == "remote_host" {
		jumpHost, jErr := m.getExecHost(execHostID)
		if jErr != nil {
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "jump_unavailable"), time.Now().Add(time.Second))
			m.sessions.MarkDetached(ls, wsID)
			return
		}
		jumpCli, err = sshkit.DialContext(dialCtx, jumpHost, 10*time.Second)
		if err != nil {
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "jump_unreachable"), time.Now().Add(time.Second))
			m.sessions.MarkDetached(ls, wsID)
			return
		}
		defer jumpCli.Close()
		tcpConn, err = jumpCli.DialTCP(dialCtx, addr, 10*time.Second)
	} else {
		dialer := net.Dialer{Timeout: 10 * time.Second}
		tcpConn, err = dialer.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "vnc_dial_failed"), time.Now().Add(time.Second))
		m.sessions.MarkDetached(ls, wsID)
		return
	}
	defer tcpConn.Close()

	// 网络拨号可能跨越撤权事件。重新从目录解析地址与协议授权，不复用准备阶段的路由集合。
	_, err = m.recheckAccess(ctx, ls, false)
	if err != nil {
		m.sessions.EndSession(ls.Meta.ID, "access_changed", false)
		return
	}
	ls.mu.Lock()
	replaced := ls.activeWSID != wsID || ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed
	ls.mu.Unlock()
	if replaced {
		return
	}

	now := time.Now().UTC()
	ls.mu.Lock()
	if ls.activeWSID != wsID || ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		return
	}
	ls.Meta.State = domain.SessionConnected
	if ls.Meta.ConnectedAt == nil {
		ls.Meta.ConnectedAt = &now
	}
	ls.Meta.DetachedAt = nil
	ls.Meta.ResumeDeadline = nil
	ls.mu.Unlock()
	m.emitSessionChanged(ls.Meta.ID, domain.SessionConnected)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, rErr := tcpConn.Read(buf)
			if n > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
				if wErr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); wErr != nil {
					_ = tcpConn.Close()
					return
				}
			}
			if rErr != nil {
				_ = conn.Close()
				return
			}
		}
	}()

	// 客户端 -> VNC 服务端方向：动态读取会话 ReadOnly 状态，确保运行中切换只读立即在后端生效，
	// 且始终维护 RFB 帧边界对齐，避免中途开启只读时出现半帧错位。
	filter := newRFBReadOnlyFilter(func() bool {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		return ls.Meta.ReadOnly
	})
	conn.SetReadLimit(2 << 20)
	for {
		msgType, data, rErr := conn.ReadMessage()
		if rErr != nil {
			break
		}
		if msgType != websocket.BinaryMessage && msgType != websocket.TextMessage {
			continue
		}
		outData := filter.FilterClientBytes(data)
		if len(outData) == 0 {
			continue
		}
		// 慢目标不应无限占用连接和配额。
		_ = tcpConn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, wErr := tcpConn.Write(outData); wErr != nil {
			break
		}
	}

	_ = tcpConn.Close()
	wg.Wait()
	m.sessions.MarkDetached(ls, wsID)
}

// rfbReadOnlyFilter 在 RFB 协议进入正常消息阶段后按需动态拦截键盘(4)、指针(5)与剪贴板写入(6)消息。
// 握手阶段（Version/Security/ClientInit）原样透传以完成画面建立；正常阶段无论当前是否只读均追踪帧边界，
// 保证运行中动态切换 ReadOnly 时保持协议帧严格对齐。
type rfbReadOnlyFilter struct {
	isReadOnly   func() bool
	handshakeOps int
	pending      []byte
}

func newRFBReadOnlyFilter(isReadOnly func() bool) *rfbReadOnlyFilter {
	return &rfbReadOnlyFilter{isReadOnly: isReadOnly}
}

// FilterClientBytes 按 RFB 客户端消息帧边界过滤输入指令，保留 FramebufferUpdateRequest 等只读渲染指令。
func (f *rfbReadOnlyFilter) FilterClientBytes(in []byte) []byte {
	// RFB 握手前几帧（版本 12 字节、安全类型选择、认证响应、ClientInit 1 字节）直接放行。
	if f.handshakeOps < 4 {
		if len(in) >= 4 && string(in[:4]) == "RFB " {
			f.handshakeOps = 1
			return in
		}
		if f.handshakeOps > 0 && f.handshakeOps < 4 {
			if len(in) == 1 && (in[0] == 0 || in[0] == 1) && f.handshakeOps >= 2 {
				f.handshakeOps = 4 // ClientInit 完成
				return in
			}
			f.handshakeOps++
			return in
		}
	}

	readOnly := f.isReadOnly != nil && f.isReadOnly()
	f.pending = append(f.pending, in...)
	var out []byte
	for len(f.pending) > 0 {
		msgType := f.pending[0]
		frameLen, ok := rfbClientMessageLen(f.pending)
		if !ok {
			break // 等待后续分片
		}
		frame := f.pending[:frameLen]
		f.pending = f.pending[frameLen:]
		if readOnly {
			switch msgType {
			case 4, 5, 6, 251, 255:
				// 4=KeyEvent, 5=PointerEvent, 6=ClientCutText, 251=SetDesktopSize, 255=QEMUExtendedKeyEvent -> 只读模式严格丢弃。
				continue
			}
		}
		out = append(out, frame...)
	}
	return out
}

func rfbClientMessageLen(b []byte) (int, bool) {
	if len(b) == 0 {
		return 0, false
	}
	switch b[0] {
	case 0: // SetPixelFormat: 20 bytes
		return 20, len(b) >= 20
	case 2: // SetEncodings: 4 + 4*N bytes
		if len(b) < 4 {
			return 0, false
		}
		n := int(binary.BigEndian.Uint16(b[2:4]))
		total := 4 + 4*n
		return total, len(b) >= total
	case 3: // FramebufferUpdateRequest: 10 bytes
		return 10, len(b) >= 10
	case 4: // KeyEvent: 8 bytes
		return 8, len(b) >= 8
	case 5: // PointerEvent: 6 bytes
		return 6, len(b) >= 6
	case 6: // ClientCutText: 8 + length (ExtendedClipboard uses signed negative length)
		if len(b) < 8 {
			return 0, false
		}
		rawLen := int32(binary.BigEndian.Uint32(b[4:8]))
		n := int(rawLen)
		if rawLen < 0 {
			n = int(-rawLen)
		}
		if n < 0 || n > 16<<20 {
			return len(b), true
		}
		total := 8 + n
		return total, len(b) >= total
	case 248: // ClientFence: 9 + payloadLen (b[8])
		if len(b) < 9 {
			return 0, false
		}
		total := 9 + int(b[8])
		return total, len(b) >= total
	case 250: // EnableContinuousUpdates: 10 bytes
		return 10, len(b) >= 10
	case 251: // SetDesktopSize: 8 + 16*numScreens
		if len(b) < 8 {
			return 0, false
		}
		total := 8 + 16*int(b[6])
		return total, len(b) >= total
	case 255: // QEMU Client Message (submessage 0 = ExtendedKeyEvent: 12 bytes)
		if len(b) < 2 {
			return 0, false
		}
		if b[1] == 0 {
			return 12, len(b) >= 12
		}
		return len(b), true
	default:
		// 未知扩展帧按当前分片消费，避免阻塞队列。
		return len(b), true
	}
}

var _ = io.EOF
