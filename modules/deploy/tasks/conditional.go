// 条件任务复用本机交付受理与取消机制。唯一唤醒源是本次明确授权创建的单次计时器，启动、同步和备份恢复均不装载计划。
package tasks

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
)

// automaticSession 的生命周期仅限本次启用的执行进程。停用会取消等待和正在复核的任务，再次启用分配全新身份。
type automaticSession struct {
	id   string
	ctx  context.Context
	stop context.CancelFunc
}

// SetDeliveryEnabled 接收 enabled（bool，模块是否启用），无返回值和错误。
// 与受理登记共用短锁，确保停用时同时撤销人工预览和定时许可。保留已受理的人工任务及其回执，
// 重新启用后只能重新申请许可。此处不等待网络查询，也不在临界区内读取数据库。
func (m *DeployManager) SetDeliveryEnabled(enabled bool) {
	m.admission.Lock()
	defer m.admission.Unlock()
	m.reviewsDisabled = !enabled
	if !enabled {
		m.reviewEpoch++
		clear(m.reviews)
		// 跨代请求一律被拒，旧签发顺序不再参与本轮判断。
		m.reviewCount = 0
		clear(m.reviewHistory[:])
	}
	m.setAutomaticSessionLocked(enabled)
}

// SetAutomaticSession 接收 enabled（bool，是否单独启用条件发布），无返回值和错误。短锁只切换身份，不跨锁等待协程。
// 停用时立即使已签发的条件预览失效，即使旧预览随后才完成网络读取，也不能绑定到新会话。
func (m *DeployManager) SetAutomaticSession(enabled bool) {
	m.admission.Lock()
	defer m.admission.Unlock()
	m.setAutomaticSessionLocked(enabled && !m.reviewsDisabled)
}

// setAutomaticSessionLocked 接收 enabled（bool，是否允许条件发布），无返回值或错误。
// 调用者已持有 admission。单独停用条件发布时保留同一模块内仍有效的人工确认。
func (m *DeployManager) setAutomaticSessionLocked(enabled bool) {
	if enabled {
		if m.session == nil {
			ctx, stop := context.WithCancel(context.Background())
			m.session = &automaticSession{id: uuid.NewString(), ctx: ctx, stop: stop}
		}
		return
	}
	if m.session != nil {
		m.session.stop()
		m.session = nil
	}
	for key, p := range m.reviews {
		if p.session != nil {
			delete(m.reviews, key)
		}
	}
}

// StartWindowView 仅展示一次授权的起止时间，不含进程标识、内部核对摘要或连接参数。
type StartWindowView struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

// scheduleScope 接收 req（待预览的参数），返回当前进程身份或拒绝错误。只允许已有归档的完整传输，不能借定时模式执行构建或覆盖指令。
func (m *DeployManager) scheduleScope(req DeployTaskRequest) (*automaticSession, error) {
	if req.Level != delivery.Conditional {
		if req.StartAt != nil || req.AuthorizeOnce {
			return nil, delivery.ErrReviewRequired
		}
		return nil, nil
	}
	if req.Kind != "single" || req.Strategy != "" || req.StopOnError || req.Rollout != nil || req.Mode != "deploy" || req.Action != "deploy" || req.StartAt == nil || req.StartAt.IsZero() ||
		len(req.DeploymentIDs) != 0 || req.DeploymentID == "" || req.ArtifactID == "" || req.CIRun == "" || req.BuildNow ||
		req.SkipBuild || req.Incremental || req.OverridePath != "" || req.TargetVersion != "" ||
		len(req.OverrideConfigs)+len(req.FillMissingPaths)+len(req.ReinitPaths) > 0 {
		return nil, errors.New("L3 只允许单实例、已有归档、指定运行和完整传输，不能附加覆盖或重置指令")
	}
	m.admission.Lock()
	session := m.session
	m.admission.Unlock()
	if session == nil || session.ctx.Err() != nil {
		return nil, delivery.ErrAutomationUnavailable
	}
	return session, nil
}

// conditionalTarget 接收实例 d、项目投影 p、主机 h 和预检目标 target，返回已确认的环境或不适合无人值守的原因。
// 人工核对过的通用提示仍显示在预览中。单目标缺少近期巡检、恢复版本、可用探活或固定主机身份时不接受定时任务。
func conditionalTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host, target ReviewTarget) (delivery.Environment, error) {
	env := delivery.Environment{ID: d.EnvironmentID, ProjectID: d.ProjectID, Name: d.EnvironmentName, Risk: d.EnvironmentRisk}
	if env.RequiresConfirmation() || !p.AutomationAllowed || p.Recycled || model.IsLocalHostID(d.HostID) ||
		!target.usesPackage || d.CurrentRelease == "" || !deployer.CanObserve(d) || d.RuntimeStatus != "running" {
		return env, errors.New("L3 需要运行中的开发或测试远端实例，且已有发布版本并配置健康检查")
	}
	for _, node := range append([]*deploymodel.Host{h}, h.JumpChain...) {
		if node == nil || strings.TrimSpace(node.HostKeyFP) == "" || node.KeyFileMissing || node.JumpUnavailable {
			return env, errors.New("请先人工核对目标与所有跳板的主机指纹和凭据")
		}
	}
	for _, item := range target.Findings {
		if item.Level == "warning" {
			return env, errors.New("实例预检仍需人工处理，无法定时发布：" + item.Message)
		}
	}
	return env, nil
}

