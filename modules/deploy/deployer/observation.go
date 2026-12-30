// 渐进发布在每个实例完成后重新核对版本和健康信号。观察只读，不再执行切换、自动修复或回滚。
package deployer

import (
	"context"
	"errors"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
)

// CanObserve 接收 d（已解析的部署实例），返回是否具备可重复执行的健康探测，无错误。
// 未配置检查不能被当作已通过观察，金丝雀首批和后续批次采用相同成功条件。
func CanObserve(d *deploymodel.Deployment) bool {
	return d != nil && (d.HealthCheckType == "http" || d.HealthCheckType == "tcp") && strings.TrimSpace(d.HealthCheckTarget) != ""
}

// ObserveRelease 接收 ctx（可取消的批次）、before（获授权的实例）、release（本次已成功回执）及 window（观察时长）。
// 返回目标变化、连接或健康检查错误。观察期间不长持数据库事务，按不超过五秒的间隔复查，观察结束还需最后一次成功。
func (e *Engine) ObserveRelease(ctx context.Context, before *deploymodel.Deployment, release *deploymodel.Release, window time.Duration) error {
	if window <= 0 {
		return nil
	}
	if !CanObserve(before) || release == nil || release.ID == "" || release.FinishedAt == nil ||
		release.Status != "success" || release.DeploymentID != before.ID {
		return delivery.ErrTargetChanged
	}
	// 执行上下文来自该台实例的实际选包。配置同步沿用原摘要，不能用批次构建前的输入摘要冒充最终制品。
	digest := before.CurrentArtifactSHA256
	if release.ArtifactID != "" {
		proof, ok := ctx.Value(reviewedSourceKey{}).(ReviewedSource)
		if !ok || proof.Build || proof.ArtifactID != release.ArtifactID || proof.SHA256 == "" || release.Version == "" {
			return delivery.ErrReviewRequired
		}
		digest = proof.SHA256
	}
	// 单实例串行锁只覆盖这次只读观察。取得锁前可能已有另一项发布完成，必须重新核对实际指向。
	unlock, err := e.lockDeployment(before.ID)
	if err != nil {
		return err
	}
	defer unlock()
	done, err := e.Store.BeginDeploymentOperation()
	if err != nil {
		return err
	}
	defer done()
	h, err := e.Store.GetHost(before.HostID)
	if err != nil || h == nil || h.ID != before.HostID {
		return delivery.ErrTargetChanged
	}
	p, err := e.Store.GetProject(before.ProjectID)
	if err != nil || p == nil || p.ID != before.ProjectID || checkConfirmation(ctx, before, p, h) != nil {
		return delivery.ErrTargetChanged
	}
	if err = e.checkActivation(ctx, before); err != nil {
		return err
	}
	client, err := sshkit.ConnectTarget(ctx, h.Connection(), 12*time.Second)
	if err != nil {
		return errors.New("观察期间无法连接已确认主机")
	}
	defer client.Close()
	// 无参数，返回当前配置、连接或目录变化错误。发布事务使用同一时间写入实例和终态，
	// 首次观察就必须核对该时间，不能把释放执行锁后发生的下一次配置同步当成自己的结果。
	verify := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		d, err := e.Store.GetDeployment(before.ID)
		if err != nil || d == nil || d.ID != before.ID || d.ProjectID != before.ProjectID || d.HostID != before.HostID ||
			d.CurrentRelease != release.Version || d.CurrentArtifactSHA256 != digest || !d.UpdatedAt.Equal(*release.FinishedAt) {
			return delivery.ErrTargetChanged
		}
		// 先核实本次发布写入的结果，再还原预览时的三个字段用于授权比较。首次本机托管会新建绑定，
		// 只在原来没有服务编号时允许这项回填，后续改绑会被实例版本检查拦截。
		snapshot := *d
		snapshot.CurrentRelease, snapshot.CurrentArtifactSHA256, snapshot.UpdatedAt = before.CurrentRelease, before.CurrentArtifactSHA256, before.UpdatedAt
		if client.IsLocal() && before.ProcessMode == "process" && before.LocalServiceID == "" {
			snapshot.LocalServiceID = ""
		}
		currentProject, err := e.Store.GetProject(before.ProjectID)
		if err != nil || currentProject == nil || currentProject.ID != before.ProjectID {
			return delivery.ErrTargetChanged
		}
		currentHost, err := e.Store.GetHost(before.HostID)
		if err != nil || currentHost == nil || currentHost.ID != before.HostID || checkConfirmation(ctx, &snapshot, currentProject, currentHost) != nil {
			return delivery.ErrTargetChanged
		}
		if err := e.checkActivation(ctx, d); err != nil {
			return err
		}
		if release.ArtifactID != "" || release.Version != "" && UsesPackage(currentProject, d, "deploy") {
			if err = verifyCurrent(client, d.EffectiveRemoteDir(), release.Version); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	end := time.Now().Add(window)
	for {
		if err := verify(); err != nil {
			return err
		}
		// 启动时可以等待服务就绪，观察期间每次采样只探测一次。失败立即阻止下一批，不用重试掩盖短暂故障。
		if InspectHealth(ctx, client, before) != "passed" {
			return errors.New("观察窗内健康检查未通过")
		}
		remaining := time.Until(end)
		if remaining <= 0 {
			// 最后一次网络探测也可能遇到切换或撤权。响应到达后再核实，避免凭旧的成功响应放行。
			return verify()
		}
		timer := time.NewTimer(min(5*time.Second, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
