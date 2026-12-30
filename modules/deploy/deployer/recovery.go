// 恢复与发布共享实例执行权，授权摘要仅描述本机设备要连接的目标。
package deployer

import (
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// ReserveRecovery 接收 id（实例标识），返回释放函数或实例忙错误。与直接发布、回滚和观察使用同一把实例锁。
func (e *Engine) ReserveRecovery(id string) (func(), error) { return e.lockDeployment(id) }

// BindRecoveryTarget 接收 d（实例）、p（项目投影）、h（主机），返回当前授权摘要或目标失效错误。
// 与交付共用连接摘要，仅绑定实际配置和内存凭据。机器巡检刷新时间不撤权，连接凭据轮换必须重新授权。
func BindRecoveryTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host) (TargetBinding, error) {
	if h == nil || h.KeyFileMissing || p == nil || !p.AutomationAllowed {
		return TargetBinding{}, delivery.ErrTargetChanged
	}
	for _, jump := range h.JumpChain {
		if jump == nil || jump.KeyFileMissing {
			return TargetBinding{}, delivery.ErrTargetChanged
		}
	}
	return bindTarget(d, p, h, true)
}
