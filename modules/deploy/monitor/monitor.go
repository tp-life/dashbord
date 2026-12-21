package monitor

import (
	"context"
	"errors"
	"fmt"
	"github.com/tp-life/dashbord/modules/deploy/records"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/modules/hostkit/svcmgr"
)

// LocalProcessController bridges process_mode="process" on __local__ deployments with the panel's
// supervised local service module (localsvc) without introducing circular imports.
type LocalProcessController interface {
	DeployProcess(ctx context.Context, proj *model.ProjectRef, dep *model.Deployment) (serviceID string, err error)
	ControlProcess(ctx context.Context, dep *model.Deployment, action string) error
	ProcessStatus(ctx context.Context, dep *model.Deployment) (status, msg string)
	RemoveProcess(ctx context.Context, dep *model.Deployment) error
	ProcessLogs(ctx context.Context, dep *model.Deployment, follow bool, n int) (io.ReadCloser, error)
}

var (
	localProcMu   sync.RWMutex
	localProcCtrl LocalProcessController
)

// SetLocalProcessController registers the process-wide LocalProcessController (wired by main).
func SetLocalProcessController(ctrl LocalProcessController) {
	localProcMu.Lock()
	localProcCtrl = ctrl
	localProcMu.Unlock()
}

// GetLocalProcessController returns the registered LocalProcessController, if any.
func GetLocalProcessController() LocalProcessController {
	localProcMu.RLock()
	defer localProcMu.RUnlock()
	return localProcCtrl
}

