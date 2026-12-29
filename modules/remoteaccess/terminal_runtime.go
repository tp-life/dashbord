package remoteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/wsx"
	"dashbord/modules/remoteaccess/domain"
)

func removeAllPath(dir string) error { return os.RemoveAll(dir) }

var safeTmuxNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)

// dialAndStartTerminal 执行严格认证 SSH 拨号、可选 tmux 附着与后台 PTY 输出泵。
// 拨号成功后若发现策略已撤权或会话已被取消，立即丢弃连接并释放资源。
func (m *Module) dialAndStartTerminal(
	ctx context.Context,
	ls *liveSession,
	dialOpts sshkit.StrictDialOptions,
	cols, rows int,
	initialCWD string,
) error {
	client, actualFP, err := sshkit.DialStrict(ctx, dialOpts)
	if err != nil {
		var hkErr *sshkit.HostKeyChangedError
		if errors.As(err, &hkErr) {
			// 主机指纹变化时封存该设备已存凭据，阻止后续静默自动登录。
			if dialOpts.ExpectedHostKey != "" {
				_ = m.st.SealDeviceCredentials(ls.Meta.DeviceID)
			}
			return fmt.Errorf("%w: %s", domain.ErrIdentityChanged, hkErr.Error())
		}
		// 仅给认证被拒的错误补充协议提示。网络故障和主机指纹冲突仍单独报告，不自动轮试密码。
		if dialOpts.AuthType == domain.AuthTailscaleSSH && strings.Contains(err.Error(), "unable to authenticate") {
			return fmt.Errorf("Tailscale SSH 认证未通过。若目标使用系统远程登录，请手动选择普通 SSH 并填写远端用户名：%w", err)
		}
		return err
	}

	// 拨号完成瞬间再次校验策略版本、路由作用域、登录代次与会话状态，丢弃授权变更期间完成的滞后拨号。
	pol, err := m.recheckAccess(ctx, ls, false)
	if err != nil {
		_ = client.Close()
		return err
	}
	ls.mu.Lock()
	if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		_ = client.Close()
		return domain.ErrSessionExpired
	}
	useTmux := ls.Meta.UseTmux
	tmuxName := ls.Meta.TmuxSession
	ls.mu.Unlock()

	var pty *sshkit.PTYSession
	if useTmux {
		if !safeTmuxNameRe.MatchString(tmuxName) {
			tmuxName = "dashbord-" + ls.Meta.ID[:8]
		}
		// 检查远端是否安装 tmux，缺失时向用户返回清晰安装说明并建议改用普通终端。
		if out, tErr := client.Run("command -v tmux"); tErr != nil || strings.TrimSpace(out) == "" {
			_ = client.Close()
			return errors.New("目标设备未安装 tmux（请先安装 tmux，或取消勾选「使用远端 tmux」改用普通终端会话）")
		}
		cmd := fmt.Sprintf("tmux new-session -A -s %s", sshkit.ShellQuote(tmuxName))
		if strings.TrimSpace(initialCWD) != "" {
			cmd = fmt.Sprintf("cd %s 2>/dev/null; %s", sshkit.ShellQuote(initialCWD), cmd)
		}
		pty, err = client.OpenPTYCommand(cols, rows, cmd)
	} else {
		pty, err = client.OpenPTY(cols, rows)
	}
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("打开远端终端 PTY 失败: %w", err)
	}

	now := time.Now().UTC()
	quotas := pol.Quotas.Normalized()
	ring := newTerminalRingBuffer(quotas.TerminalScrollbackLines, quotas.TerminalBufferMaxBytes)

	ls.mu.Lock()
	if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		_ = pty.Close()
		_ = client.Close()
		return domain.ErrSessionExpired
	}
	ls.sshClient = client
	ls.pty = pty
	ls.buf = ring
	ls.Meta.State = domain.SessionConnected
	ls.Meta.ConnectedAt = &now
	ls.Meta.CheckURL = ""
	if useTmux {
		ls.Meta.TmuxSession = tmuxName
	}
	ls.mu.Unlock()

	if actualFP != "" {
		_, _ = m.st.UpsertTrustRecord(&domain.TrustRecord{
			DeviceID:    ls.Meta.DeviceID,
			ScopeKey:    ls.Meta.ScopeKey,
			Protocol:    domain.ProtocolSSH,
			Endpoint:    fmt.Sprintf("%s:%d", ls.TargetKey, ls.TargetPort),
			Fingerprint: actualFP,
		})
	}

	// 若指定了初始目录且为普通 shell，仅在首次建立时执行一次 cd（续接时绝不重放）。
	if !useTmux && strings.TrimSpace(initialCWD) != "" {
		_, _ = pty.Stdin.Write([]byte(fmt.Sprintf("cd %s\n", sshkit.ShellQuote(initialCWD))))
	}

	m.startPTYPumps(ls, pty)
	// 若浏览器在拨号期间关闭从未连接 /stream，按终端保留上限兜底回收，避免配额泄漏。
	m.sessions.StartInitialDetachTimer(ls, time.Duration(quotas.TerminalDetachMinutes)*time.Minute)
	m.emitSessionChanged(ls.Meta.ID, domain.SessionConnected)
	return nil
}

