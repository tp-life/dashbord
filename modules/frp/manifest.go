// 穿透模块声明宿主服务以及各项可选能力的缺席行为。
package frp

import (
	"github.com/tp-life/workbench/module"
)

// Manifest 无参数，返回穿透的能力及依赖声明，不进行运行时调用，无错误。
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
		Capabilities: []module.CapabilitySpec{
			{ID: hostProbeV1, Title: "只读巡检穿透组件", Description: "在已授权的远端连接上采集服务端与客户端状态", Effect: "read", Visibility: "compiled_only"},
			{ID: hostComponentV1, Title: "管理穿透组件", Description: "为主机面板提供组件信息，按确认结果启停或卸载并清理穿透记录", Effect: "write", Visibility: "compiled_only"},
		},
		Consumes: []module.ConsumedCapability{
			{ID: sudoInputV1, Optional: true, Degradation: "未安装本机服务时仅可免密读取受保护配置，拒绝授权时停止提权读取"},
			{ID: hostTargetV1, Optional: true, Degradation: "无法预检远端目标或 DNS 配置"},
			{ID: hostJobV1, Optional: true, Degradation: "无法提交远端安装任务"},
			{ID: capDeployHostDialV1, Optional: true, Degradation: "无法通过 SSH 管理远端穿透实例"},
			{ID: ensureCaddyV1, Optional: true, Degradation: "无法自动在远端机器安装或配置 Caddy HTTPS 反向代理"},
			{ID: upsertWildcardDNSV1, Optional: true, Degradation: "无法自动写入 Cloudflare 泛解析 DNS 记录"},
			{ID: unitStatusV1.ID, Optional: true, Degradation: "无法查询本机托管 frpc 服务的运行状态"},
			{ID: unitControlV1.ID, Optional: true, Degradation: "无法通过本机服务启停或重启本机 frpc 进程"},
			{ID: unitRegisterV1.ID, Optional: true, Degradation: "本机 frpc 不会自动登记到本机服务列表"},
			{ID: unitUnregisterV1.ID, Optional: true, Degradation: "卸载本机 frpc 时无法自动从本机服务列表移除"},
			{ID: hostLookupV1.ID, Optional: true, Degradation: "FRP 节点不显示关联部署机器的名称"},
		},
		Emits: []module.EventSpec{
			{Type: TypeFrpChanged, Title: "FRP 配置变更", Description: "FRP 服务端、客户端或隧道配置变更时发出的实时刷新通知"},
		},
		Subscribes: []string{hostDeletedEvent},
		RequiresHost: []module.HostRequirement{
			{Kind: "capability", Name: capLocalFrpc, Optional: true, Degradation: "服务器模式禁用本机 frpc 进程，仅支持管理远端机器上的 frps/frpc"},
		},
	}
}
