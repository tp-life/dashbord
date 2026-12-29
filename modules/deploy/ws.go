package deploy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/svcmgr"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	hostsvc "dashbord/modules/hostkit/svcmgr"
	"dashbord/modules/hostkit/wsx"
)

var wsUpgrader = &wsx.WSUpgrader

type wsWriter = wsx.WSWriter

var splitIncompleteUTF8 = wsx.SplitIncompleteUTF8

// handleWSDeploy streams live build / incremental transfer / systemd / Caddy / rollback progress.
func (s *Server) handleWSDeploy(w http.ResponseWriter, r *http.Request) {
	depID := chi.URLParam(r, "id")
	if dep, err := s.Store.GetDeployment(depID); err == nil {
		if !s.checkLocalHostAllowed(w, dep.HostID) {
			return
		}
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	var req struct {
		Mode             string   `json:"mode"` // deploy | rollback
		ArtifactID       string   `json:"artifact_id"`
		BuildNow         bool     `json:"build_now"`
		SkipBuild        bool     `json:"skip_build"`
		Incremental      bool     `json:"incremental"`
		OverridePath     string   `json:"override_path"`
		OverrideConfigs  []string `json:"override_configs"`
		FillMissingPaths []string `json:"fill_missing_paths"`
		ReinitPaths      []string `json:"reinit_paths"`
		Notes            string   `json:"notes"`
		Action           string   `json:"action"` // deploy | config_sync
		TargetVersion    string   `json:"target_version"`
	}
	if err := conn.ReadJSON(&req); err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": "无效的部署请求参数: " + err.Error()})
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	onLog := func(stage, msg string) {
		_ = out.SendJSON(map[string]any{
			"type":      "log",
			"timestamp": time.Now().Format("15:04:05"),
			"stage":     stage,
			"message":   msg,
		})
	}

	if req.Mode == "rollback" {
		rel, err := s.Deployer.Rollback(ctx, depID, req.TargetVersion, onLog)
		if err != nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error(), "release": rel})
			return
		}
		_ = out.SendJSON(map[string]any{"type": "done", "message": "回滚完成", "release": rel})
		return
	}

	rel, err := s.Deployer.Deploy(ctx, depID, deployer.DeployOptions{
		ArtifactID:       req.ArtifactID,
		BuildNow:         req.BuildNow,
		SkipBuild:        req.SkipBuild,
		Incremental:      req.Incremental,
		OverridePath:     req.OverridePath,
		OverrideConfigs:  req.OverrideConfigs,
		FillMissingPaths: req.FillMissingPaths,
		ReinitPaths:      req.ReinitPaths,
		Notes:            req.Notes,
		Action:           req.Action,
	}, onLog)
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error(), "release": rel})
		return
	}
	_ = out.SendJSON(map[string]any{"type": "done", "message": "部署成功", "release": rel})
}

