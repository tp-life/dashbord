// 本机服务拥有受托进程的存储和生命周期。调用方只可操作其项目下已经登记的进程。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// handleDeploymentProcess 接收 ctx（调用上下文）、caller（宿主身份）和 arg（JSON 原文）。
// 返回 JSON 回执或由调用方关闭的日志流。权限、格式、关联失效及进程操作错误直接返回。
func (m *Module) handleDeploymentProcess(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "deploy" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var q deploymentRequest
	if !ok || json.Unmarshal(raw, &q) != nil || strings.TrimSpace(q.ProjectID) == "" {
		return nil, errors.New("本机托管请求无效")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 只有首次登记允许没有服务标识。关联失效时不能用同名进程替代，删除和停止允许幂等重放。
	var svc *LocalService
	if q.ServiceID != "" {
		existing, err := m.st.GetLocalService(q.ServiceID)
		if errors.Is(err, ErrNotFound) && (q.Op == "remove" || q.Op == "stop") {
			return json.Marshal(deploymentReply{ID: q.ServiceID})
		}
		if err != nil {
			return nil, err
		}
		if existing.Kind != LocalKindProcess || existing.ProjectID != q.ProjectID {
			return nil, broker.ErrCapabilityDenied
		}
		svc = existing
	} else if q.Op != "prepare" {
		return nil, errors.New("缺少进程标识")
	}

	reply := deploymentReply{ID: q.ServiceID}
	var err error
	switch q.Op {
	case "check":
		// 已在入口完成读取和归属检查，预检不可触发进程采样或写入。
		return json.Marshal(reply)
	case "prepare":
		reply.ID, err = m.prepareDeployment(q, svc)
	case "activate":
		err = m.activateDeployment(ctx, svc, q.AutoStart)
	case "status":
		reply.Status, reply.Message = m.deploymentStatus(ctx, svc)
	case "remove":
		err = m.removeDeployment(ctx, svc.ID)
	case "enable", "disable":
		_, err = m.setProcessAutoStart(svc, q.Op == "enable")
		m.kick()
	case "logs", "start", "stop", "restart":
		p, ok := m.provider(LocalKindProcess)
		if !ok {
			return nil, ErrUnsupported
		}
		// 流的生命周期由请求上下文控制，不能在返回前关闭读取端。
		if q.Op == "logs" {
			return p.Logs(ctx, svc, q.Follow, q.Lines)
		}
		err = p.Control(ctx, svc, q.Op)
		m.kick()
	default:
		return nil, errors.New("不支持的本机托管操作")
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(reply)
}

// prepareDeployment 以 q（进程请求）和 existing（可空的本地记录）创建或更新配置，返回标识或目录、存储错误。
// 新服务在调用方确认绑定前禁止自动启动。这里仅写本模块单条记录，不跨模块持锁。
func (m *Module) prepareDeployment(q deploymentRequest, existing *LocalService) (string, error) {
	if st, err := os.Stat(q.Cwd); err != nil || !st.IsDir() {
		return "", fmt.Errorf("本地部署运行目录不存在: %s", q.Cwd)
	}
	in := LocalService{Kind: LocalKindProcess, ProjectID: q.ProjectID}
	if existing != nil {
		in = *existing
	}
	in.Name = q.Name
	if in.GroupName == "" || in.GroupName == "默认分组" {
		in.GroupName = "本地部署"
	}
	if strings.TrimSpace(in.Notes) == "" {
		in.Notes = q.Notes
	}
	in.Spec = LocalServiceSpec{Command: strings.TrimSpace(q.Command), Cwd: q.Cwd, LogPath: q.LogPath, Restart: "on-failure"}
	if existing != nil && existing.Spec.AutoStart {
		in.Spec.AutoStart = true
		in.Spec.Restart = "always"
	}
	in.EnvVars = q.EnvVars
	in.ConfigPaths = q.ConfigPaths
	var saved *LocalService
	var err error
	if existing == nil {
		saved, err = m.st.CreateLocalService(in)
	} else {
		saved, err = m.st.UpdateLocalService(existing.ID, in)
	}
	if err != nil {
		return "", err
	}
	return saved.ID, nil
}

// setProcessAutoStart 按 on（布尔值）同时设置 svc（本机记录）的自启和重启策略。
// 单次更新避免两个字段分开落盘，返回最新服务或写入错误，不持锁等待进程。
func (m *Module) setProcessAutoStart(svc *LocalService, on bool) (*LocalService, error) {
	in := *svc
	in.Spec.AutoStart = on
	in.Spec.Restart = "on-failure"
	if on {
		in.Spec.Restart = "always"
	}
	if svc.Spec.AutoStart == on && svc.Spec.Restart == in.Spec.Restart {
		return svc, nil
	}
	return m.st.UpdateLocalService(svc.ID, in)
}

// activateDeployment 在 ctx（调用上下文）内按 auto（自启标志）重启 svc（已关联进程）。
// 返回停止、写入、启动或取消错误。停止失败时保留原进程，避免并发启动两个副本。
func (m *Module) activateDeployment(ctx context.Context, svc *LocalService, auto bool) error {
	if err := m.sup.Stop(ctx, svc.ID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	svc, err := m.setProcessAutoStart(svc, auto)
	if err != nil {
		return err
	}
	if err := m.sup.Start(svc); err != nil {
		return fmt.Errorf("启动本机托管进程失败: %w", err)
	}
	// 给立即退出的进程一个短暂观察窗口，长时间健康检查仍由发布流程负责。
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}
	snap := m.sampleOne(ctx, svc, nil)
	m.kick()
	if snap != nil && snap.Status.State == StateFailed {
		return fmt.Errorf("本机托管进程启动后异常退出: %s", snap.Status.Error)
	}
	return nil
}

// deploymentStatus 在 ctx（采样上下文）内检查 svc（已验证的进程），返回状态和说明，采样缺失时报告未知。
func (m *Module) deploymentStatus(ctx context.Context, svc *LocalService) (string, string) {
	snap := m.sampleOne(ctx, svc, nil)
	if snap == nil {
		return "unknown", "本机服务暂无采样"
	}
	autoTxt := "关闭"
	if svc.Spec.AutoStart {
		autoTxt = "开启"
	}
	switch snap.Status.State {
	case StateRunning:
		if snap.Status.MainPID > 0 {
			return "running", fmt.Sprintf("本机托管进程运行中 (PID %d, 自启: %s)", snap.Status.MainPID, autoTxt)
		}
		return "running", fmt.Sprintf("本机托管进程运行中 (自启: %s)", autoTxt)
	case StateStarting:
		msg := snap.Status.SubState
		if msg == "" {
			msg = "等待自动重启"
		}
		return "failed", "本机托管进程异常重启中: " + msg
	case StateFailed:
		if snap.Status.Error != "" {
			return "failed", "本机托管进程异常退出: " + snap.Status.Error
		}
		if snap.Status.ExitCode != nil {
			return "failed", fmt.Sprintf("本机托管进程异常退出 (退出码 %d)", *snap.Status.ExitCode)
		}
		return "failed", "本机托管进程异常退出"
	default:
		return "stopped", fmt.Sprintf("本机托管进程已停止 (自启: %s)", autoTxt)
	}
}

// removeDeployment 按 id（已验证服务标识）在 ctx（调用上下文）内停止并删除进程。
// 先停止再单条删除，不持数据库锁等待进程。并发删除视为成功，其余错误阻止调用方继续清理。
func (m *Module) removeDeployment(ctx context.Context, id string) error {
	if err := m.sup.Stop(ctx, id); err != nil {
		return err
	}
	if err := m.st.DeleteLocalService(id); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	m.sup.Forget(id)
	m.forgetSniff(id)
	m.forgetAbout(id)
	m.mu.Lock()
	delete(m.snaps, id)
	delete(m.hist, id)
	m.mu.Unlock()
	return nil
}
