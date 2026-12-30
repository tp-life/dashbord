// 部署模块注册时恢复本机待办，然后提供主机和部署能力。
package deploy

import (
	"log"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/deploy/monitor"
)

var _ host.Registrar = (*Server)(nil)

// Register 用 h（host.Context，宿主上下文）注册部署事件发布端和能力，返回数据准备错误。
// 项目删除通知不代表用户授权处置实例和产物，旧事件重放也不触发任何部署写入。
func (s *Server) Register(h host.Context) error {
	// 初始化失败时保留原始数据并停止注册，避免巡检、同步和发布读取尚未完成修复的配置。
	if err := s.Store.PrepareDeploymentData(); err != nil {
		return err
	}
	// 内核已按版本完成模块迁移，此时尚未启动同步或巡检。登记失败只阻止相关数据通道，
	// 保留管理和手工核对入口；日志不记录机器标识、凭据、数据库路径或原始错误。
	if err := s.Store.RecoverPendingChanges(); err != nil {
		log.Print("机器删除或部署变更仍待同步登记，请检查数据库后重启补登")
	}
	if bus := h.Bus(); bus != nil {
		s.SetEvents(bus)
		// 独立装配的存储也需要发布主机删除事件，已有发布端不重复覆盖。
		if p, ok := s.Store.(interface {
			HasPublisher() bool
			SetPublisher(func(events.Event))
		}); ok && !p.HasPublisher() {
			p.SetPublisher(bus.Publish)
		}
	}
	// 在启动任何巡检任务前完成实例级装配。独立宿主仍可直接注入自己的控制器。
	if s.Deployer != nil && s.Deployer.ProcessCtrl == nil {
		s.Deployer.ProcessCtrl = monitor.NewProcessController(h.Broker(), s.Store)
	}
	s.RegisterCapabilities(h.Broker())
	return nil
}