// handleWSDeployBatch deploys a single project across multiple instances (hosts/replicas),
// building once per target architecture when build_now=true, supporting rolling or parallel strategies.
func (s *Server) handleWSDeployBatch(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	proj, err := s.Store.GetProject(projectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	var req struct {
		DeploymentIDs []string `json:"deployment_ids"`
		Strategy      string   `json:"strategy"` // rolling | parallel
		StopOnError   bool     `json:"stop_on_error"`
		ArtifactID    string   `json:"artifact_id"`
		BuildNow      bool     `json:"build_now"`
		SkipBuild     bool     `json:"skip_build"`
		Incremental   bool     `json:"incremental"`
		Notes         string   `json:"notes"`
		Action        string   `json:"action"` // deploy | config_sync
	}
	if err := conn.ReadJSON(&req); err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": "无效的批量部署参数: " + err.Error()})
		return
	}
	if len(req.DeploymentIDs) == 0 {
		_ = out.SendJSON(map[string]any{"type": "error", "message": "请至少选择一个部署实例"})
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	emit := func(depID, label, stage, msg string) {
		_ = out.SendJSON(map[string]any{
			"type":          "log",
			"timestamp":     time.Now().Format("15:04:05"),
			"deployment_id": depID,
			"instance":      label,
			"stage":         stage,
			"message":       msg,
		})
	}
	emitStatus := func(depID, status, msg string) {
		_ = out.SendJSON(map[string]any{
			"type":          "instance_status",
			"deployment_id": depID,
			"status":        status,
			"message":       msg,
		})
	}

	type targetItem struct {
		dep   *deploymodel.Deployment
		host  *deploymodel.Host
		label string
		arch  string
	}
	targets := make([]targetItem, 0, len(req.DeploymentIDs))
	for _, did := range req.DeploymentIDs {
		dep, err := s.Store.GetDeployment(did)
		if err != nil || dep.ProjectID != projectID {
			emit(did, did, "error", "跳过无效的部署实例")
			continue
		}
		if model.IsLocalHostID(dep.HostID) {
			if guard := s.effectiveLocalGuard(); guard != nil {
				if gerr := guard(); gerr != nil {
					emit(did, dep.HostName, "error", gerr.Error())
					emitStatus(did, "failed", gerr.Error())
					continue
				}
			}
		}
		host, err := s.Store.GetHost(dep.HostID)
		if err != nil {
			emit(did, dep.HostName, "error", "找不到目标机器")
			continue
		}
		lbl := host.Name
		if dep.InstanceName != "" {
			lbl += " / " + dep.InstanceName
		}
		arch := host.TargetPlatform() // linux: "amd64"; macOS: "darwin/arm64" — never share a build across OSes
		if proj.ServiceType == "frontend" || proj.ServiceType == "script" || proj.ServiceType == "docker" {
			arch = "any"
		}
		targets = append(targets, targetItem{dep: dep, host: host, label: lbl, arch: arch})
	}
	if len(targets) == 0 {
		_ = out.SendJSON(map[string]any{"type": "error", "message": "未找到有效的目标实例"})
		return
	}

	action := req.Action
	if action == "" {
		action = "deploy"
	}

	// Step 1: Build ONCE per unique target arch (instead of rebuilding N times for N instances)
	artifactByArch := make(map[string]string)
	if action != "config_sync" {
		if req.ArtifactID != "" && !req.BuildNow {
			for _, t := range targets {
				artifactByArch[t.arch] = req.ArtifactID
			}
		} else {
			needArch := make(map[string]bool)
			for _, t := range targets {
				isDockerImageOnly := t.dep.ProcessMode == "docker" && (t.dep.DockerConfig.DeployMode == "image" || (t.dep.DockerConfig.DeployMode == "" && strings.TrimSpace(t.dep.DockerConfig.Image) != "" && strings.TrimSpace(proj.LocalDir) == ""))
				if t.dep.ProcessMode != "legacy" && !isDockerImageOnly {
					needArch[t.arch] = true
				}
			}
			for arch := range needArch {
				emit("", "全局构建", "build", fmt.Sprintf("正在为架构 %s 统一构建并打包产物（将被所有同架构实例共享）...", arch))
				art, err := s.Deployer.BuildAndArchiveWithOptions(ctx, proj, deployer.BuildOptions{
					TargetArch: arch,
					Notes:      req.Notes,
					SkipBuild:  req.SkipBuild,
				}, func(stage, msg string) {
					emit("", "全局构建", stage, msg)
				})
				if err != nil {
					_ = out.SendJSON(map[string]any{"type": "error", "message": "统一构建失败: " + err.Error()})
					return
				}
				artifactByArch[arch] = art.ID
			}
		}
	}

	// Step 2: Deploy to all target instances (rolling or parallel)
	var okCount, failCount int
	var countMu sync.Mutex

	runOne := func(t targetItem) error {
		emitStatus(t.dep.ID, "running", "正在部署...")
		emit(t.dep.ID, t.label, "deploy", fmt.Sprintf("开始部署实例 %s (%s)", t.label, t.dep.RemoteDir))
		_, err := s.Deployer.Deploy(ctx, t.dep.ID, deployer.DeployOptions{
			ArtifactID:  artifactByArch[t.arch],
			BuildNow:    false,
			Incremental: req.Incremental,
			Action:      action,
			Notes:       req.Notes,
		}, func(stage, msg string) {
			emit(t.dep.ID, t.label, stage, msg)
		})
		countMu.Lock()
		if err != nil {
			failCount++
		} else {
			okCount++
		}
		countMu.Unlock()
		if err != nil {
			emitStatus(t.dep.ID, "failed", err.Error())
			return err
		}
		emitStatus(t.dep.ID, "success", "部署成功")
		return nil
	}

	var skipCount int
	if req.Strategy == "parallel" {
		// With stop_on_error, the first failure stops instances that have not started yet.
		var stopped bool
		var stopMu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, t := range targets {
			t := t
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if ctx.Err() != nil {
					emitStatus(t.dep.ID, "failed", "已取消")
					return
				}
				stopMu.Lock()
				skip := stopped
				if skip {
					skipCount++
				}
				stopMu.Unlock()
				if skip {
					emitStatus(t.dep.ID, "skipped", "已跳过（前序实例失败，失败即停止）")
					return
				}
				if err := runOne(t); err != nil && req.StopOnError {
					stopMu.Lock()
					stopped = true
					stopMu.Unlock()
				}
			}()
		}
		wg.Wait()
	} else {
		// Rolling (sequential)
		for i, t := range targets {
			if ctx.Err() != nil {
				emitStatus(t.dep.ID, "failed", "已取消")
				continue
			}
			if err := runOne(t); err != nil && req.StopOnError {
				emit("", "批量发布", "error", "滚动发布策略已开启「失败即停止」，中止后续节点发布")
				for _, rest := range targets[i+1:] {
					emitStatus(rest.dep.ID, "skipped", "已跳过（前序实例失败，失败即停止）")
					skipCount++
				}
				break
			}
		}
	}

	summary := fmt.Sprintf("批量发布完成：成功 %d 台，失败 %d 台（共 %d 台）", okCount, failCount, len(targets))
	if skipCount > 0 {
		summary += fmt.Sprintf("，跳过 %d 台", skipCount)
	}
	_ = out.SendJSON(map[string]any{"type": "done", "message": summary, "ok_count": okCount, "fail_count": failCount, "skip_count": skipCount})
}

