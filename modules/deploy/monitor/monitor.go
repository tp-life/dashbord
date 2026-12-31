// 部署巡检按目标主机复用连接，本机进程经当前宿主授权的控制端口处理。
package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/deploy/svcmgr"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	hostsvc "dashbord/modules/hostkit/svcmgr"
)

// LocalProcessController 是当前宿主内的进程端口。仅适用于本机托管实例。
type LocalProcessController interface {
	// CheckProcess 在 ctx（请求上下文）预检 dep（实例）所需的授权及已有绑定，失败返回错误。
	CheckProcess(ctx context.Context, dep *deploymodel.Deployment) error
	// DeployProcess 在 ctx（发布上下文）中按 proj（项目摘要）和 dep（实例）激活服务，返回标识和启动错误。
	DeployProcess(ctx context.Context, proj *deploymodel.ProjectRef, dep *deploymodel.Deployment) (serviceID string, err error)
	// ControlProcess 根据 ctx（调用上下文）和 action（动作名）控制 dep（实例），返回执行错误。
	ControlProcess(ctx context.Context, dep *deploymodel.Deployment, action string) error
	// ProcessStatus 在 ctx（采样上下文）中读取 dep（实例）的状态与说明，失败时报告未知。
	ProcessStatus(ctx context.Context, dep *deploymodel.Deployment) (status, msg string)
	// RemoveProcess 在 ctx（清理上下文）中解除 dep（实例）的托管，返回清理错误。
	RemoveProcess(ctx context.Context, dep *deploymodel.Deployment) error
	// ProcessLogs 使用 ctx（流上下文）读取 dep（实例）最后 n（整数）行，follow 表示跟随，返回可关闭的日志流或读取错误。
	ProcessLogs(ctx context.Context, dep *deploymodel.Deployment, follow bool, n int) (io.ReadCloser, error)
}

