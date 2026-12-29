package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

// ProbeResult 描述按需服务检测结果（节点在线、端口可达性、服务横幅/能力提示及失败分类）。
type ProbeResult struct {
	DeviceID      string    `json:"device_id"`
	Protocol      string    `json:"protocol"`
	TargetAddr    string    `json:"target_addr"`
	Port          int       `json:"port"`
	NodeOnline    bool      `json:"node_online"`
	Reachable     bool      `json:"reachable"`
	LatencyMS     int64     `json:"latency_ms"`
	Status        string    `json:"status"` // ok | offline | timeout | refused | denied | unknown | gateway_missing
	Banner        string    `json:"banner,omitempty"`
	Hint          string    `json:"hint,omitempty"`
	ErrorCategory string    `json:"error_category,omitempty"`
	ProbedAt      time.Time `json:"probed_at"`
	Cached        bool      `json:"cached"`
}

type probeCacheEntry struct {
	res       ProbeResult
	expiresAt time.Time
}

type probeCache struct {
	mu      sync.RWMutex
	entries map[string]probeCacheEntry
}

func newProbeCache() *probeCache {
	return &probeCache{entries: make(map[string]probeCacheEntry)}
}

func probeCacheKey(scopeKey, execMode, execHostID, targetAddr, protocol string, port int) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d", scopeKey, execMode, execHostID, targetAddr, protocol, port)
}

func (c *probeCache) Get(key string) (ProbeResult, bool) {
	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expiresAt) {
		return ProbeResult{}, false
	}
	res := e.res
	res.Cached = true
	return res, true
}

func (c *probeCache) Set(key string, res ProbeResult, ttl time.Duration) {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	c.mu.Lock()
	c.entries[key] = probeCacheEntry{res: res, expiresAt: time.Now().Add(ttl)}
	c.mu.Unlock()
}

func (c *probeCache) InvalidateAll() {
	c.mu.Lock()
	c.entries = make(map[string]probeCacheEntry)
	c.mu.Unlock()
}