// handleWSBuildArtifact builds & archives a project into ~/.dashbord/artifacts without deploying immediately.
func (s *Server) handleWSBuildArtifact(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	proj, err := s.Store.GetProject(projectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	var req struct {
		Arch      string `json:"arch"`
		Notes     string `json:"notes"`
		SkipBuild bool   `json:"skip_build"`
	}
	_ = conn.ReadJSON(&req)

	// Abort the local build when the browser disconnects instead of letting it run on unattended.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	// The build is bound to this WebSocket, but still shows up in the task tray.
	task := events.Task{
		ID: uuid.NewString(), Kind: "build", Module: "deploy", Title: "构建 " + proj.Name, Status: "running",
		Link: &events.Link{Module: "projects", Tab: proj.ID, Ref: "deploy"}, StartedAt: time.Now().UTC(),
	}
	s.Events.Publish(events.TaskEvent(task, true))
	finish := func(status, msg string) {
		now := time.Now().UTC()
		task.Status, task.Message, task.FinishedAt = status, msg, &now
		s.Events.Publish(events.TaskEvent(task, false))
	}

	art, err := s.Deployer.BuildAndArchiveWithOptions(ctx, proj, deployer.BuildOptions{
		TargetArch: req.Arch,
		Notes:      req.Notes,
		SkipBuild:  req.SkipBuild,
	}, func(stage, msg string) {
		if stage != "" && stage != task.Stage {
			task.Stage = stage
			s.Events.Publish(events.TaskEvent(task, false))
		}
		_ = out.SendJSON(map[string]any{
			"type":      "log",
			"timestamp": time.Now().Format("15:04:05"),
			"stage":     stage,
			"message":   msg,
		})
	})
	if err != nil {
		if ctx.Err() != nil {
			finish("cancelled", "浏览器断开，构建已中止")
		} else {
			finish("error", err.Error())
		}
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	finish("success", "产物 "+art.Version)
	_ = out.SendJSON(map[string]any{"type": "done", "artifact": art})
}

// handleWSLogs streams process, docker, journalctl, or custom log file output in real time.
func (s *Server) handleWSLogs(w http.ResponseWriter, r *http.Request) {
	depID := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(depID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	// 自定义日志路径也由本机服务处理，禁止在能力停用时绕过授权直接读取。
	if dep.ProcessMode == "process" {
		ctrl := s.processCtrl()
		if ctrl == nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": "本机服务管理组件未启用"})
			return
		}
		rc, err := ctrl.ProcessLogs(ctx, dep, true, 200)
		if err != nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
			return
		}
		defer rc.Close()
		_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪本机托管进程日志: " + dep.ProjectName})
		go func() {
			<-ctx.Done()
			_ = rc.Close()
		}()
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if err := out.SendJSON(map[string]any{"type": "line", "message": sc.Text()}); err != nil {
				return
			}
		}
		if err := sc.Err(); err != nil && ctx.Err() == nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
		}
		return
	}

	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 12*time.Second)
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	defer client.Close()

	var cmd string
	userMode := false
	if strings.TrimSpace(dep.LegacyLogPath) != "" {
		logPath := dep.LegacyLogPath
		if client.IsLocal() {
			logPath = model.ExpandLocalPath(logPath)
			userMode = sshkit.IsLocalPathUserWritable(logPath)
		}
		cmd = fmt.Sprintf("tail -n 200 -F %s", sshkit.ShellQuote(logPath))
		_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪日志: " + dep.LegacyLogPath})
	} else if dep.ProcessMode == "docker" {
		cname := dep.EffectiveContainerName()
		if client.IsLocal() && !sshkit.LocalDockerNeedsSudo(client) {
			userMode = true
		}
		if dep.DockerConfig.DeployMode == "compose" {
			cmd = fmt.Sprintf("docker compose -p %s logs -f --tail 200", sshkit.ShellQuote(cname))
			_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪 Docker Compose 日志: " + cname})
		} else {
			cmd = fmt.Sprintf("docker logs -f --tail 200 %s", sshkit.ShellQuote(cname))
			_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪 Docker 容器日志: " + cname})
		}
	} else if dep.ProcessMode == "static" && dep.CaddyEnabled {
		var src string
		cmd, src = hostsvc.CaddyLogsCmd(client.Host())
		_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪 Caddy 日志 (" + src + ")"})
	} else {
		cmd = svcmgr.LogsCmd(client.Host(), dep.ServiceName, 200, true)
		_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪 " + svcmgr.Kind(client.Host()) + " 日志: " + dep.ServiceName})
	}

	emitLine := func(line string) {
		_ = out.SendJSON(map[string]any{"type": "line", "message": line})
	}
	if userMode {
		err = client.RunStream(ctx, cmd, emitLine)
	} else {
		_, err = client.RunSudoStream(ctx, cmd, emitLine)
	}
	if err != nil && ctx.Err() == nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
	}
}

