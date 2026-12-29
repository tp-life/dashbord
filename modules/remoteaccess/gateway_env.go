package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	wbevents "github.com/tp-life/workbench/events"

	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

// EnvironmentStatus 分开报告组件安装状态、运行状态、目标可达与协议能力（方案 §3.2）。
type EnvironmentStatus struct {
	OS                   string                  `json:"os"`
	ServerProfile        bool                    `json:"server_profile"`
	LocalInstallAllowed  bool                    `json:"local_install_allowed"`
	LocalServicesAllowed bool                    `json:"local_services_allowed"`
	Tailscale            ComponentStatus         `json:"tailscale"`
	Docker               ComponentStatus         `json:"docker"`
	Guacd                ComponentStatus         `json:"guacd"`
	NativeClients        map[string]string       `json:"native_clients"` // rdp/vnc: available | missing | unknown
	Protocols            map[string]ProtocolCaps `json:"protocols"`
	Gateways             []GatewayLiveStatus     `json:"gateways"`
	Quotas               map[string]any          `json:"quotas"`
}

// ComponentStatus 描述单个基础设施组件的安装、运行与可达状态。
type ComponentStatus struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
	Message   string `json:"message,omitempty"`
}

// ProtocolCaps 描述某种远程协议在当前环境下的能力状态。
type ProtocolCaps struct {
	EmbeddedAvailable bool   `json:"embedded_available"`
	NativeAvailable   string `json:"native_available"` // available | unknown | unavailable
	Notes             string `json:"notes,omitempty"`
}

// GatewayLiveStatus 返回已配置 RDP 网关的实时探测结果。
type GatewayLiveStatus struct {
	Config        domain.GatewayConfig `json:"config"`
	Reachable     bool                 `json:"reachable"`
	Running       bool                 `json:"running"`
	Version       string               `json:"version,omitempty"`
	Capabilities  string               `json:"capabilities,omitempty"`
	RouteVerified bool                 `json:"route_verified"`
	Message       string               `json:"message,omitempty"`
	ActiveDesktop int                  `json:"active_desktops"`
}

