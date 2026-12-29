package remoteaccess

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

// serveRDPGuacStream 为内嵌 RDP 提供同源 WebSocket 到受管/受信任 guacd 的认证隧道。
// 特点：
//  1. 由后端在连接 guacd 时完成 `select rdp` -> `args` -> `size`/`audio`/`video`/`image`/`connect` 协商，
//     目标 IP、端口、凭据、证书校验与隔离虚拟盘路径绝不下发给浏览器或由浏览器篡改；
//  2. 远程网关必须通过已验证的 SSH 隧道接入（guacd 本身不认证调用者）；
//  3. ReadOnly=true 时在服务端拦截 Guacamole 的 key/mouse/clipboard/file 指令；
//  4. 虚拟盘目录按会话隔离创建，结束与异常重启自动回收；关闭文件传输时禁用映射。
func (m *Module) serveRDPGuacStream(ctx context.Context, conn *websocket.Conn, ls *liveSession, width, height, dpi int) {
	wsID := fmt.Sprintf("rdp-%d", time.Now().UnixNano())
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 800
	}
	if dpi <= 0 {
		dpi = 96
	}

	var pol domain.AccessPolicy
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
	username := ls.Meta.Username
	password := ls.rdpPass
	rdpDomain := ls.rdpDomain
	readOnly := ls.Meta.ReadOnly
	gatewayID := ls.rdpGateway
	tlsPin := ls.rdpTLSPin
	route := ls.Meta.Route
	rdpQuality := ls.rdpQuality
	ls.mu.Unlock()

	if oldWS != nil {
		_ = oldWS.Close()
	}

	gw, err := m.gatewayForRoute(gatewayID, route)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", err.Error(), "519")))
		m.sessions.MarkDetached(ls, wsID)
		return
	}

	// 建立到 guacd 的安全连接：本机/Docker 仅连接本机回环或配置地址，远程网关强制走已验证 SSH 隧道。
	dialCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var (
		guacConn net.Conn
		jumpCli  *sshkit.Client
	)
	if gw.Kind == "remote" {
		if gw.HostID == "" {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "远程 guacd 网关缺少关联 SSH 主机，已拒绝直连", "519")))
			m.sessions.MarkDetached(ls, wsID)
			return
		}
		h, hErr := m.getExecHost(gw.HostID)
		if hErr != nil {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "无法解析远程 guacd 主机："+hErr.Error(), "519")))
			m.sessions.MarkDetached(ls, wsID)
			return
		}
		jumpCli, err = sshkit.DialContext(dialCtx, h, 10*time.Second)
		if err != nil {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "连接远程 guacd 跳板主机失败："+err.Error(), "519")))
			m.sessions.MarkDetached(ls, wsID)
			return
		}
		defer jumpCli.Close()
		guacConn, err = jumpCli.DialTCP(dialCtx, gw.Addr, 8*time.Second)
	} else {
		dialer := net.Dialer{Timeout: 8 * time.Second}
		guacConn, err = dialer.DialContext(dialCtx, "tcp", gw.Addr)
	}
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "无法连接 guacd 网关（"+gw.Addr+"）："+err.Error(), "519")))
		m.sessions.MarkDetached(ls, wsID)
		return
	}
	defer guacConn.Close()

	// 网络拨号可能跨越撤权事件。重新从目录解析地址与协议授权，不复用准备阶段的路由集合。
	pol, err = m.recheckAccess(ctx, ls, false)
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

	// 创建按会话隔离的虚拟盘目录（仅在策略允许文件传输且网关开启虚拟盘时启用）。
	// 远程网关通过已验证 SSH 隧道在远端主机建独立临时盘并在会话结束回收，绝不误传宿主本机路径。
	driveDir := ""
	remoteDriveCleanup := ""
	if pol.AllowFileTransfer && gw.AllowVirtualDrive && !readOnly {
		if gw.Kind == "remote" {
			if jumpCli != nil {
				remDir := "/tmp/dashbord-rdp-drive/" + ls.Meta.ID
				if _, mkErr := jumpCli.Run("mkdir -p -m 700 " + sshkit.ShellQuote(remDir)); mkErr == nil {
					driveDir = remDir
					remoteDriveCleanup = remDir
				}
			}
		} else {
			localDir := filepath.Join(m.virtualDriveRoot(), ls.Meta.ID)
			if mkErr := os.MkdirAll(localDir, 0o700); mkErr == nil {
				driveDir = localDir
				ls.mu.Lock()
				ls.driveDir = localDir
				ls.mu.Unlock()
			}
		}
	}
	if remoteDriveCleanup != "" && jumpCli != nil {
		defer func(cli *sshkit.Client, p string) {
			_, _ = cli.Run("rm -rf " + sshkit.ShellQuote(p))
		}(jumpCli, remoteDriveCleanup)
	}

	// Guacamole 服务端协议握手。
	br := bufio.NewReaderSize(guacConn, 64*1024)
	if _, err := io.WriteString(guacConn, guacInstruction("select", "rdp")); err != nil {
		m.sessions.MarkDetached(ls, wsID)
		return
	}
	_ = guacConn.SetReadDeadline(time.Now().Add(10 * time.Second))
	argsInst, err := readGuacInstruction(br)
	if err != nil || len(argsInst) == 0 || argsInst[0] != "args" {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "guacd 握手失败：未收到 RDP 参数声明", "519")))
		m.sessions.MarkDetached(ls, wsID)
		return
	}

	// 本机和远端网关都保留证书校验；自签名证书必须预先提供经核验的目标指纹。
	pin := tlsPin
	colorDepth := "24"
	enableSmoothing := "true"
	switch rdpQuality {
	case "smooth":
		colorDepth = "16"
		enableSmoothing = "false"
	case "hd":
		colorDepth = "32"
		enableSmoothing = "true"
	}

	params := map[string]string{
		"hostname":              targetAddr,
		"port":                  strconv.Itoa(targetPort),
		"username":              username,
		"password":              password,
		"domain":                rdpDomain,
		"security":              "any",
		"width":                 strconv.Itoa(width),
		"height":                strconv.Itoa(height),
		"dpi":                   strconv.Itoa(dpi),
		"color-depth":           colorDepth,
		"enable-font-smoothing": enableSmoothing,
		"resize-method":         "display-update",
		"enable-audio-input":    boolStr(pol.AllowMicrophone && !readOnly),
		"disable-audio":         boolStr(!pol.AllowAudioOutput),
		"disable-copy":          boolStr(!pol.AllowAutoClipboard && readOnly),
		"disable-paste":         boolStr(readOnly),
		"enable-drive":          boolStr(driveDir != ""),
		"drive-path":            driveDir,
		"create-drive-path":     boolStr(driveDir != ""),
		"drive-name":            "DashbordDrive",
		"ignore-cert":           "false",
		"cert-fingerprints":     pin,
		"normalize-clipboard":   "preserve",
	}

	connectArgs := make([]string, 0, len(argsInst))
	connectArgs = append(connectArgs, "connect")
	// args 指令格式：args, <protocol_version>, <param1>, <param2>...
	// 按 guacd 声明的参数顺序依次填充对应值。
	argNames := argsInst[1:]
	if len(argNames) > 0 && strings.HasPrefix(argNames[0], "VERSION_") {
		connectArgs = append(connectArgs, argNames[0])
		argNames = argNames[1:]
	}
	if pin != "" && !slices.Contains(argNames, "cert-fingerprints") {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", "当前网关不支持固定证书指纹，已取消连接", "519")))
		m.sessions.MarkDetached(ls, wsID)
		return
	}
	for _, name := range argNames {
		connectArgs = append(connectArgs, params[name])
	}

	handshakePayload := guacInstruction("size", strconv.Itoa(width), strconv.Itoa(height), strconv.Itoa(dpi)) +
		guacInstruction("audio", "audio/L16;rate=44100,channels=2") +
		guacInstruction("video") +
		guacInstruction("image", "image/png", "image/webp", "image/jpeg") +
		guacInstruction(connectArgs...)
	if _, err := io.WriteString(guacConn, handshakePayload); err != nil {
		m.sessions.MarkDetached(ls, wsID)
		return
	}

	readyInst, err := readGuacInstruction(br)
	if err != nil || len(readyInst) == 0 || readyInst[0] != "ready" {
		msg := "RDP 连接失败"
		if len(readyInst) > 1 {
			msg = readyInst[1]
		}
		if strings.Contains(strings.ToLower(msg), "certificate") {
			_ = m.st.SealDeviceCredentials(ls.Meta.DeviceID)
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(guacInstruction("error", msg, "519")))
		m.sessions.MarkDetached(ls, wsID)
		return
	}
	_ = guacConn.SetReadDeadline(time.Time{})
	if _, err := m.recheckAccess(ctx, ls, false); err != nil {
		m.sessions.EndSession(ls.Meta.ID, "access_changed", false)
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
	if pin != "" {
		_, _ = m.st.UpsertTrustRecord(&domain.TrustRecord{DeviceID: ls.Meta.DeviceID, ScopeKey: ls.Meta.ScopeKey, Protocol: domain.ProtocolRDP, Endpoint: fmt.Sprintf("%s:%d", ls.TargetKey, targetPort), Fingerprint: pin})
	}
	m.emitSessionChanged(ls.Meta.ID, domain.SessionConnected)

	// 串行保护 WebSocket 写操作，避免转发协程与主循环 PING 回显并发调用 WriteMessage 触发 panic。
	var writeMu sync.Mutex
	writeText := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, payload)
	}

	// 向 Guacamole.WebSocketTunnel 发送内部隧道 UUID 指令（空 opcode ""）使其进入 OPEN 状态。
	_ = writeText([]byte(guacInstruction("", ls.Meta.ID)))

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			inst, rErr := readGuacInstructionRaw(br)
			if rErr != nil {
				_ = conn.Close()
				return
			}
			// 仅在网关明确报告证书校验失败时封存，不把网络中断或错误密码误判为身份变化。
			if strings.HasPrefix(string(inst), "5.error,") && strings.Contains(strings.ToLower(string(inst)), "certificate") {
				_ = m.st.SealDeviceCredentials(ls.Meta.DeviceID)
			}
			if wErr := writeText(inst); wErr != nil {
				_ = guacConn.Close()
				return
			}
		}
	}()

	conn.SetReadLimit(1 << 20)
	for {
		_, data, rErr := conn.ReadMessage()
		if rErr != nil {
			break
		}
		rawStr := string(data)
		// 响应 Guacamole.WebSocketTunnel 内部心跳指令（0.,4.PING,...;），不转发给 guacd。
		if isGuacInternalInstruction(rawStr) {
			if wErr := writeText(data); wErr != nil {
				break
			}
			continue
		}
		// 每次动态读取会话 ReadOnly 状态，确保运行中切换只读立即在后端生效。
		ls.mu.Lock()
		curReadOnly := ls.Meta.ReadOnly
		ls.mu.Unlock()
		if curReadOnly && isGuacWriteInstruction(rawStr) {
			continue
		}
		if _, wErr := guacConn.Write(data); wErr != nil {
			break
		}
	}

	_ = guacConn.Close()
	wg.Wait()
	m.sessions.MarkDetached(ls, wsID)
}

