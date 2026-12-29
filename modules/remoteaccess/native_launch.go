package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

// NativeLaunchDescriptor 描述受控的原生桌面启动方式（绝不包含密码或任意命令）。
type NativeLaunchDescriptor struct {
	SessionID         string `json:"session_id"`
	Protocol          string `json:"protocol"` // rdp | vnc
	Available         bool   `json:"available"`
	ConnectHost       string `json:"connect_host,omitempty"`
	ConnectPort       int    `json:"connect_port,omitempty"`
	LaunchURI         string `json:"launch_uri,omitempty"`
	DownloadFileName  string `json:"download_file_name,omitempty"`
	DownloadContent   string `json:"download_content,omitempty"` // .rdp 文件内容，绝不含密码
	LocalForwardAddr  string `json:"local_forward_addr,omitempty"`
	RecommendEmbedded bool   `json:"recommend_embedded,omitempty"`
	StatusNote        string `json:"status_note"`
}

// buildNativeLaunch 根据访问端位置（同机回环 vs 跨机/手机）构建安全的原生桌面启动描述。
// 严格遵守方案 §3.1：
//   - 浏览器与服务器分离时，绝不把服务器回环地址交给手机或其他远端客户端；
//   - 下载的 .rdp 文件与 URI 绝不携带密码；
//   - 若无直达或同机受控回环路径，明确提示改用内嵌桌面。
func (m *Module) buildNativeLaunch(r *http.Request, ls *liveSession) (*NativeLaunchDescriptor, error) {
	ls.mu.Lock()
	proto := ls.Meta.Protocol
	targetAddr := ls.TargetAddr
	targetPort := ls.TargetPort
	username := ls.Meta.Username
	rdpDomain := ls.rdpDomain
	execMode := ls.Meta.Route.ExecMode
	execHostID := ls.Meta.Route.ExecHostID
	devName := ls.Meta.DeviceName
	existingFwd := ls.Meta.LocalForwardAddr
	ls.mu.Unlock()

	if proto != domain.ProtocolRDP && proto != domain.ProtocolVNC {
		return nil, errors.New("仅 RDP 与 VNC 桌面会话支持原生客户端启动")
	}

	sameHostClient := isLoopbackRequest(r)
	connectHost := targetAddr
	connectPort := targetPort
	localForwardAddr := existingFwd

	// 如果需要经服务器中转或经远端组网主机跳转：
	// 只有访问者与当前 Dashbord 进程在同一台机器上时，才允许创建受控的本地 127.0.0.1 临时转发。
	if execMode == "remote_host" || execMode == "server_relay" {
		if !sameHostClient {
			return &NativeLaunchDescriptor{
				SessionID:         ls.Meta.ID,
				Protocol:          proto,
				Available:         false,
				RecommendEmbedded: true,
				StatusNote:        "当前访问端与 Dashbord 服务器不在同一台设备上，无法将服务器回环转发交给本机原生客户端；请改用浏览器内嵌桌面，或先在本设备接入 Tailscale。",
			}, nil
		}
		if localForwardAddr == "" && execMode == "remote_host" {
			addr, err := m.startControlledLoopbackForward(ls, execHostID, targetAddr, targetPort)
			if err != nil {
				return &NativeLaunchDescriptor{
					SessionID:         ls.Meta.ID,
					Protocol:          proto,
					Available:         false,
					RecommendEmbedded: true,
					StatusNote:        "建立本机受控回环转发失败：" + err.Error() + "，建议改用内嵌桌面。",
				}, nil
			}
			localForwardAddr = addr
		}
		if localForwardAddr != "" {
			if h, pStr, err := net.SplitHostPort(localForwardAddr); err == nil {
				connectHost = h
				_, _ = fmt.Sscanf(pStr, "%d", &connectPort)
			}
		}
	}

	safeName := sanitizeFileToken(devName)
	desc := &NativeLaunchDescriptor{
		SessionID:        ls.Meta.ID,
		Protocol:         proto,
		Available:        true,
		ConnectHost:      connectHost,
		ConnectPort:      connectPort,
		LocalForwardAddr: localForwardAddr,
		StatusNote:       "已交给系统原生客户端（运行状态未知，密码需在原生客户端中输入）",
	}

	switch proto {
	case domain.ProtocolRDP:
		// 标准 .rdp 文件绝不写入 password 51 或明文凭据字段。
		var lines []string
		lines = append(lines, fmt.Sprintf("full address:s:%s:%d", connectHost, connectPort))
		if username != "" {
			if rdpDomain != "" {
				lines = append(lines, fmt.Sprintf("username:s:%s\\%s", rdpDomain, username))
			} else {
				lines = append(lines, fmt.Sprintf("username:s:%s", username))
			}
		}
		lines = append(lines,
			"prompt for credentials:i:1",
			"authentication level:i:2",
			"enablecredsspsupport:i:1",
			"audiomode:i:0",
			"redirectclipboard:i:1",
			"drivestoredirect:s:",
		)
		desc.DownloadFileName = fmt.Sprintf("%s.rdp", safeName)
		desc.DownloadContent = strings.Join(lines, "\r\n") + "\r\n"
		desc.LaunchURI = fmt.Sprintf("rdp://full%%20address=s:%s", url.QueryEscape(fmt.Sprintf("%s:%d", connectHost, connectPort)))
	case domain.ProtocolVNC:
		hostPort := net.JoinHostPort(connectHost, fmt.Sprintf("%d", connectPort))
		if username != "" {
			desc.LaunchURI = fmt.Sprintf("vnc://%s@%s", url.PathEscape(username), hostPort)
		} else {
			desc.LaunchURI = fmt.Sprintf("vnc://%s", hostPort)
		}
	}

	ls.mu.Lock()
	// 原生客户端没有浏览器流，启动成功后解除等候首次附着的计时器。
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
		ls.detachTimer = nil
	}
	ls.Meta.ResumeDeadline = nil
	ls.Meta.NativeLaunchPending = true
	ls.Meta.State = domain.SessionConnected
	ls.mu.Unlock()
	m.emitSessionChanged(ls.Meta.ID, domain.SessionConnected)
	return desc, nil
}

