package deploy

import (
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/deploy/monitor"
)

var _ host.Registrar = (*Server)(nil)

// Register 用 h（host.Context，宿主上下文）注册部署事件发布端和能力，返回 nil。
// 项目删除通知不代表用户授权处置实例和产物，旧事件重放也不触发任何部署写入。
func (s *Server) Register(h host.Context) error {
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
