// 恢复与发布共享实例执行权，授权摘要仅描述本机设备要连接的目标。
package deployer

import (
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// ReserveRecovery 接收 id（实例标识），返回释放函数或实例忙错误。与直接发布、回滚和观察使用同一把实例锁。
func (e *Engine) ReserveRecovery(id string) (func(), error) { return e.lockDeployment(id) }

// BindRecoveryTarget 接收 d（实例）、p（项目投影）、h（主机），返回当前授权摘要或目标失效错误。
// 机器巡检每轮刷新更新时间，复制连接链再去掉该时间，仍然绑定实际地址、账号、指纹及实例配置版本。
func BindRecoveryTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host) (TargetBinding, error) {
	if h == nil || p == nil || !p.AutomationAllowed {
		return TargetBinding{}, delivery.ErrTargetChanged
	}
	route := *h
	route.UpdatedAt = time.Time{}
	route.JumpChain = nil
	for _, jump := range h.JumpChain {
		if jump == nil {
			return TargetBinding{}, delivery.ErrTargetChanged
		}
		node := *jump
		node.UpdatedAt = time.Time{}
		route.JumpChain = append(route.JumpChain, &node)
	}
	return BindTarget(d, p, &route)
}