// startControlledLoopbackForward 仅绑定 127.0.0.1 随机端口并通过已验证的远端执行主机转发到单一固定目标。
func (m *Module) startControlledLoopbackForward(ls *liveSession, execHostID, targetAddr string, targetPort int) (string, error) {
	jumpHost, err := m.getExecHost(execHostID)
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	fwdCtx, cancel := context.WithCancel(context.Background())
	dest := net.JoinHostPort(targetAddr, fmt.Sprintf("%d", targetPort))

	ls.mu.Lock()
	ls.localForward = ln
	ls.forwardStop = cancel
	ls.Meta.LocalForwardAddr = ln.Addr().String()
	ls.mu.Unlock()

	go func() {
		defer ln.Close()
		for {
			localConn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				dialCtx, dCancel := context.WithTimeout(fwdCtx, 10*time.Second)
				defer dCancel()
				jc, jErr := sshkit.DialContext(dialCtx, jumpHost, 10*time.Second)
				if jErr != nil {
					return
				}
				defer jc.Close()
				remoteConn, rErr := jc.DialTCP(dialCtx, dest, 10*time.Second)
				if rErr != nil {
					return
				}
				defer remoteConn.Close()
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(remoteConn, c); done <- struct{}{} }()
				go func() { _, _ = io.Copy(c, remoteConn); done <- struct{}{} }()
				select {
				case <-done:
				case <-fwdCtx.Done():
				}
			}(localConn)
		}
	}()

	return ln.Addr().String(), nil
}

func isLoopbackRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	// 如果经由反向代理转发了非回环的真实客户端 IP，则视为跨机访问。
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if ip := net.ParseIP(first); ip != nil && !ip.IsLoopback() {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func sanitizeFileToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "remote-desktop"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "remote-desktop"
	}
	return out
}