type ProbeResult struct {
	Host       *deploymodel.Host `json:"host"`
	SSHOK      bool              `json:"ssh_ok"`
	SudoOK     bool              `json:"sudo_ok"`
	SudoNotice string            `json:"sudo_notice,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// ComponentProbe 用当前巡检上下文和借用的 SSH 连接返回穿透两端状态，能力不可用或采集异常时返回错误。
type ComponentProbe func(context.Context, *sshkit.Client) (deploymodel.ComponentStatus, deploymodel.ComponentStatus, error)

// RefreshComponents 接收 ctx（巡检上下文）、client（已建立的连接）、base（通用状态）、old（上次快照）与 probe（可选探测）。
// 返回当前显示值及是否取得两端的有效新状态。失败保留旧值，写入时必须跳过穿透字段以保护并发刷新的结果。
func RefreshComponents(ctx context.Context, client *sshkit.Client, base, old deploymodel.HostComponents, probe ComponentProbe) (deploymodel.HostComponents, bool) {
	base.Frps, base.Frpc = old.Frps, old.Frpc
	if probe == nil || ctx.Err() != nil {
		return base, false
	}
	server, peer, err := probe(ctx, client)
	if err != nil {
		return base, false
	}
	base.Frps, base.Frpc = server, peer
	return base, true
}

// ProbeHost 接收 ctx（巡检上下文）、st（部署仓储）、hostID（主机标识）和 probe（可选组件巡检）。
// 返回主机快照或读取、保存错误。连接失败保留旧指标并标记离线，本机无需远端巡检。
func ProbeHost(ctx context.Context, st records.Records, hostID string, probe ComponentProbe) (*ProbeResult, error) {
	if model.IsLocalHostID(hostID) {
		lh := st.LocalHost()
		lc := sshkit.NewLocalClient(lh.Connection())
		sudoOK := os.Geteuid() == 0
		sudoNotice := ""
		if !sudoOK {
			// 本机探测也沿用本次请求的取消信号，页面撤销后不能另起后台认证。
			sOut, sErr := lc.RunSudoStream(ctx, "id -u", nil)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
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
	res, client, err := probeAndKeepClient(ctx, st, host, probe)
	if client != nil {
		_ = client.Close()
	}
	return res, err
}

// recordProbeFailure 接收 ctx（context.Context）、st（records.Records）、host（拨号档案）、started（采样起点）、
// connected（是否完成握手）和 cause（失败原因）。返回已登记的失败或取消、存储错误。取消不构成离线证据。
func recordProbeFailure(ctx context.Context, st records.Records, host *deploymodel.Host, started time.Time, connected bool, cause error) (*ProbeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 连接成功但远端脚本失败只说明本轮没有资源读数，不能以此断言机器离线。
	status := "offline"
	if connected {
		status = "unknown"
	}
	updated, err := st.RecordHostProbe(*host, records.HostProbe{Started: started, Status: status, Message: cause.Error()})
	if err != nil {
		return nil, err
	}
	return &ProbeResult{Host: updated, SSHOK: connected, Error: cause.Error()}, nil
}

// probeAndKeepClient 接收 ctx（上下文）、st（仓储）、host（拨号前档案）及 probe（组件巡检），返回巡检结果、可复用连接和存储错误。
// 从建立连接前计时。保存被拒绝时关闭连接，防止旧目标上的后续命令继续产生实例证据。
func probeAndKeepClient(ctx context.Context, st records.Records, host *deploymodel.Host, probe ComponentProbe) (*ProbeResult, *sshkit.Client, error) {
	started := time.Now().UTC()
	client, err := sshkit.DialContext(ctx, host.Connection(), 10*time.Second)
	if err != nil {
		res, saveErr := recordProbeFailure(ctx, st, host, started, false, err)
		return res, nil, saveErr
	}
	res, err := probeWithClient(ctx, st, host, client, probe, started)
	if err != nil || res == nil || res.Error != "" {
		_ = client.Close()
		return res, nil, err
	}
	return res, client, nil
}

// probeWithClient 以 ctx（上下文）、st（仓储）、host（档案）、client（连接）、probe（可选组件端口）和 started（time.Time，拨号前时刻）刷新状态。
// 返回本轮快照及保存错误。网络探测不占用数据库事务，组件不可用不影响通用巡检。
func probeWithClient(ctx context.Context, st records.Records, host *deploymodel.Host, client *sshkit.Client, probe ComponentProbe, started time.Time) (*ProbeResult, error) {
	scriptCtx, cancelScript := context.WithTimeout(ctx, 20*time.Second)
	out, runErr := client.RunPOSIXScriptContext(scriptCtx, hostProbeScript)
	cancelScript()
	if runErr != nil {
		return recordProbeFailure(ctx, st, host, started, true, runErr)
	}

	kv := parseKV(out)
	arch := normalizeArch(kv["ARCH"])
	cpu := parseFloat(kv["CPU"])
	mem := parseFloat(kv["MEM"])
	disk := parseFloat(kv["DISK"])
	tools := parseTools(kv["TOOLS"])
	comps, complete := RefreshComponents(ctx, client, ParseComponents(kv), host.Components, probe)

	// 仅非 root 登录需要额外检查提权策略。
	sudoOK := true
	sudoNotice := ""
	if host.Username != "root" {
		sudoCtx, cancelSudo := context.WithTimeout(ctx, 10*time.Second)
		sOut, sErr := client.RunSudoStream(sudoCtx, "id -u", nil)
		cancelSudo()
		if sErr != nil || lastLine(sOut) != "0" {
			sudoOK = false
			sudoNotice = sudoFailureNotice(host, kv["OS_FAMILY"], sOut, sErr)
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 提交时一次性核对拨号目标和采样顺序，系统、组网与组件信息不能绕过主机版本校验独立落库。
	updated, err := st.RecordHostProbe(*host, records.HostProbe{
		Started: started, OSInfo: kv["OS_INFO"], Family: normalizeFamily(kv["OS_FAMILY"]), Arch: arch,
		BootTime: kv["BOOT_TIME"], Uptime: kv["UPTIME_TXT"], CPU: cpu, Memory: mem, Disk: disk, Tools: tools,
		Status: "online", Message: sudoNotice, Components: &comps, Complete: complete, IPs: ParseIPs(kv["TS_IPS"]),
	})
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

func runDockerOnTarget(client sshkit.Target, cmd string) (string, error) {
	return runDockerOnTargetContext(context.Background(), client, cmd)
}

func runDockerOnTargetContext(ctx context.Context, client sshkit.Target, cmd string) (string, error) {
	if client.IsLocal() && !sshkit.LocalDockerNeedsSudo(client) {
		return sshkit.RunTargetContext(ctx, client, cmd)
	}
	return client.RunSudoStream(ctx, cmd, nil)
}

// CheckDeploymentStatus 使用 ctx（请求上下文）与 st（仓储）按 deploymentID（实例标识）检查目标，返回实例或读取错误。缺少本机端口时报告未知。
func CheckDeploymentStatus(ctx context.Context, st records.Records, deploymentID string) (*deploymodel.Deployment, error) {
	return CheckDeploymentStatusWithController(ctx, st, nil, deploymentID)
}

// CheckDeploymentStatusWithController 按 deploymentID（实例标识）在 ctx（请求上下文）下使用 st（仓储）和 ctrl（可选进程端口）检查状态，返回实例或读取错误。
func CheckDeploymentStatusWithController(ctx context.Context, st records.Records, ctrl LocalProcessController, deploymentID string) (*deploymodel.Deployment, error) {
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	return InspectInstance(ctx, st, ctrl, dep, nil)
}

// CheckDeploymentWithClient 使用 st（仓储）和 client（目标连接）检查 dep（实例），返回结果或存储错误，不访问本机进程。
func CheckDeploymentWithClient(st records.Records, client sshkit.Target, dep *deploymodel.Deployment) (*deploymodel.Deployment, error) {
	return CheckDeploymentWithController(context.Background(), st, client, nil, dep)
}

// CheckDeploymentWithController 用 ctx（请求上下文）、st（仓储）、client（目标连接）及 ctrl（进程端口）检查 dep（实例），返回更新结果或存储错误。
func CheckDeploymentWithController(ctx context.Context, st records.Records, client sshkit.Target, ctrl LocalProcessController, dep *deploymodel.Deployment) (*deploymodel.Deployment, error) {
	return sampleInstance(ctx, st, client, ctrl, dep, time.Now().UTC(), nil)
}

// SampleInstanceWithProbe 在已有连接上对实例执行运行采样与可选健康证明写入，供发版或回滚完成后即时更新运行证据。
func SampleInstanceWithProbe(ctx context.Context, st records.Records, client sshkit.Target, ctrl LocalProcessController, dep *deploymodel.Deployment, probe HealthProbe) (*deploymodel.Deployment, error) {
	return sampleInstance(ctx, st, client, ctrl, dep, time.Now().UTC(), probe)
}

// sampleInstance 接收 ctx（请求上下文）、st（仓储）、client（已连接目标）、ctrl（本机进程端口）、dep（实例）、started（采样起点）和 probe（可选健康检查）。
// 返回当前实例或取消、目标漂移和写入错误。运行检查和手动探活共享一次连接，普通巡检不主动访问配置中的地址。
func sampleInstance(ctx context.Context, st records.Records, client sshkit.Target, ctrl LocalProcessController, dep *deploymodel.Deployment, started time.Time, probe HealthProbe) (*deploymodel.Deployment, error) {
	cmdCtx, cancelCmd := context.WithTimeout(ctx, 15*time.Second)
	defer cancelCmd()
	depDir := dep.EffectiveRemoteDir()
	var status, msg, unitState string
	switch dep.ProcessMode {
	case "process":
		if ctrl == nil {
			status = "unknown"
			msg = "本机服务管理组件未启用"
		} else {
			status, msg = ctrl.ProcessStatus(cmdCtx, dep)
		}
	case "systemd":
		status, msg, unitState = svcmgr.StatusContext(cmdCtx, client, dep)
	case "docker":
		cname := dep.EffectiveContainerName()
		if dep.DockerConfig.DeployMode == "compose" {
			out, err := runDockerOnTargetContext(cmdCtx, client, fmt.Sprintf("docker compose -p %s ps --all --format '{{.Name}}|{{.State}}|{{.Status}}' 2>/dev/null", sshkit.ShellQuote(cname)))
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
			if err != nil {
				status, msg = "unknown", "无法核对容器运行状态"
			} else if runningCount > 0 && runningCount < len(lines) {
				status, msg = "failed", fmt.Sprintf("部分容器未运行 (%d/%d)", runningCount, len(lines))
			} else if runningCount > 0 {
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
			out, err := runDockerOnTargetContext(cmdCtx, client, fmt.Sprintf("docker inspect -f '{{.State.Status}}|{{.State.Running}}|{{.Config.Image}}' %s 2>/dev/null", sshkit.ShellQuote(cname)))
			if err != nil {
				// 查询失败可能是权限或守护进程不可用，不足以证明该服务已经停机。
				status, msg = "unknown", "容器不存在或无法读取状态"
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
		out, err := sshkit.RunTargetContext(cmdCtx, client, checkScript)
		if err != nil {
			if cmdCtx.Err() != nil {
				status = "unknown"
				msg = "检查静态目录超时"
			} else {
				status = "stopped"
				msg = "尚未部署静态目录"
			}
		} else {
			status = "running"
			msg = "静态版本生效中 (" + strings.TrimSpace(out) + ")"
			if dep.CaddyEnabled {
				cOut, _ := sshkit.RunTargetContext(cmdCtx, client, hostsvc.CaddyActiveCmd(client.Host()))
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
			out, err := sshkit.RunTargetContext(cmdCtx, client, dep.LegacyCheckCmd)
			if err == nil {
				status = "running"
				msg = "存量检测通过"
				if trim := strings.TrimSpace(out); trim != "" && len(trim) < 80 {
					msg += ": " + trim
				}
			} else if cmdCtx.Err() != nil {
				status = "unknown"
				msg = "存量检测超时"
			} else {
				status = "stopped"
				msg = "存量进程未运行"
			}
		}
	default:
		status = "unknown"
		msg = "未知托管模式"
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sample := delivery.Inspection{Started: started, Status: status, UnitState: unitState, Reachable: true, Pointer: inspectPointerContext(cmdCtx, client, dep)}
	if probe != nil {
		sample.HealthAt = time.Now().UTC()
		sample.Health = probe(ctx, client, dep)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := st.RecordInspection(*dep, sample, msg); err != nil {
		return nil, err
	}
	return st.GetDeployment(dep.ID)
}

// ControlDeployment 通过 ctx（上下文）与 st（仓储）对 deploymentID（实例标识）执行 action（操作名）。返回实例、输出和控制错误，拒绝未装配的本机操作。
func ControlDeployment(ctx context.Context, st records.Records, deploymentID, action string) (*deploymodel.Deployment, string, error) {
	return ControlDeploymentWithController(ctx, st, nil, deploymentID, action)
}

// ControlDeploymentWithController 按 deploymentID 和 action（标识和操作名）使用 ctx（上下文）、st（仓储）及 ctrl（进程端口）控制实例，返回实例、输出或执行错误。
func ControlDeploymentWithController(ctx context.Context, st records.Records, ctrl LocalProcessController, deploymentID, action string) (*deploymodel.Deployment, string, error) {
	// 设备控制可写入自启配置。操作必须在连接机器前登记，恢复占用时不发出任何控制命令。
	finishOperation, err := st.BeginDeploymentOperation()
	if err != nil {
		return nil, "", err
	}
	defer finishOperation()
	dep, err := st.GetDeployment(deploymentID)
	if err != nil {
		return nil, "", err
	}
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, "", err
	}
	return controlTarget(ctx, st, ctrl, dep, host, action, nil)
}

// controlTarget 接收上下文、仓储、本机控制端口、固定实例和主机、动作及可选的复核回调，返回探活结果、原始输出或错误。
// 拨号最长等待十二秒。仅内部直接调用可省略复核，预览确认路径在拨号后再次核对，失败不补发。
func controlTarget(ctx context.Context, st records.Records, ctrl LocalProcessController, dep *deploymodel.Deployment, host *deploymodel.Host, action string, valid func() bool) (result *deploymodel.Deployment, output string, resultErr error) {
	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 12*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer client.Close()

	if ctx.Err() != nil || valid != nil && !valid() {
		return nil, "", delivery.ErrTargetChanged
	}
	// checkResult 无参数，返回采样后的实例或未能核实结果的错误。发出命令后撤权不能再借旧连接
	// 探活，也不能返回“尚未执行”的目标变更错误。目标占用仍由上方的延迟清理释放。
	checkResult := func() (*deploymodel.Deployment, error) {
		if ctx.Err() != nil || valid != nil && !valid() {
			return nil, errors.New("控制命令已发出，权限或目标变化，请重新巡检")
		}
		return CheckDeploymentWithController(ctx, st, client, ctrl, dep)
	}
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
		updated, err := checkResult()
		return updated, "", err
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
			out, err = client.RunSudo(hostsvc.CaddyReloadScript(client.Host()))
			if err != nil {
				return nil, out, err
			}
		}
	}

	// 给服务留出原有的状态传播时间，取消只终止等待，不重复发送控制命令。
	select {
	case <-ctx.Done():
		return nil, out, ctx.Err()
	case <-time.After(600 * time.Millisecond):
	}
	updated, err := checkResult()
	return updated, out, err
}

// InspectSummary 的采样时刻只用于本轮内部核对，不向客户端提供能够触发恢复的凭据。
type InspectSummary struct {
	Sampled     map[string]time.Time     `json:"-"`
	Hosts       []deploymodel.Host       `json:"hosts"`
	Deployments []deploymodel.Deployment `json:"deployments"`
}

// InspectAll 在 ctx（context.Context）下通过 st（records.Records）巡检，返回最新摘要与读取错误。
// 同一主机共享一个连接，最多六台并发。缺失项目时只保留展示，禁止由默认名称推断需要连接的目标。
func InspectAll(ctx context.Context, st records.Records) (*InspectSummary, error) {
	return InspectAllWithController(ctx, st, nil)
}

// InspectAllWithController 使用 ctx（巡检上下文）、st（部署仓储）、ctrl（可空本机控制端口）返回巡检摘要或读取错误。
// 每台主机只建立一次连接，最多六组并发。任务捕获当前宿主的控制器，避免读取其他宿主的进程。
func InspectAllWithController(ctx context.Context, st records.Records, ctrl LocalProcessController) (*InspectSummary, error) {
	return InspectAllWithProbes(ctx, st, ctrl, nil)
}

// InspectAllWithProbes 接收 ctx（上下文）、st（仓储）、ctrl（本机控制器）及 probe（可选巡检端口）。
// 返回巡检摘要或读取错误。所有任务共享只读端口，单台机器串行复用连接，最多并行处理六台机器。
func InspectAllWithProbes(ctx context.Context, st records.Records, ctrl LocalProcessController, probe ComponentProbe) (*InspectSummary, error) {
	hosts, err := st.ListHosts()
	if err != nil {
		return nil, err
	}
	deps, err := st.ListDeployments("", "")
	if err != nil {
		return nil, err
	}

	// 每个成功落库的远端观察保留采样起点，手动巡检覆盖缓存时不借用它的结果。
	sampled := make(map[string]time.Time)
	var sampleMu sync.Mutex
	depsByHost := make(map[string][]deploymodel.Deployment)
	for _, d := range deps {
		if d.ProjectSlug == "" {
			continue
		}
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
			lc := sshkit.NewLocalClient(st.LocalHost().Connection())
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
			started := time.Now().UTC()
			res, client, err := probeAndKeepClient(ctx, st, host, probe)
			if client != nil {
				defer client.Close()
			}
			// 目标漂移、取消、保存冲突和已握手后的脚本错误都不能推断每个实例离线。
			if err != nil || res == nil {
				return
			}
			if !res.SSHOK {
				for _, d := range depsByHost[h.ID] {
					if ctx.Err() != nil {
						return
					}
					_ = st.RecordInspection(d, delivery.Inspection{Started: started}, "主机离线")
				}
				return
			}
			if client == nil {
				return
			}
			hostDeps := depsByHost[h.ID]
			for i := range hostDeps {
				if ctx.Err() != nil {
					return
				}
				// 主机和实例清单分开读取。禁止把原实例的存量检查命令带到刚换过的连接路径。
				if !hostDeps[i].MatchesInspectionHost(host) {
					continue
				}
				at := time.Now().UTC()
				if _, err := sampleInstance(ctx, st, client, nil, &hostDeps[i], at, nil); err == nil {
					sampleMu.Lock()
					sampled[hostDeps[i].ID] = at
					sampleMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	freshHosts, _ := st.ListHosts()
	freshDeps, _ := st.ListDeployments("", "")
	return &InspectSummary{
		Sampled:     sampled,
		Hosts:       freshHosts,
		Deployments: freshDeps,
	}, nil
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

func parseTools(csv string) deploymodel.InstalledTools {
	p := strings.Split(csv, ",")
	at := func(i int) bool {
		return i < len(p) && strings.TrimSpace(p[i]) == "1"
	}
	return deploymodel.InstalledTools{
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

// ParseComponents 接收 kv（脚本输出的键值表），返回兼容历史巡检格式的组件快照，缺项时使用零值，不产生错误。
func ParseComponents(kv map[string]string) deploymodel.HostComponents {
	parseOne := func(raw string) deploymodel.ComponentStatus {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return deploymodel.ComponentStatus{}
		}
		parts := strings.SplitN(raw, "|", 5)
		at := func(i int) string {
			if i < len(parts) {
				return strings.TrimSpace(parts[i])
			}
			return ""
		}
		return deploymodel.ComponentStatus{
			Installed: at(0) == "1",
			Running:   at(1) == "1",
			Managed:   at(2) == "1",
			Version:   at(3),
			Summary:   at(4),
		}
	}
	comps := deploymodel.HostComponents{
		Tailscale: parseOne(kv["COMP_TAILSCALE"]),
		Headscale: parseOne(kv["COMP_HEADSCALE"]),
		Frps:      parseOne(kv["COMP_FRPS"]),
		Frpc:      parseOne(kv["COMP_FRPC"]),
		ProxyNode: parseOne(kv["COMP_PROXYNODE"]),
	}
	// 兼容只上报工具清单和地址的旧版巡检。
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

// ParseProbeOutput 接收 out（巡检输出），返回键值表、工具清单和组件状态，忽略无效行，无错误。
func ParseProbeOutput(out string) (map[string]string, deploymodel.InstalledTools, deploymodel.HostComponents) {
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
func sudoFailureNotice(host *deploymodel.Host, osFamily, out string, err error) string {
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
