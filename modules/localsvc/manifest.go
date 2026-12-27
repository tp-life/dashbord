package localsvc

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/localsvc/contract"
	projectscontract "dashbord/modules/projects/contract"
)

// localsvcCapabilitySpecs is the single source of truth for localsvc's backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var localsvcCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:          contract.RefStatusV1.ID,
		Title:       "查询本机服务状态",
		Description: "按类型 / 作用域 / 名称查询服务状态（不必在本机服务列表中）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.ControlRefV1.ID,
		Title:       "启停本机服务",
		Description: "按类型 / 作用域 / 名称启动、停止或重启服务（调用方只能控制自己管理的服务）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.RegisterV1.ID,
		Title:       "登记本机服务",
		Description: "将服务加入本机服务列表（同类型 / 作用域 / 名称已存在时不重复登记）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.UnregisterV1.ID,
		Title:       "移除本机服务登记",
		Description: "从本机服务列表移除指定类型 / 作用域 / 名称的服务",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
}

// Manifest implements module.Describer.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "本机服务",
		Description:     "本机服务与进程管理",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    localsvcCapabilitySpecs,
		Emits: []module.EventSpec{
			{Type: TypeServiceState, Title: "本机服务状态变化", Description: "托管的本机服务在两次巡检采样之间状态切换时发出（运行/停止/失败等）"},
		},
		Subscribes: []string{projectscontract.EventDeleted},
		RequiresHost: []module.HostRequirement{
			{Kind: "capability", Name: "exec", Optional: false, Degradation: "服务器模式或禁用本机命令执行时无法启动、探测或控制本机服务与进程"},
		},
	}
}
