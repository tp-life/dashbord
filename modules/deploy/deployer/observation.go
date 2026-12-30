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
	if !CanObserve(before) || release == nil || release.Status != "success" || release.DeploymentID != before.ID {
		return delivery.ErrTargetChanged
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
	if err != nil {
		return delivery.ErrTargetChanged
	}
	p, err := e.Store.GetProject(before.ProjectID)
	if err != nil || checkConfirmation(ctx, before, p, h) != nil {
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
	end := time.Now().Add(window)
	var observed time.Time
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		d, err := e.Store.GetDeployment(before.ID)
		if err != nil || d == nil || d.CurrentRelease != release.Version ||
			!observed.IsZero() && !d.UpdatedAt.Equal(observed) {
			return delivery.ErrTargetChanged
		}
		// 排除本次交付必然改变的三个字段，其他配置、连接路线和项目模板仍须与原授权逐项匹配。
		snapshot := *d
		snapshot.CurrentRelease, snapshot.CurrentArtifactSHA256, snapshot.UpdatedAt = before.CurrentRelease, before.CurrentArtifactSHA256, before.UpdatedAt
		currentProject, err := e.Store.GetProject(before.ProjectID)
		if err != nil {
			return delivery.ErrTargetChanged
		}
		currentHost, err := e.Store.GetHost(before.HostID)
		if err != nil || checkConfirmation(ctx, &snapshot, currentProject, currentHost) != nil {
			return delivery.ErrTargetChanged
		}
		observed = d.UpdatedAt
		if release.ArtifactID != "" || release.Version != "" && UsesPackage(currentProject, d, "deploy") {
			if err = verifyCurrent(client, d.EffectiveRemoteDir(), release.Version); err != nil {
				return err
			}
		}
		// 观察不收集命令输出或健康地址，回调丢弃阶段、格式和参数，只向任务公开固定结论。
		if err = e.runHealthCheck(ctx, client, d, func(string, string, ...any) {}); err != nil {
			return errors.New("观察窗内健康检查未通过")
		}
		remaining := time.Until(end)
		if remaining <= 0 {
			return nil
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