// startPTYPumps 独立于 WebSocket 持续读取 PTY 输出并写入有界续接缓冲，
// 任何单个慢客户端都无法阻塞 PTY 读取或其他会话。
func (m *Module) startPTYPumps(ls *liveSession, pty *sshkit.PTYSession) {
	var wg sync.WaitGroup
	pump := func(rd io.Reader) {
		defer wg.Done()
		buf := make([]byte, 8192)
		var carry []byte
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				chunk := append(carry, buf[:n]...)
				valid, rest := wsx.SplitIncompleteUTF8(chunk)
				carry = append([]byte(nil), rest...)
				if len(valid) > 0 {
					m.publishTerminalBytes(ls, valid)
				}
			}
			if err != nil {
				if len(carry) > 0 {
					m.publishTerminalBytes(ls, carry)
				}
				return
			}
		}
	}
	wg.Add(2)
	go pump(pty.Stdout)
	go pump(pty.Stderr)

	go func() {
		_ = pty.Session.Wait()
		wg.Wait()
		m.sessions.EndSession(ls.Meta.ID, "remote_exit", false)
	}()
}

// publishTerminalBytes 将 data（PTY 字节）按序加入 ls 的环形缓冲，无返回值。
// 两个输出泵并发写入时在会话锁内分配序号。通知可合并，实际数据只从缓冲读取，慢客户端不会阻塞远端。
func (m *Module) publishTerminalBytes(ls *liveSession, data []byte) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.buf == nil {
		return
	}
	ls.Meta.LastSeq = ls.buf.Append(data)
	select {
	case ls.outCh <- struct{}{}:
	default:
	}
}