// guacInstruction 将 opcode 与参数编码为标准 Guacamole 协议指令：`len.val,len.val;`。
func guacInstruction(elems ...string) string {
	var b strings.Builder
	for i, el := range elems {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(len([]rune(el))))
		b.WriteByte('.')
		b.WriteString(el)
	}
	b.WriteByte(';')
	return b.String()
}

func readGuacInstruction(r *bufio.Reader) ([]string, error) {
	raw, err := readGuacInstructionRaw(r)
	if err != nil {
		return nil, err
	}
	return parseGuacInstruction(string(raw))
}

func readGuacInstructionRaw(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		lenStr, err := r.ReadString('.')
		if err != nil {
			return nil, err
		}
		out = append(out, lenStr...)
		n, err := strconv.Atoi(strings.TrimSuffix(lenStr, "."))
		if err != nil || n < 0 || n > 16<<20 {
			return nil, errors.New("invalid guacamole instruction length")
		}
		for i := 0; i < n; i++ {
			ch, _, rErr := r.ReadRune()
			if rErr != nil {
				return nil, rErr
			}
			out = append(out, string(ch)...)
		}
		delim, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		out = append(out, delim)
		if delim == ';' {
			return out, nil
		}
		if delim != ',' {
			return nil, errors.New("invalid guacamole delimiter")
		}
	}
}

