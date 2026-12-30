// 定时交付的最后准入点在同一实例的远端独占区内。计划由受理任务注入，执行器不读取浏览器授权字段。
package deployer

import (
	"context"
	"strconv"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/targetguard"
	"dashbord/modules/hostkit/sshkit"
)

// conditionalKey 隔离服务端重新采样的计划与普通人工确认。
type conditionalKey struct{}

// WithConditionalPlan 接收 ctx（可撤销任务上下文）和 plan（到时重新核实的计划），返回派生上下文，无错误。
// 窗口只限制首次业务写入，后续切换、恢复和终态处理仍使用原任务的取消语义。
func WithConditionalPlan(ctx context.Context, plan delivery.ConditionalPlan) context.Context {
	return context.WithValue(ctx, conditionalKey{}, plan)
}

// authorizePrepared 接收 ctx（任务）、client（已连接目标）、claim（同一占用）、d（已锁实例）、a（已核实归档）。
// 返回最终准入错误。仅在明确的定时计划中执行额外读取，取消、换机、版本漂移和无回执均停止，不触发补偿或重试。
func (e *Engine) authorizePrepared(ctx context.Context, client sshkit.Target, claim *targetguard.Claim, d *deploymodel.Deployment, a *deploymodel.Artifact) error {
	plan, ok := ctx.Value(conditionalKey{}).(delivery.ConditionalPlan)
	if !ok {
		return nil
	}
	// 缺少受理时冻结的目标时一律拒绝，不能沿用内部人工调用的无确认兼容路径。
	if _, ok := ctx.Value(confirmedScope{}).(map[string]TargetBinding); !ok {
		return delivery.ErrReviewRequired
	}
	key, err := plan.ExecutionKey()
	if err != nil || ctx.Err() != nil || client == nil || a == nil || a.ProjectID != d.ProjectID || client.IsLocal() || d.CurrentRelease == "" {
		return delivery.ErrAutomationUnavailable
	}
	grant := plan.Grant()
	if now := time.Now(); now.Before(grant.From) || !now.Before(grant.Until) {
		return delivery.ErrAutomationUnavailable
	}
	check, cancel := context.WithDeadline(ctx, grant.Until)
	defer cancel()
	// 人工停止、其他设备切换和目录失效都可能发生在定时等待期间。只有旧版本仍在运行才允许本次原位更新。
	if verifyCurrent(client, d.EffectiveRemoteDir(), d.CurrentRelease) != nil || InspectHealth(check, client, d) != "passed" {
		return delivery.ErrAutomationUnavailable
	}
	// 网络核对结束后重读全部授权投影，不跨网络持有 SQLite 事务。仅比较实例更新时间无法发现跳板或项目默认值变更。
	current, err := e.Store.GetDeployment(d.ID)
	if err != nil || current == nil || current.CurrentRelease != d.CurrentRelease || current.RuntimeStatus != "running" {
		return delivery.ErrTargetChanged
	}
	project, err := e.Store.GetProject(current.ProjectID)
	if err != nil || project == nil || !project.AutomationAllowed {
		return delivery.ErrTargetChanged
	}
	host, err := e.Store.GetHost(current.HostID)
	if err != nil || host == nil || checkConfirmation(ctx, current, project, host) != nil {
		return delivery.ErrTargetChanged
	}
	// 独占依据为同一随机所有者及本次步骤的实际读回，不能仅使用预览时的主机在线状态。
	probe, stop := context.WithTimeout(check, 12*time.Second)
	defer stop()
	if err = claim.ConfirmPrepared(probe, current.ID, key); err != nil {
		return err
	}
	if check.Err() != nil {
		return check.Err()
	}
	evidence := delivery.AutomaticEvidence{
		Device: plan.Device, Instance: current.ID, Host: current.HostID, Artifact: a.ID, Digest: a.SHA256,
		Branch: plan.Run.Branch, Check: strconv.FormatInt(plan.Run.Workflow, 10), Run: plan.Run,
		Environment: delivery.Environment{ID: current.EnvironmentID, ProjectID: current.ProjectID, Name: current.EnvironmentName, Risk: current.EnvironmentRisk},
		Commit:      a.GitCommit, CheckedCommit: plan.Run.Commit, ExecutionKey: key,
		Passed: plan.Run.Matched && plan.Run.BranchHead, Exclusive: true, Recoverable: true, LeaseUntil: grant.Until,
	}
	return (delivery.Authorization{Level: delivery.Conditional, Targets: 1, Action: "deploy"}).AllowAutomatic(grant, evidence, time.Now())
}
