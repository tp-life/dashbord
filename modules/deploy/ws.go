// 部署的实时操作入口将一次授权绑定到最初看到的实例版本，断开时取消未完成操作。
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
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/svcmgr"
	"dashbord/modules/deploy/tasks"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	hostsvc "dashbord/modules/hostkit/svcmgr"
	"dashbord/modules/hostkit/wsx"
)

var wsUpgrader = &wsx.WSUpgrader

type wsWriter = wsx.WSWriter

var splitIncompleteUTF8 = wsx.SplitIncompleteUTF8

// handleWSDeploy 接收 w（响应）、r（实例连接），无返回值。单项发布和回滚也必须完成一次确认。
func (s *Server) handleWSDeploy(w http.ResponseWriter, r *http.Request) { s.reviewSocket(w, r, false) }

// handleWSDeployBatch 接收 w（响应）、r（项目批量连接），无返回值。沿用同一目标集、策略与后台受理回执。
func (s *Server) handleWSDeployBatch(w http.ResponseWriter, r *http.Request) {
	s.reviewSocket(w, r, true)
}

// reviewSocket 接收 w（响应）、r（升级请求）、batch（是否按项目批量发布），无返回值。
// 第一帧只申请预览，第二帧回传确认号和警告确认，不接受替换计划。旧客户端仅发送第一帧时绝不会启动构建或连接主机。
func (s *Server) reviewSocket(w http.ResponseWriter, r *http.Request, batch bool) {
	// 升级握手和首帧均可能等待用户，不能让停用前建立的连接借用重启后的许可。
	attempt := s.DeployTasks.BeginReview()
	id := chi.URLParam(r, "id")
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1 << 20)
	out := &wsWriter{Conn: conn}
	// fail 接收 err（协议或业务错误），尽力发送一次失败提示，无返回值。连接断开时不得重试交付。
	fail := func(err error) { _ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()}) }
	var first struct {
		tasks.DeployTaskRequest
		ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
	}
	_, message, err := conn.NextReader()
	if err != nil || !decodeDeliveryInput(message, &first, false) {
		fail(delivery.ErrReviewRequired)
		return
	}
	req := first.DeployTaskRequest
	// 旧实时协议不能展示定时窗口及服务器派生的任务号，拒绝取得定时授权。
	if req.Level == delivery.Conditional {
		fail(delivery.ErrAutomationUnavailable)
		return
	}
	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}
	if batch {
		req.ProjectID = id
		req.Kind = "batch"
	} else {
		req.DeploymentID = id
		req.Kind = "single"
		if req.ExpectedVersions == nil && !first.ExpectedUpdatedAt.IsZero() {
			req.ExpectedVersions = delivery.TargetVersions{id: first.ExpectedUpdatedAt}
		}
	}
	if _, err = s.deliveryAccess(req); err != nil {
		fail(err)
		return
	}
	review, err := attempt.Prepare(r.Context(), req)
	if err != nil {
		fail(err)
		return
	}
	// 第二帧缺失、断线或权限变化时撤销这条连接的预览。已受理的任务只保留独立回执。
	defer s.DeployTasks.DiscardReview(review.Confirmation)
	if err = out.SendJSON(map[string]any{"type": "review", "review": review}); err != nil {
		return
	}
	// 确认窗口到期即停止等待，失联后不保留任何自动执行意图。
	if err = conn.SetReadDeadline(review.Expires); err != nil {
		return
	}
	var next struct {
		AcknowledgeWarnings bool   `json:"acknowledge_warnings"`
		Confirmation        string `json:"confirmation"`
		RequestID           string `json:"request_id"`
	}
	// 第二帧只允许声明已核对的任务号、确认号和警告选择，不允许夹带替换后的计划。
	_, message, err = conn.NextReader()
	if err != nil || !decodeDeliveryInput(message, &next, true) || next.Confirmation != review.Confirmation || next.RequestID != review.RequestID {
		fail(delivery.ErrReviewRequired)
		return
	}
	if err = conn.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	req.Confirmation = next.Confirmation
	req.AcknowledgeWarnings = next.AcknowledgeWarnings
	authorized, err := s.deliveryAccess(req)
	if err != nil {
		fail(err)
		return
	}
	accepted, err := s.DeployTasks.StartAuthorized(r.Context(), req, authorized)
	if err != nil {
		fail(err)
		return
	}
	// 首次受理后连接仅用于订阅，断线不重放也不猜测执行结果。任务号可经统一回执接口核对。
	snap, ch, unsub, err := s.DeployTasks.Subscribe(accepted.ID)
	if err != nil {
		fail(err)
		return
	}
	defer unsub()
	s.streamDelivery(r, conn, snap, ch)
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