// GatewayTaskState 记录网关异步运维任务的步骤进度、日志摘要与取消句柄。
type GatewayTaskState struct {
	ID         string     `json:"id"`
	GatewayID  string     `json:"gateway_id"`
	Action     string     `json:"action"`
	Status     string     `json:"status"` // running | success | error | cancelled
	Step       string     `json:"step"`
	Logs       []string   `json:"logs"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	cancel     context.CancelFunc
}

// InspectEnvironment 采集本机及已配置网关的环境状态。
// 缺少 RDP 网关仅影响内嵌 RDP，不影响 SSH、SFTP、内嵌 VNC 与原生桌面入口。
func (m *Module) InspectEnvironment(ctx context.Context) EnvironmentStatus {
	localInstallOK := m.LocalInstallAllowed == nil || m.LocalInstallAllowed() == nil
	localSvcOK := m.LocalServicesAllowed == nil || m.LocalServicesAllowed() == nil

	tsStatus := ComponentStatus{Message: "未接入组网"}
	if m.Catalog != nil {
		if snap, err := m.Catalog.Snapshot(ctx); err == nil && snap != nil {
			tsStatus.Installed = snap.Enabled || snap.BackendState != ""
			tsStatus.Running = snap.Connected
			tsStatus.Reachable = snap.Connected
			tsStatus.Message = fmt.Sprintf("%s · %s", snap.Where, snap.BackendState)
		}
	}

	dockerStatus := m.probeLocalDocker(ctx, localSvcOK)
	gws, _ := m.st.ListGateways()
	gwLives := make([]GatewayLiveStatus, 0, len(gws))
	anyGuacdReady := false
	activeDesktops := m.sessions.ActiveDesktopCount()
	for _, g := range gws {
		live := m.probeGateway(ctx, *g)
		live.ActiveDesktop = activeDesktops
		if live.Reachable && g.Enabled {
			anyGuacdReady = true
		}
		gwLives = append(gwLives, live)
	}

	guacdStatus := ComponentStatus{
		Installed: len(gws) > 0,
		Running:   anyGuacdReady,
		Reachable: anyGuacdReady,
	}
	for _, live := range gwLives {
		if live.Version != "" && guacdStatus.Version == "" {
			guacdStatus.Version = live.Version
		}
	}
	if anyGuacdReady {
		guacdStatus.Message = "已就绪，可用于内嵌 RDP 桌面"
		if guacdStatus.Version != "" {
			guacdStatus.Message += "（" + guacdStatus.Version + "）"
		}
	} else if len(gws) > 0 {
		guacdStatus.Message = "已配置网关，但当前不可达或已停用"
	} else {
		guacdStatus.Message = "未配置 guacd 网关（仅影响浏览器内嵌 RDP；SSH、SFTP、内嵌 VNC 与原生桌面不受影响）"
	}

	// 普通浏览器无法探测系统已安装的原生应用，本机桌面端可作参考提示，跨机返回 unknown。
	nativeRDPCap := "unknown"
	nativeVNCCap := "unknown"
	if !m.isServerProfile() && runtime.GOOS == "darwin" {
		nativeVNCCap = "available"
	}

	pol, _ := m.st.GetPolicy()
	usedT, usedD, usedF := m.sessions.QuotaStats()

	return EnvironmentStatus{
		OS:                   runtime.GOOS,
		ServerProfile:        m.isServerProfile(),
		LocalInstallAllowed:  localInstallOK,
		LocalServicesAllowed: localSvcOK,
		Tailscale:            tsStatus,
		Docker:               dockerStatus,
		Guacd:                guacdStatus,
		NativeClients: map[string]string{
			"rdp": nativeRDPCap,
			"vnc": nativeVNCCap,
		},
		Protocols: map[string]ProtocolCaps{
			"ssh":           {EmbeddedAvailable: true, NativeAvailable: "available", Notes: "内置 xterm.js 与 Go SSH 会话引擎，无需额外网关"},
			"tailscale_ssh": {EmbeddedAvailable: tsStatus.Running, NativeAvailable: "available", Notes: "依赖目标节点启用 Tailscale SSH；支持身份复核"},
			"sftp":          {EmbeddedAvailable: true, NativeAvailable: "available", Notes: "复用受权 SSH 通道，受本机文件传输策略控制"},
			"vnc":           {EmbeddedAvailable: true, NativeAvailable: nativeVNCCap, Notes: "内置二进制 RFB 转发与服务端只读过滤，无需额外网关"},
			"rdp":           {EmbeddedAvailable: anyGuacdReady, NativeAvailable: nativeRDPCap, Notes: guacdStatus.Message},
		},
		Gateways: gwLives,
		Quotas: map[string]any{
			"used_terminals": usedT,
			"max_terminals":  pol.Quotas.Normalized().MaxTerminals,
			"used_desktops":  usedD,
			"max_desktops":   pol.Quotas.Normalized().MaxDesktops,
			"used_transfers": usedF,
			"max_transfers":  pol.Quotas.Normalized().MaxTransfers,
		},
	}
}

func (m *Module) probeLocalDocker(ctx context.Context, allowed bool) ComponentStatus {
	if !allowed {
		return ComponentStatus{Message: "当前宿主策略不允许本机执行 Docker 检测"}
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return ComponentStatus{Installed: false, Message: "未检测到 docker 命令"}
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pCtx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err != nil {
		return ComponentStatus{Installed: true, Running: false, Message: "Docker 已安装但守护进程未运行"}
	}
	ver := strings.TrimSpace(string(out))
	return ComponentStatus{Installed: true, Running: true, Reachable: true, Version: ver, Message: "Docker 可用 (" + ver + ")"}
}

func (m *Module) probeGateway(ctx context.Context, g domain.GatewayConfig) GatewayLiveStatus {
	res := GatewayLiveStatus{Config: g}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	var (
		conn net.Conn
		err  error
	)
	if g.Kind == "remote" {
		h, hErr := m.getExecHost(g.HostID)
		if hErr != nil {
			res.Message = "远程网关主机不可用：" + hErr.Error()
			return res
		}
		jc, dErr := sshkit.DialContext(pCtx, h, 4*time.Second)
		if dErr != nil {
			res.Message = "无法连接远程网关 SSH 主机：" + dErr.Error()
			return res
		}
		defer jc.Close()
		conn, err = jc.DialTCP(pCtx, g.Addr, 3*time.Second)
	} else {
		dialer := net.Dialer{Timeout: 3 * time.Second}
		conn, err = dialer.DialContext(pCtx, "tcp", g.Addr)
	}
	if err != nil {
		res.Message = "无法连接 guacd：" + err.Error()
		return res
	}
	_ = conn.Close()
	res.Reachable = true
	res.Running = true
	res.RouteVerified = true
	res.Message = "guacd 监听正常"

	// 探测 guacd 版本并评估 NLA / 证书指纹 / 声音 / 虚拟盘能力。
	if ver := m.probeGuacdVersion(pCtx, g); ver != "" {
		res.Version = ver
		res.Config.Version = ver
		res.Capabilities = evaluateGuacdCapabilities(ver)
	}

	// 环境页没有当前目标。网关端口连通不代表容器能访问所选节点。
	res.RouteVerified = false
	res.Message += "；目标路由将在准备连接时核对"
	return res
}

func (m *Module) probeGuacdVersion(ctx context.Context, g domain.GatewayConfig) string {
	var raw string
	switch g.Kind {
	case "remote":
		h, err := m.getExecHost(g.HostID)
		if err != nil {
			return ""
		}
		jc, err := sshkit.DialContext(ctx, h, 4*time.Second)
		if err != nil {
			return ""
		}
		defer jc.Close()
		if g.ContainerName != "" {
			if out, err := jc.Run("docker exec " + sshkit.ShellQuote(g.ContainerName) + " guacd -v 2>&1"); err == nil {
				raw = out
			}
		} else if out, err := jc.Run("guacd -v 2>&1"); err == nil {
			raw = out
		}
	case "docker":
		if m.LocalServicesAllowed != nil && m.LocalServicesAllowed() != nil {
			return ""
		}
		if g.ContainerName != "" {
			if out, err := exec.CommandContext(ctx, "docker", "exec", g.ContainerName, "guacd", "-v").CombinedOutput(); err == nil {
				raw = string(out)
			}
		}
	case "local":
		if m.LocalServicesAllowed != nil && m.LocalServicesAllowed() != nil {
			return ""
		}
		if out, err := exec.CommandContext(ctx, "guacd", "-v").CombinedOutput(); err == nil {
			raw = string(out)
		}
	}
	raw = strings.TrimSpace(raw)
	if idx := strings.Index(raw, "\n"); idx > 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	return raw
}

func evaluateGuacdCapabilities(ver string) string {
	low := strings.ToLower(ver)
	if strings.Contains(low, "1.5") || strings.Contains(low, "1.6") || strings.Contains(low, "1.7") {
		return "支持 NLA、证书指纹固定（cert-fingerprints）、音频输出与隔离虚拟盘"
	}
	if strings.Contains(low, "1.4") || strings.Contains(low, "1.3") {
		return "基础 RDP 可用；建议升级至 guacd >= 1.5 以获得完整证书指纹与现代 FreeRDP 支持"
	}
	return "已检测到 guacd，建议保持 >= 1.5 版本以支持 NLA 与证书指纹校验"
}

// probeDockerGatewayRoute 根据 route（实际目标地址和端口）检测容器 g 到 RDP 的 TCP 通路。
// ctx 限制探测时间，返回是否已证实和提示。工具不可用时保留未知状态，不推测其他节点或默认路由。
func (m *Module) probeDockerGatewayRoute(ctx context.Context, g domain.GatewayConfig, route domain.RouteSnapshot) (bool, string) {
	if m.LocalServicesAllowed != nil && m.LocalServicesAllowed() != nil {
		return false, "宿主策略限制容器检测，目标路由尚未验证"
	}
	if net.ParseIP(route.TargetAddr) == nil || route.TargetPort < 1 || route.TargetPort > 65535 {
		return false, "未提供有效的目标地址与端口"
	}
	container := firstNonEmpty(g.ContainerName, "dashbord-guacd")
	if !gatewayContainerName.MatchString(container) {
		return false, "容器名称不合法"
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	err := m.runDockerCmd(probe, &g, []string{"exec", container, "nc", "-z", "-w", "2", route.TargetAddr, strconv.Itoa(route.TargetPort)})
	if err != nil {
		return false, "容器到目标端口的连接未验证，请检查容器路由、目标服务及 nc 工具"
	}
	return true, "容器已能连接所选目标端口"
}

var gatewayContainerName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")

// sweepIdleGateways 在无活跃内嵌桌面会话超过设定空闲时长后，自动停止托管的 RDP 网关实例以节省资源。
func (m *Module) sweepIdleGateways(ctx context.Context) {
	if m.sessions != nil && m.sessions.ActiveDesktopCount() > 0 {
		m.mu.Lock()
		m.lastDesktopAt = time.Now()
		m.mu.Unlock()
		return
	}
	m.mu.RLock()
	lastActive := m.lastDesktopAt
	m.mu.RUnlock()
	if lastActive.IsZero() {
		return
	}
	gws, err := m.st.ListGateways()
	if err != nil || len(gws) == 0 {
		return
	}
	now := time.Now()
	for _, gw := range gws {
		if !gw.Managed || !gw.Enabled || gw.IdleStopMinutes <= 0 {
			continue
		}
		if now.Sub(lastActive) < time.Duration(gw.IdleStopMinutes)*time.Minute {
			continue
		}
		if gw.Kind != "remote" && m.LocalServicesAllowed != nil && m.LocalServicesAllowed() != nil {
			continue
		}
		stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		live := m.probeGateway(stopCtx, *gw)
		if live.Running {
			if err := m.execGatewayAction(stopCtx, gw, "stop"); err == nil {
				m.emitChanged(fmt.Sprintf("托管 RDP 网关 %s 已空闲超过 %d 分钟并自动停止", gw.Name, gw.IdleStopMinutes))
			}
		}
		cancel()
	}
}

// GetGatewayTask 查询指定网关运维任务的最新进度与日志摘要。
func (m *Module) GetGatewayTask(taskID string) (*GatewayTaskState, bool) {
	m.gwTasksMu.Lock()
	defer m.gwTasksMu.Unlock()
	st, ok := m.gwTasks[taskID]
	if !ok {
		return nil, false
	}
	cp := *st
	cp.Logs = append([]string(nil), st.Logs...)
	cp.cancel = nil
	return &cp, true
}

// CancelGatewayTask 取消正在执行的网关异步运维任务。
func (m *Module) CancelGatewayTask(taskID string) bool {
	m.gwTasksMu.Lock()
	st, ok := m.gwTasks[taskID]
	if !ok {
		m.gwTasksMu.Unlock()
		return false
	}
	cancel := st.cancel
	m.gwTasksMu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

func (m *Module) appendGatewayTaskLog(taskID, step, msg string) {
	m.gwTasksMu.Lock()
	if st, ok := m.gwTasks[taskID]; ok {
		if step != "" {
			st.Step = step
		}
		if msg != "" {
			st.Logs = append(st.Logs, msg)
			if len(st.Logs) > 40 {
				st.Logs = st.Logs[len(st.Logs)-40:]
			}
		}
	}
	m.gwTasksMu.Unlock()
}

// RunGatewayAction 异步执行受控网关运维动作并通过工作台任务事件报告进度。
// 仅管理 Managed=true 的实例，且本机安装/启停动作严格受宿主能力限制（拒绝时返回 403 POLICY_DENIED）。
func (m *Module) RunGatewayAction(ctx context.Context, gatewayID, action string, confirmActive bool) (string, error) {
	gw, err := m.st.GetGateway(gatewayID)
	if err != nil {
		return "", errors.New("未找到指定网关")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "check":
		// 只读检测无需写权限或托管标记。
	case "start", "stop", "install_docker", "install_local", "upgrade", "uninstall":
		if !gw.Managed {
			return "", fmt.Errorf("%w: 仅允许运维由本工具托管的网关实例，外部已有网关请在对应主机自行管理", domain.ErrPolicyDenied)
		}
		if (action == "stop" || action == "uninstall") && m.sessions.ActiveDesktopCount() > 0 && !confirmActive {
			return "", fmt.Errorf("%w: 当前有 %d 个活跃内嵌桌面会话，停止或卸载将中断画面，请明确确认后重试", domain.ErrInvalidInput, m.sessions.ActiveDesktopCount())
		}
		if gw.Kind != "remote" {
			if action == "install_docker" || action == "install_local" || action == "upgrade" || action == "uninstall" {
				if m.LocalInstallAllowed != nil {
					if err := m.LocalInstallAllowed(); err != nil {
						return "", fmt.Errorf("%w: %v", domain.ErrPolicyDenied, err)
					}
				}
			} else if m.LocalServicesAllowed != nil {
				if err := m.LocalServicesAllowed(); err != nil {
					return "", fmt.Errorf("%w: %v", domain.ErrPolicyDenied, err)
				}
			}
		}
	default:
		return "", fmt.Errorf("%w: 不支持的网关动作: %s", domain.ErrInvalidInput, action)
	}

	taskID := uuid.NewString()
	runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	now := time.Now().UTC()
	state := &GatewayTaskState{
		ID:        taskID,
		GatewayID: gatewayID,
		Action:    action,
		Status:    "running",
		Step:      "准备执行 " + action,
		Logs:      []string{"已开始任务：" + gw.Name + " (" + action + ")"},
		StartedAt: now,
		cancel:    cancel,
	}
	m.gwTasksMu.Lock()
	if m.gwTasks == nil {
		m.gwTasks = make(map[string]*GatewayTaskState)
	}
	m.gwTasks[taskID] = state
	m.gwTasksMu.Unlock()

	task := wbevents.Task{
		ID:        taskID,
		Kind:      "remote_access_gateway",
		Module:    m.ID(),
		Title:     fmt.Sprintf("RDP 网关 %s · %s", gw.Name, action),
		Status:    "running",
		StartedAt: now,
	}
	if m.Bus != nil {
		m.Bus.Publish(wbevents.TaskEvent(task, true))
	}

	go func() {
		defer cancel()
		m.appendGatewayTaskLog(taskID, "执行运维命令", "正在执行网关操作 "+action)
		err := m.execGatewayAction(runCtx, gw, action)
		if err == nil && (action == "install_docker" || action == "install_local" || action == "start" || action == "upgrade") {
			m.appendGatewayTaskLog(taskID, "复检连通性", "操作完成，正在复检 guacd 连通性与版本...")
			probeCtx, pCancel := context.WithTimeout(context.Background(), 6*time.Second)
			live := m.probeGateway(probeCtx, *gw)
			pCancel()
			if live.Version != "" {
				gw.Version = live.Version
				_, _ = m.st.SaveGateway(gw)
			}
			m.appendGatewayTaskLog(taskID, "复检完成", live.Message)
		}
		doneAt := time.Now().UTC()
		task.FinishedAt = &doneAt
		m.gwTasksMu.Lock()
		st := m.gwTasks[taskID]
		st.FinishedAt = &doneAt
		st.cancel = nil
		if errors.Is(err, context.Canceled) {
			task.Status = "cancelled"
			task.Message = "任务已被用户取消"
			st.Status = "cancelled"
			st.Step = "已取消"
			st.Error = task.Message
		} else if err != nil {
			task.Status = "error"
			task.Message = err.Error()
			st.Status = "error"
			st.Step = "失败"
			st.Error = err.Error()
		} else {
			task.Status = "success"
			task.Message = "操作已完成"
			st.Status = "success"
			st.Step = "已完成"
		}
		m.gwTasksMu.Unlock()
		if m.Bus != nil {
			m.Bus.Publish(wbevents.TaskEvent(task, false))
		}
		m.emitChanged("RDP 网关状态已更新")
	}()

	_ = ctx
	return taskID, nil
}

func (m *Module) execGatewayAction(ctx context.Context, gw *domain.GatewayConfig, action string) error {
	if action == "check" {
		live := m.probeGateway(ctx, *gw)
		if !live.Reachable {
			return errors.New(live.Message)
		}
		return nil
	}

	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	if !gw.Managed || gw.ID == "" || gw.Kind == "existing" {
		return domain.ErrPolicyDenied
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	container := strings.TrimSpace(gw.ContainerName)
	if container == "" {
		container = "dashbord-guacd"
	}
	// 默认仅绑定回环地址，防止未认证的 guacd 端口暴露到局域网或公网。
	bindAddr := gw.Addr
	if bindAddr == "" {
		bindAddr = "127.0.0.1:4822"
	}
	hostPart, portPart, splitErr := net.SplitHostPort(bindAddr)
	port, portErr := strconv.Atoi(portPart)
	if splitErr != nil || portErr != nil || port < 1 || port > 65535 || !gatewayContainerName.MatchString(container) {
		return domain.ErrInvalidInput
	}
	if hostPart != "127.0.0.1" && hostPart != "localhost" {
		return errors.New("安全限制：受管 guacd 网关必须仅绑定回环地址（127.0.0.1），远程网关请通过 SSH 隧道接入")
	}

	// 本机原生 guacd 服务维护（不经 Docker）。
	if gw.Kind == "local" {
		return m.execLocalNativeGuacd(ctx, gw.ID, portPart, action)
	}
	if gw.Kind != "docker" && gw.Kind != "remote" {
		return domain.ErrPolicyDenied
	}
	// 仅依据名称操作可能误删已有容器。校验创建标签后，后续变更只能使用不可变容器标识。
	instance := ""
	if action != "install_docker" {
		var err error
		instance, err = m.ownedContainer(ctx, gw, container)
		if err != nil {
			return err
		}
	}

	driveRoot := m.virtualDriveRoot()
	buildRunArgs := func(name string) []string {
		args := []string{
			"run", "-d", "--name", name, "--label", "dashbord.gateway=" + gw.ID, "--restart", "unless-stopped",
			"-p", fmt.Sprintf("127.0.0.1:%s:4822", portPart),
		}
		// 仅本机 Docker 挂载按会话隔离的虚拟盘根目录，使容器内 guacd 与宿主共享隔离目录。
		if gw.Kind == "docker" && driveRoot != "" {
			args = append(args, "-v", fmt.Sprintf("%s:%s", driveRoot, driveRoot))
		}
		args = append(args, "guacamole/guacd:latest")
		return args
	}

	switch action {
	case "install_docker":
		// 创建失败时同名资源可能早已存在，不能按名称强制删除。
		return m.runDockerCmd(ctx, gw, buildRunArgs(container))
	case "start", "stop":
		return m.runDockerCmd(ctx, gw, []string{action, instance})
	case "upgrade":
		if err := m.runDockerCmd(ctx, gw, []string{"pull", "guacamole/guacd:latest"}); err != nil {
			return err
		}
		backupName := container + "-prev-" + uuid.NewString()
		if err := m.runDockerCmd(ctx, gw, []string{"rename", instance, backupName}); err != nil {
			return err
		}
		rollback, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := m.runDockerCmd(ctx, gw, []string{"stop", instance}); err != nil {
			_ = m.runDockerCmd(rollback, gw, []string{"rename", instance, container})
			return err
		}
		if err := m.runDockerCmd(ctx, gw, buildRunArgs(container)); err != nil {
			if id, checkErr := m.ownedContainer(rollback, gw, container); checkErr == nil && id != instance {
				_ = m.runDockerCmd(rollback, gw, []string{"rm", "-f", id})
			}
			restore := m.runDockerCmd(rollback, gw, []string{"rename", instance, container})
			start := m.runDockerCmd(rollback, gw, []string{"start", instance})
			return errors.Join(err, restore, start)
		}
		return m.runDockerCmd(ctx, gw, []string{"rm", instance})
	case "uninstall":
		return m.runDockerCmd(ctx, gw, []string{"rm", "-f", instance})
	}
	return fmt.Errorf("不支持的网关动作: %s", action)
}

// ownedContainer 读取网关 gw 的容器 name（字符串）的真实标识与创建标签。
// 使用 ctx 取消命令，返回不可变标识。缺少归属凭证、标签不符或读取失败时拒绝管理。
func (m *Module) ownedContainer(ctx context.Context, gw *domain.GatewayConfig, name string) (string, error) {
	out, err := m.dockerOutput(ctx, gw, []string{"inspect", "--type", "container", "--format", `{{.Id}} {{index .Config.Labels "dashbord.gateway"}}`, name})
	fields := strings.Fields(out)
	if err != nil || len(fields) != 2 || fields[1] != gw.ID || !dockerID.MatchString(fields[0]) {
		return "", fmt.Errorf("%w: 未能确认容器归属，已有实例请按外部网关接入", domain.ErrPolicyDenied)
	}
	return fields[0], nil
}

var dockerID = regexp.MustCompile("^[0-9a-f]{64}$")

// runDockerCmd 在 gw 指定位置以 ctx 执行 args 参数，忽略正常输出，返回命令错误。
func (m *Module) runDockerCmd(ctx context.Context, gw *domain.GatewayConfig, args []string) error {
	_, err := m.dockerOutput(ctx, gw, args)
	return err
}

// dockerOutput 以 ctx 限制执行时间，在 gw 所属宿主运行参数列表 args。返回标准输出和拨号或命令错误。
func (m *Module) dockerOutput(ctx context.Context, gw *domain.GatewayConfig, args []string) (string, error) {
	if gw.Kind == "remote" {
		h, err := m.getExecHost(gw.HostID)
		if err != nil {
			return "", err
		}
		cli, err := sshkit.DialContext(ctx, h, 12*time.Second)
		if err != nil {
			return "", err
		}
		defer cli.Close()
		var quoted []string
		for _, a := range args {
			quoted = append(quoted, sshkit.ShellQuote(a))
		}
		return cli.RunSudoStream(ctx, "docker "+strings.Join(quoted, " "), func(string) {})
	}
	if m.runner != nil {
		out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: "docker", Args: args})
		return string(out), err
	}
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	return string(out), err
}

// execLocalNativeGuacd 管理当前进程创建的前台实例。ctx 控制启动等待，id、portPart、action 为网关标识、端口和动作。
// 调用者持有 gatewayMu，返回安装、监听或进程归属错误。已有系统服务由系统管理，禁止接管同名实例。
func (m *Module) execLocalNativeGuacd(ctx context.Context, id, portPart, action string) error {
	run := func(name string, args ...string) error {
		if m.runner != nil {
			_, err := m.runner.Run(ctx, cmdkit.Cmd{Name: name, Args: args})
			return err
		}
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch action {
	case "install_local":
		if runtime.GOOS == "darwin" {
			if _, err := exec.LookPath("brew"); err == nil {
				return run("brew", "install", "guacamole-server")
			}
		} else if runtime.GOOS == "linux" {
			if _, err := exec.LookPath("apt-get"); err == nil {
				return run("apt-get", "install", "-y", "guacd")
			}
			if _, err := exec.LookPath("dnf"); err == nil {
				return run("dnf", "install", "-y", "guacd")
			}
		}
		return errors.New("未找到受支持的本机包管理器（brew/apt-get/dnf），请手动安装 guacamole-server 或改用 Docker 网关")
	case "upgrade", "uninstall":
		return errors.New("系统软件包可能由多个实例共享，请使用系统包管理器维护；独立升级和卸载可使用受管 Docker 网关")
	case "stop":
		cmd := m.nativeProcesses[id]
		if cmd == nil {
			return errors.New("没有当前宿主启动的对应网关进程")
		}
		return cmd.Process.Kill()
	case "start":
		if m.nativeProcesses[id] != nil {
			return errors.New("该实例已在运行")
		}
		addr := net.JoinHostPort("127.0.0.1", portPart)
		// 先检查端口空闲，防止把用户已有的服务报告为本次启动成功。
		check, err := net.Listen("tcp4", addr)
		if err != nil {
			return err
		}
		_ = check.Close()
		cmd := exec.Command("guacd", "-f", "-b", "127.0.0.1", "-l", portPart)
		if err := cmd.Start(); err != nil {
			return err
		}
		if m.nativeProcesses == nil {
			m.nativeProcesses = make(map[string]*exec.Cmd)
		}
		m.nativeProcesses[id] = cmd
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
			m.gatewayMu.Lock()
			if m.nativeProcesses[id] == cmd {
				delete(m.nativeProcesses, id)
			}
			m.gatewayMu.Unlock()
		}()
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return errors.New("受管网关在完成监听前退出")
			case <-wait.Done():
				_ = cmd.Process.Kill()
				return wait.Err()
			case <-tick.C:
				if c, e := net.DialTimeout("tcp", addr, 200*time.Millisecond); e == nil {
					_ = c.Close()
					return nil
				}
			}
		}
	default:
		return domain.ErrInvalidInput
	}
}