type ProbeResult struct {
	Host       *model.Host `json:"host"`
	SSHOK      bool        `json:"ssh_ok"`
	SudoOK     bool        `json:"sudo_ok"`
	SudoNotice string      `json:"sudo_notice,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// ProbeHost connects via SSH, tests sudo privilege escalation, and collects OS/arch/uptime/metrics/tools.
func ProbeHost(ctx context.Context, st records.Records, hostID string) (*ProbeResult, error) {
	if model.IsLocalHostID(hostID) {
		lh := st.LocalHost()
		lc := sshkit.NewLocalClient(lh)
		sudoOK := os.Geteuid() == 0
		sudoNotice := ""
		if !sudoOK {
			sOut, sErr := lc.RunSudo("id -u")
			if sErr == nil && lastLine(sOut) == "0" {
				sudoOK = true
			} else {
				sudoNotice = "本机托管进程默认无需 sudo；使用系统服务或系统 Caddy 时可在「本机服务 › 设置」保存 sudo 密码"
			}
		}
		return &ProbeResult{
			Host:       lh,
			SSHOK:      true,
			SudoOK:     sudoOK,
			SudoNotice: sudoNotice,
		}, nil
	}
	host, err := st.GetHost(hostID)
	if err != nil {
		return nil, err
	}
	res, client, err := probeAndKeepClient(ctx, st, host)
	if client != nil {
		_ = client.Close()
	}
	return res, err
}

// probeAndKeepClient probes host and, when SSH succeeded, returns the still-open client so callers
// (InspectAll) can reuse the connection for deployment checks instead of dialing a second time.
// The caller must Close the returned client when it is non-nil.
func probeAndKeepClient(ctx context.Context, st records.Records, host *model.Host) (*ProbeResult, *sshkit.Client, error) {
	client, err := sshkit.DialContext(ctx, host, 10*time.Second)
	if err != nil {
		updated, _ := st.UpdateHostProbe(host.ID, host.OSInfo, host.Arch, host.LastBootTime, host.UptimeText,
			host.CPUUsage, host.MemUsage, host.DiskUsage, host.InstalledTools, "offline", err.Error())
		if updated == nil {
			updated = host
		}
		return &ProbeResult{
			Host:  updated,
			SSHOK: false,
			Error: err.Error(),
		}, nil, nil
	}
	res, err := probeWithClient(st, host, client)
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return res, client, nil
}

func probeWithClient(st records.Records, host *model.Host, client *sshkit.Client) (*ProbeResult, error) {
	probeScript := hostProbeScript
	out, runErr := client.RunPOSIXScript(probeScript)
	if runErr != nil {
		updated, _ := st.UpdateHostProbe(host.ID, host.OSInfo, host.Arch, host.LastBootTime, host.UptimeText,
			host.CPUUsage, host.MemUsage, host.DiskUsage, host.InstalledTools, "offline", runErr.Error())
		if updated == nil {
			updated = host
		}
		return &ProbeResult{Host: updated, SSHOK: true, Error: runErr.Error()}, nil
	}

	kv := parseKV(out)
	arch := normalizeArch(kv["ARCH"])
	cpu := parseFloat(kv["CPU"])
	mem := parseFloat(kv["MEM"])
	disk := parseFloat(kv["DISK"])
	tools := parseTools(kv["TOOLS"])
	comps := ParseComponents(kv)

	// Verify sudo privilege
	sudoOK := true
	sudoNotice := ""
	if host.Username != "root" {
		sOut, sErr := client.RunSudo("id -u")
		if sErr != nil || lastLine(sOut) != "0" {
			sudoOK = false
			sudoNotice = sudoFailureNotice(host, kv["OS_FAMILY"], sOut, sErr)
		}
	}

	if fam := normalizeFamily(kv["OS_FAMILY"]); fam != "" && fam != host.OSFamily {
		if err := st.SetHostOSFamily(host.ID, fam); err != nil {
			return nil, err
		}
	}
	updated, err := st.UpdateHostProbe(host.ID, kv["OS_INFO"], arch, kv["BOOT_TIME"], kv["UPTIME_TXT"],
		cpu, mem, disk, tools, "online", sudoNotice)
	if err != nil {
		return nil, err
	}
	if ips := ParseIPs(kv["TS_IPS"]); strings.Join(ips, " ") != strings.Join(updated.TailscaleIPs, " ") {
		if err := st.SetHostTailscaleIPs(host.ID, ips); err == nil {
			updated.TailscaleIPs = ips
		}
	}
	if err := st.SetHostComponents(host.ID, comps); err == nil {
		updated.Components = comps
	}

	return &ProbeResult{
		Host:       updated,
		SSHOK:      true,
		SudoOK:     sudoOK,
		SudoNotice: sudoNotice,
	}, nil
}

func runDockerOnTarget(client sshkit.Target, cmd string) (string, error) {
	if client.IsLocal() && !sshkit.LocalDockerNeedsSudo(client) {
		return client.Run(cmd)
	}
	return client.RunSudo(cmd)
}

// CheckDeploymentStatus inspects the live runtime state of a single deployment on its target host.
func CheckDeploymentStatus(ctx context.Context, st records.Records, deploymentID string) (*model.Deployment, error) {
	return CheckDeploymentStatusWithController(ctx, st, GetLocalProcessController(), deploymentID)
}

func CheckDeploymentStatusWithController(ctx context.Context, st records.Records, ctrl LocalProcessController, deploymentID string) (*model.Deployment, error) {
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	client, err := sshkit.ConnectTarget(ctx, host, 10*time.Second)
	if err != nil {
		_ = st.UpdateDeploymentRuntime(dep.ID, "", "unknown", "SSH 无法连接: "+err.Error(), false)
		return st.GetDeployment(dep.ID)
	}
	defer client.Close()

	return CheckDeploymentWithController(ctx, st, client, ctrl, dep)
}

func CheckDeploymentWithClient(st records.Records, client sshkit.Target, dep *model.Deployment) (*model.Deployment, error) {
	return CheckDeploymentWithController(context.Background(), st, client, GetLocalProcessController(), dep)
}

func CheckDeploymentWithController(ctx context.Context, st records.Records, client sshkit.Target, ctrl LocalProcessController, dep *model.Deployment) (*model.Deployment, error) {
	if ctrl == nil {
		ctrl = GetLocalProcessController()
	}
	depDir := dep.EffectiveRemoteDir()
	var status, msg string
	switch dep.ProcessMode {
	case "process":
		if ctrl == nil {
			status = "unknown"
			msg = "本机服务管理组件未启用"
		} else {
			status, msg = ctrl.ProcessStatus(ctx, dep)
		}
	case "systemd":
		status, msg = svcmgr.Status(client, dep)
	case "docker":
		cname := dep.EffectiveContainerName()
		if dep.DockerConfig.DeployMode == "compose" {
			out, err := runDockerOnTarget(client, fmt.Sprintf("docker compose -p %s ps --format '{{.Name}}|{{.State}}|{{.Status}}' 2>/dev/null || true", sshkit.ShellQuote(cname)))
			lines := []string{}
			runningCount := 0
			for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
				ln = strings.TrimSpace(ln)
				if ln == "" {
					continue
				}
				lines = append(lines, ln)
				if strings.Contains(strings.ToLower(ln), "|running|") || strings.Contains(strings.ToLower(ln), "up ") {
					runningCount++
				}
			}
			if err == nil && runningCount > 0 {
				status = "running"
				msg = fmt.Sprintf("docker compose 运行中 (%d/%d 容器)", runningCount, len(lines))
			} else if len(lines) > 0 {
				status = "stopped"
				msg = fmt.Sprintf("docker compose 未运行 (%d 个容器已停止)", len(lines))
			} else {
				status = "stopped"
				msg = "docker compose 尚未部署或已清理"
			}
		} else {
			out, err := runDockerOnTarget(client, fmt.Sprintf("docker inspect -f '{{.State.Status}}|{{.State.Running}}|{{.Config.Image}}' %s 2>/dev/null", sshkit.ShellQuote(cname)))
			if err != nil {
				status = "stopped"
				msg = fmt.Sprintf("docker 容器 %s 不存在或未部署", cname)
			} else {
				parts := strings.Split(strings.TrimSpace(out), "|")
				stText := strings.TrimSpace(parts[0])
				isRun := len(parts) > 1 && strings.TrimSpace(parts[1]) == "true"
				img := ""
				if len(parts) > 2 {
					img = strings.TrimSpace(parts[2])
				}
				if isRun {
					status = "running"
					msg = fmt.Sprintf("docker %s (%s)", stText, img)
				} else if stText == "restarting" || stText == "dead" {
					status = "failed"
					msg = fmt.Sprintf("docker %s (%s)", stText, img)
				} else {
					status = "stopped"
					msg = fmt.Sprintf("docker %s (%s)", stText, img)
				}
			}
		}
	case "static":
		checkScript := fmt.Sprintf("test -L %s/current && readlink %s/current", sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir))
		out, err := client.Run(checkScript)
		if err != nil {
			status = "stopped"
			msg = "尚未部署静态目录"
		} else {
			status = "running"
			msg = "静态版本生效中 (" + strings.TrimSpace(out) + ")"
			if dep.CaddyEnabled {
				cOut, _ := client.Run(svcmgr.CaddyActiveCmd(client.Host()))
				if strings.TrimSpace(cOut) != "active" {
					status = "failed"
					msg = "静态目录就绪，但 Caddy 未运行 (" + strings.TrimSpace(cOut) + ")"
				}
			}
		}
	case "legacy":
		if strings.TrimSpace(dep.LegacyCheckCmd) == "" {
			status = "unknown"
			msg = "未配置存量服务状态检测命令"
		} else {
			out, err := client.Run(dep.LegacyCheckCmd)
			if err == nil {
				status = "running"
				msg = "存量检测通过"
				if trim := strings.TrimSpace(out); trim != "" && len(trim) < 80 {
					msg += ": " + trim
				}
			} else {
				status = "stopped"
				msg = "存量进程未运行"
			}
		}
	default:
		status = "unknown"
		msg = "未知托管模式"
	}

	_ = st.UpdateDeploymentRuntime(dep.ID, "", status, msg, false)
	return st.GetDeployment(dep.ID)
}

// ControlDeployment performs start / stop / restart / enable / disable on a deployment.
func ControlDeployment(ctx context.Context, st records.Records, deploymentID, action string) (*model.Deployment, string, error) {
	return ControlDeploymentWithController(ctx, st, GetLocalProcessController(), deploymentID, action)
}

func ControlDeploymentWithController(ctx context.Context, st records.Records, ctrl LocalProcessController, deploymentID, action string) (*model.Deployment, string, error) {
	if ctrl == nil {
		ctrl = GetLocalProcessController()
	}
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, "", err
	}
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, "", err
	}
	client, err := sshkit.ConnectTarget(ctx, host, 12*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer client.Close()

	depDir := dep.EffectiveRemoteDir()
	var out string
	switch dep.ProcessMode {
	case "process":
		if ctrl == nil {
			return nil, "", errors.New("本机服务管理组件未启用")
		}
		if err := ctrl.ControlProcess(ctx, dep, action); err != nil {
			return nil, "", err
		}
		updated, _ := CheckDeploymentWithController(ctx, st, client, ctrl, dep)
		return updated, "", nil
	case "systemd":
		out, err = svcmgr.Control(client, dep, action)
		if err != nil {
			return nil, out, err
		}
	case "docker":
		cname := dep.EffectiveContainerName()
		if action != "start" && action != "stop" && action != "restart" {
			return nil, "", fmt.Errorf("Docker 模式不支持操作: %s", action)
		}
		var cmd string
		if dep.DockerConfig.DeployMode == "compose" {
			composeFile := strings.TrimSpace(dep.DockerConfig.ComposeFile)
			if composeFile == "" {
				composeFile = "docker-compose.yml"
			}
			workDir := strings.TrimRight(depDir, "/") + "/current"
			if action == "start" {
				cmd = fmt.Sprintf("cd %s && docker compose -p %s -f %s up -d", sshkit.ShellQuote(workDir), sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile))
			} else {
				cmd = fmt.Sprintf("cd %s && docker compose -p %s -f %s %s", sshkit.ShellQuote(workDir), sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile), action)
			}
		} else {
			cmd = fmt.Sprintf("docker %s %s", action, sshkit.ShellQuote(cname))
		}
		out, err = runDockerOnTarget(client, cmd)
		if err != nil {
			return nil, out, fmt.Errorf("执行 Docker %s 失败: %w (%s)", action, err, strings.TrimSpace(out))
		}
	case "legacy":
		var cmd string
		switch action {
		case "start":
			cmd = dep.LegacyStartCmd
		case "stop":
			cmd = dep.LegacyStopCmd
		case "restart":
			if dep.LegacyStopCmd != "" {
				cmd = dep.LegacyStopCmd + "\nsleep 1\n" + dep.LegacyStartCmd
			} else {
				cmd = dep.LegacyStartCmd
			}
		default:
			return nil, "", fmt.Errorf("存量模式不支持操作: %s", action)
		}
		if strings.TrimSpace(cmd) == "" {
			return nil, "", fmt.Errorf("未配置存量服务的 %s 命令", action)
		}
		full := cmd
		if depDir != "" {
			full = fmt.Sprintf("cd %s 2>/dev/null || true\n%s", sshkit.ShellQuote(depDir), cmd)
		}
		if client.IsLocal() && (depDir == "" || sshkit.IsLocalPathUserWritable(depDir)) {
			out, err = client.Run(full)
		} else {
			out, err = client.RunSudo(full)
		}
		if err != nil {
			return nil, out, fmt.Errorf("执行存量 %s 命令失败: %w (%s)", action, err, strings.TrimSpace(out))
		}
	case "static":
		if dep.CaddyEnabled && (action == "restart" || action == "start") {
			out, err = client.RunSudo(svcmgr.CaddyReloadScript(client.Host()))
			if err != nil {
				return nil, out, err
			}
		}
	}

	time.Sleep(600 * time.Millisecond)
	updated, _ := CheckDeploymentWithController(ctx, st, client, ctrl, dep)
	return updated, out, nil
}

type InspectSummary struct {
	Hosts       []model.Host       `json:"hosts"`
	Deployments []model.Deployment `json:"deployments"`
}

// InspectAll probes all hosts and checks all deployments (including __local__) concurrently.
func InspectAll(ctx context.Context, st records.Records) (*InspectSummary, error) {
	hosts, err := st.ListHosts()
	if err != nil {
		return nil, err
	}
	deps, err := st.ListDeployments("", "")
	if err != nil {
		return nil, err
	}

	depsByHost := make(map[string][]model.Deployment)
	for _, d := range deps {
		depsByHost[d.HostID] = append(depsByHost[d.HostID], d)
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	if localDeps := depsByHost[model.LocalHostID]; len(localDeps) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			lc := sshkit.NewLocalClient(st.LocalHost())
			ctrl := GetLocalProcessController()
			for i := range localDeps {
				if ctx.Err() != nil {
					return
				}
				_, _ = CheckDeploymentWithController(ctx, st, lc, ctrl, &localDeps[i])
			}
		}()
	}

	for _, h := range hosts {
		h := h
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			host, err := st.GetHost(h.ID)
			if err != nil {
				return
			}
			res, client, err := probeAndKeepClient(ctx, st, host)
			if client != nil {
				defer client.Close()
			}
			if err != nil || res == nil || !res.SSHOK || client == nil {
				for _, d := range depsByHost[h.ID] {
					_ = st.UpdateDeploymentRuntime(d.ID, "", "unknown", "主机离线", false)
				}
				return
			}
			hostDeps := depsByHost[h.ID]
			for i := range hostDeps {
				if ctx.Err() != nil {
					return
				}
				_, _ = CheckDeploymentWithClient(st, client, &hostDeps[i])
			}
		}()
	}
	wg.Wait()

	freshHosts, _ := st.ListHosts()
	freshDeps, _ := st.ListDeployments("", "")
	return &InspectSummary{
		Hosts:       freshHosts,
		Deployments: freshDeps,
	}, nil
}

type RecoveryItem struct {
	DeploymentID string `json:"deployment_id"`
	ProjectName  string `json:"project_name"`
	HostName     string `json:"host_name"`
	Success      bool   `json:"success"`
	Message      string `json:"message"`
}

// RecoverStoppedServices starts all stopped/failed deployments (optional hostID filter).
func RecoverStoppedServices(ctx context.Context, st records.Records, hostID string) ([]RecoveryItem, error) {
	deps, err := st.ListDeployments("", hostID)
	if err != nil {
		return nil, err
	}
	results := make([]RecoveryItem, 0)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6) // bound concurrent SSH sessions when many services are down

	for _, d := range deps {
		if d.RuntimeStatus == "running" {
			continue
		}
		if d.ProcessMode == "static" && !d.CaddyEnabled {
			continue
		}
		d := d
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			updated, _, err := ControlDeployment(ctx, st, d.ID, "start")
			item := RecoveryItem{
				DeploymentID: d.ID,
				ProjectName:  d.ProjectName,
				HostName:     d.HostName,
			}
			if err != nil {
				item.Success = false
				item.Message = err.Error()
			} else if updated != nil && updated.RuntimeStatus == "running" {
				item.Success = true
				item.Message = "已成功恢复运行"
			} else {
				item.Success = false
				if updated != nil {
					item.Message = "启动命令已执行，但状态仍为: " + updated.LastStatusMsg
				} else {
					item.Message = "恢复后状态未知"
				}
			}
			mu.Lock()
			results = append(results, item)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results, nil
}

func parseKV(out string) map[string]string {
	m := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.IndexByte(line, '='); idx > 0 {
			m[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return m
}

func normalizeFamily(raw string) string {
	switch f := strings.ToLower(strings.TrimSpace(raw)); f {
	case model.OSDebian, model.OSRHEL, model.OSArch, model.OSSUSE, model.OSAlpine, model.OSLinux, model.OSDarwin:
		return f
	default:
		return ""
	}
}

func normalizeArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "aarch64", "arm64":
		return "arm64"
	case "x86_64", "amd64":
		return "amd64"
	default:
		if raw == "" {
			return "amd64"
		}
		return raw
	}
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseTools(csv string) model.InstalledTools {
	p := strings.Split(csv, ",")
	at := func(i int) bool {
		return i < len(p) && strings.TrimSpace(p[i]) == "1"
	}
	return model.InstalledTools{
		Caddy:     at(0),
		Docker:    at(1),
		Node:      at(2),
		Python:    at(3),
		UV:        at(4),
		Rsync:     at(5),
		Nginx:     at(6),
		Tailscale: at(7),
	}
}

// ParseComponents parses COMP_* probe lines into a HostComponents struct.
func ParseComponents(kv map[string]string) model.HostComponents {
	parseOne := func(raw string) model.ComponentStatus {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return model.ComponentStatus{}
		}
		parts := strings.SplitN(raw, "|", 5)
		at := func(i int) string {
			if i < len(parts) {
				return strings.TrimSpace(parts[i])
			}
			return ""
		}
		return model.ComponentStatus{
			Installed: at(0) == "1",
			Running:   at(1) == "1",
			Managed:   at(2) == "1",
			Version:   at(3),
			Summary:   at(4),
		}
	}
	comps := model.HostComponents{
		Tailscale: parseOne(kv["COMP_TAILSCALE"]),
		Headscale: parseOne(kv["COMP_HEADSCALE"]),
		Frps:      parseOne(kv["COMP_FRPS"]),
		Frpc:      parseOne(kv["COMP_FRPC"]),
		ProxyNode: parseOne(kv["COMP_PROXYNODE"]),
	}
	// Backfill tailscale from legacy TOOLS / TS_IPS if COMP_TAILSCALE was omitted.
	if kv["COMP_TAILSCALE"] == "" {
		tools := parseTools(kv["TOOLS"])
		ips := ParseIPs(kv["TS_IPS"])
		if tools.Tailscale || len(ips) > 0 {
			comps.Tailscale.Installed = true
			comps.Tailscale.Running = len(ips) > 0
			if len(ips) > 0 {
				comps.Tailscale.Summary = ips[0]
			}
		}
	}
	return comps
}

// ParseProbeOutput parses the full stdout of hostProbeScript into structured fields (exported for reuse/tests).
func ParseProbeOutput(out string) (map[string]string, model.InstalledTools, model.HostComponents) {
	kv := parseKV(out)
	return kv, parseTools(kv["TOOLS"]), ParseComponents(kv)
}

// HostProbeScript returns the POSIX sh script used to inspect hosts (exported for live component refresh).
func HostProbeScript() string {
	return hostProbeScript
}

// ParseIPs keeps the valid IP addresses from whitespace-separated command output.
func ParseIPs(s string) []string {
	ips := []string{}
	for _, f := range strings.Fields(s) {
		if ip := net.ParseIP(f); ip != nil {
			ips = append(ips, ip.String())
		}
	}
	return ips
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// sudoFailureNotice explains why `sudo id -u` failed, from sudo's own output, so the fix is obvious
// (the most common case on macOS: key-based login with no sudo password saved, while macOS sudo
// always asks for one).
func sudoFailureNotice(host *model.Host, osFamily, out string, err error) string {
	raw := strings.TrimSpace(out)
	if raw == "" && err != nil {
		raw = err.Error()
	}
	low := strings.ToLower(raw)
	hasPass := host.EffectiveSudoPassword() != ""
	mac := normalizeFamily(osFamily) == "darwin" || host.IsDarwin()
	const prefix = "SSH 登录成功，但 sudo 提权失败："
	switch {
	case strings.Contains(low, "not in the sudoers") || strings.Contains(low, "is not allowed to run sudo") || strings.Contains(low, "may not run sudo"):
		if mac {
			return prefix + "用户 " + host.Username + " 无 sudo 权限。macOS 上需要是「管理员」账户（系统设置 › 用户与群组）"
		}
		return prefix + "用户 " + host.Username + " 不在 sudoers 中，请将其加入 sudo / wheel 组"
	case strings.Contains(low, "incorrect password") || strings.Contains(low, "sorry, try again") || strings.Contains(low, "authentication failure"):
		return prefix + "保存的 sudo 密码不正确，请在机器设置中更新 sudo 密码（macOS 上即该账户的登录密码）"
	case !hasPass && (strings.Contains(low, "password is required") || strings.Contains(low, "terminal is required") || strings.Contains(low, "no tty present") || strings.Contains(low, "askpass")):
		if mac {
			return prefix + "该机器未保存 sudo 密码，而 macOS 的 sudo 默认需要密码（密钥登录时也一样）。请在机器设置中填写 sudo 密码（该 Mac 账户的登录密码），或为该用户配置 NOPASSWD"
		}
		return prefix + "该机器未保存 sudo 密码，而目标机 sudo 需要密码。请在机器设置中填写 sudo 密码，或为该用户配置 NOPASSWD"
	case strings.Contains(low, "上传远端脚本失败"):
		return prefix + "无法在远端临时目录写入脚本：" + clip(raw, 200)
	}
	if !hasPass {
		return prefix + "该机器未保存 sudo 密码，请在机器设置中填写后重试（sudo 输出：" + clip(raw, 200) + "）"
	}
	return prefix + clip(raw, 300)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
