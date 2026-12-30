// 本机服务的宿主声明集中维护每个操作需要的授权和执行环境。
package localsvc

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/localsvc/contract"
)

// localsvcCapabilitySpecs 由注册入口和宿主清单共用，避免漏掉进程控制的执行权限。
var localsvcCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              sudoInputV1,
		Title:           "提供本机提权认证输入",
		Description:     "仅向授权的内置执行器填写当前命令的一次性认证输入，不返回密码或执行命令",
		Effect:          "privileged",
		Visibility:      "compiled_only",
		RequiredHostCap: "local.services",
	},
	{ID: referenceLookupV1, Title: "查询本机服务关联", Description: "仅按指定标识向内置反向引用索引返回本机服务的可见名称和关联标识", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取本机服务关联摘要"},
	{
		ID:          projectImpactV1,
		Title:       "核对项目关联的本机服务",
		Description: "仅向内置项目模块提供服务数量、最近采样和重建统计，不读取命令或凭据",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          workflowProcessV1,
		Title:       "托管项目工作流服务",
		Description: "仅为内置项目工作流核对已登记的关联进程、等待就绪和释放本次启动的实例",
		Effect:      "privileged", Visibility: "compiled_only", RequiredHostCap: "local.services",
	},
	{
		ID:              deploymentProcessV1,
		Title:           "托管本机部署进程",
		Description:     "仅供内置部署模块登记、启停、巡检、读取日志和移除本机进程",
		Effect:          "privileged",
		Visibility:      "compiled_only",
		RequiredHostCap: "local.services",
	},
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

// Manifest 无参数，返回模块能力、事件和宿主要求，无执行错误。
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
		Consumes: []module.ConsumedCapability{
			{ID: projectBindingV1, Optional: true, Degradation: "暂停新增和更换项目关联，保留本机服务管理、原关联和解绑"},
		},
		Subscribes: []string{projectDeletedEvent},
		RequiresHost: []module.HostRequirement{
			{Kind: "capability", Name: "exec", Optional: false, Degradation: "服务器模式或禁用本机命令执行时无法启动、探测或控制本机服务与进程"},
		},
	}
}