// probeTargetPort 对当前受控组网设备执行按需 TCP 连通性与轻量协议横幅探测。
// 严格禁止对任意用户指定地址进行探测：targetAddr 必须由服务端从当前网络目录解析得到。
func (m *Module) probeTargetPort(
	ctx context.Context,
	snap *NetworkSnapshot,
	pol domain.AccessPolicy,
	deviceID, targetAddr, protocol string,
	port int,
	nodeOnline bool,
	force bool,
) ProbeResult {
	if port <= 0 {
		port = domain.DefaultPort(protocol)
	}
	scopeKey := scopeKeyFromSnapshot(snap)
	execMode := "local"
	execHostID := ""
	if snap != nil && snap.Remote {
		execMode = "remote_host"
		execHostID = snap.ExecHostID
	} else if m.isServerProfile() {
		execMode = "server_relay"
	}
	cacheKey := probeCacheKey(scopeKey, execMode, execHostID, targetAddr, protocol, port)
	if !force {
		if cached, ok := m.probeCache.Get(cacheKey); ok {
			return cached
		}
	}

	now := time.Now().UTC()
	res := ProbeResult{
		DeviceID:   deviceID,
		Protocol:   protocol,
		TargetAddr: targetAddr,
		Port:       port,
		NodeOnline: nodeOnline,
		ProbedAt:   now,
	}
	if !nodeOnline {
		res.Status = "offline"
		res.ErrorCategory = "node_offline"
		res.Hint = "节点当前处于离线状态，请先确认目标设备已启动并接入 Tailscale。"
		m.probeCache.Set(cacheKey, res, time.Duration(pol.Quotas.ProbeCacheSeconds)*time.Second)
		return res
	}
	if targetAddr == "" {
		res.Status = "unknown"
		res.ErrorCategory = "no_address"
		res.Hint = "节点未分配可用的组网地址。"
		return res
	}

	addr := net.JoinHostPort(targetAddr, fmt.Sprintf("%d", port))
	start := time.Now()
	var (
		conn net.Conn
		err  error
	)
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	if snap != nil && snap.Remote {
		jumpHost, jErr := m.getExecHost(snap.ExecHostID)
		if jErr != nil {
			res.Status = "denied"
			res.ErrorCategory = "jump_unavailable"
			res.Hint = "远端组网执行主机不可用（禁止静默回退直连）：" + jErr.Error()
			return res
		}
		jc, dErr := sshkit.DialContext(probeCtx, jumpHost, 4*time.Second)
		if dErr != nil {
			res.Status = "timeout"
			res.ErrorCategory = "jump_unreachable"
			res.Hint = "无法连接远端组网执行主机：" + dErr.Error()
			return res
		}
		defer jc.Close()
		conn, err = jc.DialTCP(probeCtx, addr, 3*time.Second)
	} else {
		dialer := net.Dialer{Timeout: 3 * time.Second}
		conn, err = dialer.DialContext(probeCtx, "tcp", addr)
	}
	res.LatencyMS = time.Since(start).Milliseconds()

	if err != nil {
		res.Reachable = false
		switch {
		case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(strings.ToLower(err.Error()), "connection refused"):
			res.Status = "refused"
			res.ErrorCategory = "port_refused"
			res.Hint = protocolEnableHint(protocol, port)
		case errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "i/o timeout"):
			res.Status = "timeout"
			res.ErrorCategory = "target_timeout"
			res.Hint = fmt.Sprintf("连接 %s 超时：请检查目标防火墙、Tailscale ACL 策略或子网路由。", addr)
		default:
			res.Status = "unknown"
			res.ErrorCategory = "dial_error"
			res.Hint = err.Error()
		}
		m.probeCache.Set(cacheKey, res, time.Duration(pol.Quotas.ProbeCacheSeconds)*time.Second)
		return res
	}
	defer conn.Close()

	res.Reachable = true
	res.Status = "ok"
	// 对 SSH 和 VNC 轻量读取首包横幅（500ms 超时），以便提示协议类型。
	if protocol == domain.ProtocolSSH || protocol == domain.ProtocolTailscaleSSH || protocol == domain.ProtocolSFTP || protocol == domain.ProtocolVNC {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		buf := make([]byte, 128)
		if n, rErr := conn.Read(buf); rErr == nil && n > 0 {
			line := strings.TrimSpace(strings.SplitN(string(buf[:n]), "\n", 2)[0])
			res.Banner = sanitizeBanner(line)
		}
	}
	if protocol == domain.ProtocolRDP {
		// 检查本机是否已配置可用 guacd 网关，未配置时给出内嵌/原生提示。
		if gws, _ := m.st.ListGateways(); len(gws) == 0 {
			res.Hint = "端口 3389 可达；如需浏览器内嵌 RDP，请先配置或安装 guacd 网关，或直接使用原生 RDP 客户端。"
		}
	}
	m.probeCache.Set(cacheKey, res, time.Duration(pol.Quotas.ProbeCacheSeconds)*time.Second)
	return res
}

func (m *Module) getExecHost(hostID string) (*model.Host, error) {
	if strings.TrimSpace(hostID) == "" {
		return nil, errors.New("未配置远端组网执行主机")
	}
	if m.Credentials == nil {
		return nil, errors.New("主机凭据解析器不可用")
	}
	return m.Credentials.GetHost(hostID)
}

func protocolEnableHint(protocol string, port int) string {
	switch protocol {
	case domain.ProtocolTailscaleSSH:
		return fmt.Sprintf("端口 %d 拒绝连接：目标设备可能未开启 Tailscale SSH（请在目标执行 tailscale set --ssh）或 sshd 未监听。", port)
	case domain.ProtocolSSH, domain.ProtocolSFTP:
		return fmt.Sprintf("端口 %d 拒绝连接：Linux 请确认 sshd 已启动；macOS 请在「系统设置 → 通用 → 共享」开启远程登录；如目标开启了 Tailscale SSH，普通 SSH 可能需要改为其他端口。", port)
	case domain.ProtocolRDP:
		return fmt.Sprintf("端口 %d 拒绝连接：Windows 请开启「远程桌面」并放行防火墙；Linux 请确认 xrdp 服务已启动。", port)
	case domain.ProtocolVNC:
		return fmt.Sprintf("端口 %d 拒绝连接：macOS 请在「系统设置 → 共享」开启「屏幕共享」；Linux 请确认 VNC 服务端（如 TigerVNC/x11vnc/wayvnc）正在监听。", port)
	default:
		return fmt.Sprintf("目标端口 %d 未监听服务。", port)
	}
}

func sanitizeBanner(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
		if b.Len() >= 80 {
			break
		}
	}
	return b.String()
}
