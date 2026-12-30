// 部署模块向工作台贡献机器、脚本与快捷偏好的同步能力，部署实例的兼容分区由组合根另行装配。
package deploy

import "github.com/tp-life/workbench/syncer"

var _ syncer.Provider = (*Server)(nil)
var _ syncer.MetaProvider = (*Server)(nil)

// SyncAdapter 无参数，返回当前部署仓储提供的机器通道，无错误。
// 仅用于描述清单的空服务没有数据来源，不登记占位通道。工作台按适配器的 hosts 标识维护历史数据。
func (s *Server) SyncAdapter() syncer.Adapter {
	if s.Store == nil {
		return nil
	}
	return s.Store.HostsSyncAdapter()
}
