package frp

import (
	"github.com/tp-life/workbench/module"

	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	localcontract "dashbord/modules/localsvc/contract"
)

// Manifest implements module.Describer: routes + summary, UI is part of the 组网 module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "frp 内网穿透",
		Description:     "frp 服务端与客户端内网穿透管理、本机 frpc 托管与隧道配置",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Consumes: []module.ConsumedCapability{
			{ID: hostcaps.EnsureCaddyV1, Optional: true, Degradation: "无法自动在远端机器安装或配置 Caddy HTTPS 反向代理"},
			{ID: hostcaps.UpsertWildcardDNSV1, Optional: true, Degradation: "无法自动写入 Cloudflare 泛解析 DNS 记录"},
			{ID: localcontract.RefStatusV1.ID, Optional: true, Degradation: "无法查询本机托管 frpc 服务的运行状态"},
			{ID: localcontract.ControlRefV1.ID, Optional: true, Degradation: "无法通过本机服务启停或重启本机 frpc 进程"},
			{ID: localcontract.RegisterV1.ID, Optional: true, Degradation: "本机 frpc 不会自动登记到本机服务列表"},
			{ID: localcontract.UnregisterV1.ID, Optional: true, Degradation: "卸载本机 frpc 时无法自动从本机服务列表移除"},
			{ID: deploycontract.HostLookupV1.ID, Optional: true, Degradation: "FRP 节点不显示关联部署机器的名称"},
		},
		Emits: []module.EventSpec{
			{Type: TypeFrpChanged, Title: "FRP 配置变更", Description: "FRP 服务端、客户端或隧道配置变更时发出的实时刷新通知"},
		},
		Subscribes: []string{deploycontract.EventHostDeleted},
		RequiresHost: []module.HostRequirement{
			{Kind: "capability", Name: capLocalFrpc, Optional: true, Degradation: "服务器模式禁用本机 frpc 进程，仅支持管理远端机器上的 frps/frpc"},
		},
	}
}