// serveTerminalStream 处理已认证终端会话的 WebSocket 双向通信。
// 每个会话同时只允许一个控制端；新控制端接管时先断开旧连接，补发 lastSeq 之后的缓冲输出。
func (m *Module) serveTerminalStream(conn *websocket.Conn, ls *liveSession, lastSeq uint64) {
	wsID := fmt.Sprintf("ws-%d", time.Now().UnixNano())
	out := &wsx.WSWriter{Conn: conn}

	ls.mu.Lock()
	if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		reason := ls.Meta.TerminationReason
		ls.mu.Unlock()
		_ = out.SendJSON(map[string]any{"type": "exit", "reason": reason})
		return
	}
	// 尚在等待 SSH 身份确认时保留原始状态，不能提前取消建连超时或接管空终端。
	if ls.buf == nil || ls.pty == nil {
		ls.mu.Unlock()
		_ = out.SendJSON(map[string]any{"type": "exit", "reason": "终端尚未就绪"})
		return
	}
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
		ls.detachTimer = nil
	}
	oldWS := ls.activeWS
	oldWriterStop := ls.writerStop
	writerCtx, stopWriter := context.WithCancel(context.Background())
	ls.activeWS = conn
	ls.activeWSID = wsID
	ls.writerStop = stopWriter
	ls.Meta.State = domain.SessionConnected
	ls.Meta.DetachedAt = nil
	ls.Meta.ResumeDeadline = nil
	ring := ls.buf
	outCh := make(chan struct{}, 1)
	ls.outCh = outCh
	pty := ls.pty
	ls.mu.Unlock()

	if oldWriterStop != nil {
		oldWriterStop()
	}
	if oldWS != nil {
		_ = oldWS.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "replaced_by_new_controller"), time.Now().Add(time.Second))
		_ = oldWS.Close()
	}

	defer stopWriter()

	m.emitSessionChanged(ls.Meta.ID, domain.SessionConnected)

	// 1. 补发 lastSeq 之后的有界历史输出；如有缺口先下发 gap 控制帧。
	sentSeq := lastSeq
	// 同一写协程串行调用。首次、重连以及通知合并时都从已发送序号开始，只补输出，不重放输入。
	flush := func() error {
		chunks, gap, _ := ring.Since(sentSeq)
		if gap {
			if err := out.SendJSON(map[string]any{"type": "gap", "message": "部分较早输出已超出缓冲上限，仅补发最近输出"}); err != nil {
				return err
			}
		}
		for _, chunk := range chunks {
			if err := writerCtx.Err(); err != nil {
				return err
			}
			if err := out.SendJSON(map[string]any{"type": "data", "seq": chunk.Seq, "data": string(chunk.Data)}); err != nil {
				return err
			}
			sentSeq = chunk.Seq
		}
		return nil
	}
	if err := flush(); err != nil {
		m.sessions.MarkDetached(ls, wsID)
		return
	}

	// 2. 启动实时写协程（带写超时、心跳与立即退出信号），避免慢客户端阻塞或旧连接重连后窃取输出帧。
	done := make(chan struct{})
	go func() {
		defer close(done)
		pingTicker := time.NewTicker(25 * time.Second)
		defer pingTicker.Stop()
		for {
			select {
			case <-writerCtx.Done():
				return
			case <-outCh:
				if err := flush(); err != nil {
					_ = conn.Close()
					return
				}
			case <-pingTicker.C:
				if err := out.SendJSON(map[string]any{"type": "heartbeat", "seq": sentSeq}); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	// 3. 读取浏览器发来的输入、尺寸调整与心跳确认帧（单帧上限 256 KiB）。
	conn.SetReadLimit(256 << 10)
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var msg struct {
			Type string `json:"type"` // input | resize | ack | heartbeat
			Data string `json:"data"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
			Seq  uint64 `json:"seq"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "input":
			ls.mu.Lock()
			ro := ls.Meta.ReadOnly || ls.activeWSID != wsID
			curPTY := ls.pty
			ls.mu.Unlock()
			if !ro && curPTY != nil && msg.Data != "" {
				_, _ = curPTY.Stdin.Write([]byte(msg.Data))
			}
		case "resize":
			if pty != nil && msg.Cols > 0 && msg.Rows > 0 {
				_ = pty.Resize(msg.Cols, msg.Rows)
			}
		}
	}

	stopWriter()
	<-done
	m.sessions.MarkDetached(ls, wsID)
}

// buildJumpChainFromSnapshot 在组网运行于远端主机时解析其 *model.Host 作为跳板链；
// 缺跳板或主机不可达时直接报错，绝不静默改走本机直连。
func (m *Module) buildJumpChainFromSnapshot(snap *NetworkSnapshot) ([]*model.Host, error) {
	if snap == nil || !snap.Remote {
		return nil, nil
	}
	h, err := m.getExecHost(snap.ExecHostID)
	if err != nil {
		return nil, fmt.Errorf("远端组网执行主机不可用（已拒绝静默改走直连）: %w", err)
	}
	return []*model.Host{h}, nil
}