// bindSchedule 接收 req（计划意图）、view（本次展示）和已采样的许可接收者，返回绑定错误。
// 首次预览的随机号只用于关联前端响应。正式任务号由服务器根据核实的计划派生，确认和远端始终使用同一个号码。
func (p *reviewPermit) bindSchedule(req DeployTaskRequest, view *DeliveryReview) error {
	if p.session == nil || p.session.ctx.Err() != nil || view.CI == nil || len(view.Targets) != 1 || view.Targets[0].ID != req.DeploymentID || req.StartAt == nil {
		return delivery.ErrAutomationUnavailable
	}
	plan := &p.plan
	plan.Device = p.session.id
	plan.Instance = req.DeploymentID
	plan.Host = view.Targets[0].HostID
	plan.From = req.StartAt.UTC()
	plan.Artifact = p.source.ArtifactID
	plan.Digest = p.source.SHA256
	plan.Run = p.ciSnapshot
	key, err := plan.ExecutionKey()
	if err != nil {
		return errors.New("L3 需同仓库 GitHub 首次推送运行通过，当前分支尖端与归档提交一致，且有效平台产物摘要命中")
	}
	view.Schedule = &StartWindowView{From: plan.From, Until: plan.From.Add(delivery.StartWindow)}
	view.RequestID = key
	req.RequestID = key
	p.input, err = req.inputDigest()
	return err
}

// sameReview 接收另一次采样 current，返回许可的目标、来源、设备、运行和预警是否仍一致，无错误。
// 会话指针同时约束启停代际；用户重新启用模块不能复活旧计划。
func (p reviewPermit) sameReview(current reviewPermit) bool {
	return p.session == current.session && p.plan == current.plan && p.ciSnapshot == current.ciSnapshot &&
		p.preflight == current.preflight && p.source.Matches(current.source) && maps.Equal(p.targets, current.targets)
}

// awaitSchedule 接收 ctx（已受理任务上下文）和 req（冻结参数），返回可进入执行器的上下文或取消、超时及证据变化错误。
// 等待期间不占用数据库、实例锁或 SSH。进程休眠错过窗口时停止；取证失败也没有定时重试。
func (m *DeployManager) awaitSchedule(ctx context.Context, req DeployTaskRequest) (context.Context, error) {
	approved := req.scheduled
	if approved == nil || approved.session == nil || approved.session.ctx.Err() != nil {
		return ctx, delivery.ErrAutomationUnavailable
	}
	plan := approved.plan
	timer := time.NewTimer(time.Until(plan.From))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx, ctx.Err()
	case <-timer.C:
	}
	until := plan.From.Add(delivery.StartWindow)
	if now := time.Now(); now.Before(plan.From) || !now.Before(until) {
		return ctx, delivery.ErrAutomationUnavailable
	}
	check, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	view, current, err := m.inspectReview(check, req)
	if err != nil {
		return ctx, err
	}
	if check.Err() != nil || !approved.sameReview(current) || view.RequestID != req.RequestID {
		return ctx, delivery.ErrReviewRequired
	}
	return deployer.WithConditionalPlan(ctx, current.plan), nil
}

// conflictsWithSchedule 接收 candidate（尚未启动的任务），返回是否与在途定时任务争用实例，无错误。
// 调用者持有受理锁，先复制任务指针再读单项锁。仅对涉及定时授权的组合加限制，同号并发交给原回执协议去重。
func (m *DeployManager) conflictsWithSchedule(candidate *deployTask) bool {
	m.mu.RLock()
	var jobs []*deployTask
	for _, job := range m.tasks {
		if job.id != candidate.id && (job.conditional || candidate.conditional) {
			jobs = append(jobs, job)
		}
	}
	m.mu.RUnlock()
	for _, job := range jobs {
		job.mu.Lock()
		running := job.status == "running"
		job.mu.Unlock()
		if !running {
			continue
		}
		// 各任务的成员在受理前已冻结，至少一方为单目标，按稳定实例标识相交即可。
		for _, id := range candidate.deploymentIDs {
			for _, other := range job.deploymentIDs {
				if id == other {
					return true
				}
			}
		}
	}
	return false
}