// handleWSInitHost executes the selected initialization playbooks with live log streaming. Scripts tagged for
// another OS family (e.g. apt scripts on a Mac) are refused before anything runs.
func (s *Server) handleWSInitHost(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	if model.IsLocalHostID(hostID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本机无需通过远端 SSH 执行新机初始化脚本"))
		return
	}
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	var req struct {
		ScriptIDs    []string `json:"script_ids"`
		CustomScript string   `json:"custom_script"`
	}
	if err := conn.ReadJSON(&req); err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": "无效的初始化参数"})
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	emit := func(msg string) {
		_ = out.SendJSON(map[string]any{"type": "log", "timestamp": time.Now().Format("15:04:05"), "message": msg})
	}

	emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", host.Name, host.Username, host.Host))
	client, err := sshkit.DialContext(ctx, host.Connection(), 15*time.Second)
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	defer client.Close()

	scripts := make([]*deploymodel.InitScript, 0, len(req.ScriptIDs))
	for _, sid := range req.ScriptIDs {
		sc, err := s.Store.GetInitScript(sid)
		if err != nil {
			emit("跳过不存在的脚本: " + sid)
			continue
		}
		if !model.PlatformMatches(sc.Platforms, host.OSFamily) {
			_ = out.SendJSON(map[string]any{"type": "error", "message": fmt.Sprintf("脚本 [%s] 适用于 %s，与目标机器系统 (%s) 不匹配，已取消执行", sc.Name, sc.Platforms, hostOSLabel(host))})
			return
		}
		scripts = append(scripts, sc)
	}
	for _, sc := range scripts {
		emit("========================================")
		emit("开始执行初始化项: " + sc.Name)
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, sc.Script, emit); err != nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": fmt.Sprintf("执行 [%s] 失败: %v", sc.Name, err)})
			return
		}
	}

	if strings.TrimSpace(req.CustomScript) != "" {
		emit("========================================")
		emit("开始执行自定义初始化脚本")
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, req.CustomScript, emit); err != nil {
			_ = out.SendJSON(map[string]any{"type": "error", "message": "执行自定义脚本失败: " + err.Error()})
			return
		}
	}

	// Re-probe host to update installed tools badges immediately!
	emit("初始化完成，正在重新探测目标机器组件状态...")
	res, _ := monitor.ProbeHost(ctx, s.Store, host.ID, s.probeFRP)
	_ = out.SendJSON(map[string]any{"type": "done", "message": "全部初始化项执行完成", "probe": res})
}

