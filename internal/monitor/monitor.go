package monitor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

type ProbeResult struct {
	Host       *store.Host `json:"host"`
	SSHOK      bool        `json:"ssh_ok"`
	SudoOK     bool        `json:"sudo_ok"`
	SudoNotice string      `json:"sudo_notice,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// ProbeHost connects via SSH, tests sudo privilege escalation, and collects OS/arch/uptime/metrics/tools.
func ProbeHost(ctx context.Context, st *store.Store, hostID string) (*ProbeResult, error) {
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
func probeAndKeepClient(ctx context.Context, st *store.Store, host *store.Host) (*ProbeResult, *sshkit.Client, error) {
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

func probeWithClient(st *store.Store, host *store.Host, client *sshkit.Client) (*ProbeResult, error) {
	probeScript := `
OS_INFO=$(. /etc/os-release 2>/dev/null && echo "$PRETTY_NAME" || uname -sr)
ARCH=$(uname -m)
BOOT_TIME=$(uptime -s 2>/dev/null || who -b 2>/dev/null | awk '{print $3" "$4}' || echo "")
UPTIME_TXT=$(uptime -p 2>/dev/null || uptime | awk -F'up ' '{print $2}' | awk -F',' '{print $1}')
CPU=$(top -bn1 2>/dev/null | awk -F'id,' '/Cpu\(s\)/{ split($1,a,","); gsub(/[^0-9.]/,"",a[length(a)]); printf "%.1f", 100 - a[length(a)] }' || echo "0")
MEM=$(free 2>/dev/null | awk '/Mem:/{ if($2>0) printf "%.1f", ($3/$2)*100; else print "0" }' || echo "0")
DISK=$(df -P / 2>/dev/null | awk 'NR==2{ gsub(/%/,"",$5); print $5 }' || echo "0")
has_cmd() { command -v "$1" >/dev/null 2>&1 && echo 1 || echo 0; }
echo "OS_INFO=$OS_INFO"
echo "ARCH=$ARCH"
echo "BOOT_TIME=$BOOT_TIME"
echo "UPTIME_TXT=$UPTIME_TXT"
echo "CPU=$CPU"
echo "MEM=$MEM"
echo "DISK=$DISK"
echo "TOOLS=$(has_cmd caddy),$(has_cmd docker),$(has_cmd node),$(has_cmd python3),$(has_cmd uv),$(has_cmd rsync),$(has_cmd nginx)"
`
	out, runErr := client.Run(probeScript)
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

	// Verify sudo privilege
	sudoOK := true
	sudoNotice := ""
	if host.Username != "root" {
		sOut, sErr := client.RunSudo("id -u")
		if sErr != nil || !strings.Contains(sOut, "0") {
			sudoOK = false
			sudoNotice = "SSH 登录成功，但 sudo 提权校验失败，请检查 sudo 密码或当前用户的 sudoers 权限"
		}
	}

	updated, err := st.UpdateHostProbe(host.ID, kv["OS_INFO"], arch, kv["BOOT_TIME"], kv["UPTIME_TXT"],
		cpu, mem, disk, tools, "online", sudoNotice)
	if err != nil {
		return nil, err
	}

	return &ProbeResult{
		Host:       updated,
		SSHOK:      true,
		SudoOK:     sudoOK,
		SudoNotice: sudoNotice,
	}, nil
}

// CheckDeploymentStatus inspects the live runtime state of a single deployment on its target host.
func CheckDeploymentStatus(ctx context.Context, st *store.Store, deploymentID string) (*store.Deployment, error) {
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	client, err := sshkit.DialContext(ctx, host, 10*time.Second)
	if err != nil {
		_ = st.UpdateDeploymentRuntime(dep.ID, "", "unknown", "SSH 无法连接: "+err.Error(), false)
		return st.GetDeployment(dep.ID)
	}
	defer client.Close()

	return CheckDeploymentWithClient(st, client, dep)
}

func CheckDeploymentWithClient(st *store.Store, client *sshkit.Client, dep *store.Deployment) (*store.Deployment, error) {
	var status, msg string
	switch dep.ProcessMode {
	case "systemd":
		out, err := client.Run(fmt.Sprintf("systemctl is-active %s 2>/dev/null; echo \"|$(systemctl is-enabled %s 2>/dev/null)\"",
			sshkit.ShellQuote(dep.ServiceName), sshkit.ShellQuote(dep.ServiceName)))
		parts := strings.Split(strings.TrimSpace(out), "|")
		active := strings.TrimSpace(parts[0])
		enabled := ""
		if len(parts) > 1 {
			enabled = strings.TrimSpace(parts[1])
		}
		if err == nil && active == "active" {
			status = "running"
			msg = fmt.Sprintf("systemd active (自启: %s)", enabled)
		} else if active == "failed" {
			status = "failed"
			msg = fmt.Sprintf("systemd failed (自启: %s)", enabled)
		} else {
			status = "stopped"
			if active == "" {
				active = "未安装或未运行"
			}
			msg = fmt.Sprintf("systemd %s (自启: %s)", active, enabled)
		}
	case "docker":
		cname := dep.EffectiveContainerName()
		if dep.DockerConfig.DeployMode == "compose" {
			out, err := client.RunSudo(fmt.Sprintf("docker compose -p %s ps --format '{{.Name}}|{{.State}}|{{.Status}}' 2>/dev/null || true", sshkit.ShellQuote(cname)))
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
			out, err := client.RunSudo(fmt.Sprintf("docker inspect -f '{{.State.Status}}|{{.State.Running}}|{{.Config.Image}}' %s 2>/dev/null", sshkit.ShellQuote(cname)))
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
		checkScript := fmt.Sprintf("test -L %s/current && readlink %s/current", sshkit.ShellQuote(dep.RemoteDir), sshkit.ShellQuote(dep.RemoteDir))
		out, err := client.Run(checkScript)
		if err != nil {
			status = "stopped"
			msg = "远端尚未部署静态目录"
		} else {
			status = "running"
			msg = "静态版本生效中 (" + strings.TrimSpace(out) + ")"
			if dep.CaddyEnabled {
				cOut, _ := client.Run("systemctl is-active caddy 2>/dev/null")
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
func ControlDeployment(ctx context.Context, st *store.Store, deploymentID, action string) (*store.Deployment, string, error) {
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, "", err
	}
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, "", err
	}
	client, err := sshkit.DialContext(ctx, host, 12*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer client.Close()

	var out string
	switch dep.ProcessMode {
	case "systemd":
		var cmd string
		switch action {
		case "start", "stop", "restart", "enable", "disable":
			cmd = fmt.Sprintf("systemctl %s %s", action, sshkit.ShellQuote(dep.ServiceName))
		default:
			return nil, "", fmt.Errorf("不支持的操作: %s", action)
		}
		out, err = client.RunSudo(cmd)
		if err != nil {
			return nil, out, fmt.Errorf("执行 %s 失败: %w (%s)", cmd, err, strings.TrimSpace(out))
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
			workDir := strings.TrimRight(dep.RemoteDir, "/") + "/current"
			if action == "start" {
				cmd = fmt.Sprintf("cd %s && docker compose -p %s -f %s up -d", sshkit.ShellQuote(workDir), sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile))
			} else {
				cmd = fmt.Sprintf("cd %s && docker compose -p %s -f %s %s", sshkit.ShellQuote(workDir), sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile), action)
			}
		} else {
			cmd = fmt.Sprintf("docker %s %s", action, sshkit.ShellQuote(cname))
		}
		out, err = client.RunSudo(cmd)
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
		if dep.RemoteDir != "" {
			full = fmt.Sprintf("cd %s 2>/dev/null || true\n%s", sshkit.ShellQuote(dep.RemoteDir), cmd)
		}
		out, err = client.RunSudo(full)
		if err != nil {
			return nil, out, fmt.Errorf("执行存量 %s 命令失败: %w (%s)", action, err, strings.TrimSpace(out))
		}
	case "static":
		if dep.CaddyEnabled && (action == "restart" || action == "start") {
			out, err = client.RunSudo("systemctl reload caddy || systemctl restart caddy")
			if err != nil {
				return nil, out, err
			}
		}
	}

	time.Sleep(600 * time.Millisecond)
	updated, _ := CheckDeploymentWithClient(st, client, dep)
	return updated, out, nil
}

type InspectSummary struct {
	Hosts       []store.Host       `json:"hosts"`
	Deployments []store.Deployment `json:"deployments"`
}

// InspectAll probes all hosts and checks all deployments concurrently.
func InspectAll(ctx context.Context, st *store.Store) (*InspectSummary, error) {
	hosts, err := st.ListHosts()
	if err != nil {
		return nil, err
	}
	deps, err := st.ListDeployments("", "")
	if err != nil {
		return nil, err
	}

	depsByHost := make(map[string][]store.Deployment)
	for _, d := range deps {
		depsByHost[d.HostID] = append(depsByHost[d.HostID], d)
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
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
func RecoverStoppedServices(ctx context.Context, st *store.Store, hostID string) ([]RecoveryItem, error) {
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

func parseTools(csv string) store.InstalledTools {
	p := strings.Split(csv, ",")
	at := func(i int) bool {
		return i < len(p) && strings.TrimSpace(p[i]) == "1"
	}
	return store.InstalledTools{
		Caddy:  at(0),
		Docker: at(1),
		Node:   at(2),
		Python: at(3),
		UV:     at(4),
		Rsync:  at(5),
		Nginx:  at(6),
	}
}
