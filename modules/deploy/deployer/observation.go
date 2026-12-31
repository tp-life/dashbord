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

// ObserveRelease 接收 ctx（可取消的批次）、before（实例）、release（本次已成功回执）及 window（观察时长）。
// 返回目标变化、连接或健康检查错误。观察期间不长持数据库事务，按不超过五秒的间隔复查，观察结束还需最后一次成功。
func (e *Engine) ObserveRelease(ctx context.Context, before *deploymodel.Deployment, release *deploymodel.Release, window time.Duration) error {
	if window <= 0 {
		return nil
	}
	if !CanObserve(before) || release == nil || release.ID == "" || release.FinishedAt == nil ||
		release.Status != "success" || release.DeploymentID != before.ID {
		return delivery.ErrTargetChanged
	}
	// 单实例串行锁只覆盖这次只读观察。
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
	if err = e.checkActivation(ctx, before); err != nil {
		return err
	}
	client, err := sshkit.ConnectTarget(ctx, h.Connection(), 12*time.Second)
	if err != nil {
		return errors.New("观察期间无法连接目标主机")
	}
	defer client.Close()
	// 无参数，返回当前目录指向或权限错误。
	verify := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		d, err := e.Store.GetDeployment(before.ID)
		if err != nil || d == nil || d.ID != before.ID || d.ProjectID != before.ProjectID || d.HostID != before.HostID {
			return delivery.ErrTargetChanged
		}
		currentProject, err := e.Store.GetProject(before.ProjectID)
		if err != nil || currentProject == nil || currentProject.ID != before.ProjectID {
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