// handleWebSSH bridges xterm.js over WebSocket directly to an SSH PTY with 1-click root sudo elevation.
func hostOSLabel(h *deploymodel.Host) string {
	if h.OSInfo != "" {
		return h.OSInfo
	}
	if h.OSFamily != "" {
		return h.OSFamily
	}
	return "未探测"
}

func (s *Server) handleWebSSH(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	if model.IsLocalHostID(hostID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本机无需通过 SSH 连接，请使用本机终端或本机服务管理"))
		return
	}
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &wsWriter{Conn: conn}

	client, err := sshkit.Dial(host.Connection())
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "data", "data": "\r\n\x1b[31mSSH 连接失败: " + err.Error() + "\x1b[0m\r\n"})
		return
	}
	defer client.Close()

	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	pty, err := client.OpenPTY(cols, rows)
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "data", "data": "\r\n\x1b[31m打开终端 PTY 失败: " + err.Error() + "\x1b[0m\r\n"})
		return
	}
	defer pty.Close()

	// Stream PTY stdout/stderr -> browser. Reads can split a multi-byte UTF-8 character; the incomplete
	// tail is carried into the next frame so CJK output is never turned into U+FFFD by JSON encoding.
	var pumps sync.WaitGroup
	pump := func(rd io.Reader) {
		defer pumps.Done()
		buf := make([]byte, 8192)
		var carry []byte
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				chunk := append(carry, buf[:n]...)
				valid, rest := splitIncompleteUTF8(chunk)
				carry = append([]byte(nil), rest...)
				if len(valid) > 0 {
					if sendErr := out.SendJSON(map[string]any{"type": "data", "data": string(valid)}); sendErr != nil {
						return
					}
				}
			}
			if err != nil {
				if len(carry) > 0 {
					_ = out.SendJSON(map[string]any{"type": "data", "data": string(carry)})
				}
				return
			}
		}
	}
	pumps.Add(2)
	go pump(pty.Stdout)
	go pump(pty.Stderr)

	// When the remote shell exits (e.g. the user typed `exit`), flush output and close the WebSocket so
	// the browser notices instead of hanging in a "connected" state.
	go func() {
		_ = pty.Session.Wait()
		pumps.Wait()
		_ = out.SendJSON(map[string]any{"type": "data", "data": "\r\n\x1b[33m[远端会话已结束]\x1b[0m\r\n"})
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "session ended"), time.Now().Add(time.Second))
		_ = conn.Close()
	}()

	// Read browser -> PTY input / resize / elevate_root
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var msg struct {
			Type string `json:"type"` // input | resize | elevate_root
			Data string `json:"data"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "input":
			_, _ = pty.Stdin.Write([]byte(msg.Data))
		case "resize":
			_ = pty.Resize(msg.Cols, msg.Rows)
		case "elevate_root":
			_ = pty.ElevateRoot()
		}
	}
}