func parseGuacInstruction(raw string) ([]string, error) {
	var elems []string
	runes := []rune(raw)
	i := 0
	for i < len(runes) {
		dot := i
		for dot < len(runes) && runes[dot] != '.' {
			dot++
		}
		if dot >= len(runes) {
			return nil, errors.New("malformed guacamole instruction")
		}
		n, err := strconv.Atoi(string(runes[i:dot]))
		if err != nil || n < 0 {
			return nil, errors.New("invalid length")
		}
		start := dot + 1
		end := start + n
		if end >= len(runes) {
			return nil, errors.New("truncated element")
		}
		elems = append(elems, string(runes[start:end]))
		delim := runes[end]
		i = end + 1
		if delim == ';' {
			break
		}
	}
	return elems, nil
}

// isGuacInternalInstruction 判断指令是否为 Guacamole.WebSocketTunnel 内部指令（空 opcode ""）。
func isGuacInternalInstruction(raw string) bool {
	elems, err := parseGuacInstruction(raw)
	return err == nil && len(elems) > 0 && elems[0] == ""
}

// isGuacWriteInstruction 判断浏览器发来的 Guacamole 指令是否包含输入或写入操作。
func isGuacWriteInstruction(raw string) bool {
	elems, err := parseGuacInstruction(raw)
	if err != nil || len(elems) == 0 {
		return true
	}
	switch elems[0] {
	case "key", "mouse", "clipboard", "file", "blob", "end", "argv", "audio":
		return true
	default:
		return false
	}
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// gatewayForRoute 为路由 route（domain.RouteSnapshot）选择与执行位置相同的网关，id（string）可指定实例。
// 返回已启用的网关，未找到或来源不匹配时拒绝，避免把凭据发送给其他执行主机。
func (m *Module) gatewayForRoute(id string, route domain.RouteSnapshot) (*domain.GatewayConfig, error) {
	list, err := m.st.ListGateways()
	if err != nil {
		return nil, err
	}
	for _, gw := range list {
		if !gw.Enabled || (id != "" && gw.ID != id) {
			continue
		}
		if route.ExecMode == "remote_host" {
			if gw.Kind == "remote" && gw.HostID != "" && gw.HostID == route.ExecHostID {
				return gw, nil
			}
		} else if gw.Kind != "remote" {
			return gw, nil
		}
	}
	return nil, errors.New("当前执行主机没有可用的 RDP 网关，请选择对应网关或改用原生客户端")
}
