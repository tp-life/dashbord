// 部署对外能力和可选依赖都由宿主清单描述，缺席时按各自的降级说明处理。
package deploy

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/contract"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"

	"dashbord/modules/hostkit/model"
)

// deployCapabilitySpecs 同时用于能力注册和宿主清单，保持运行时授权与展示信息一致。
var deployCapabilitySpecs = []module.CapabilitySpec{
	{ID: searchTargetsV1, Title: "检索主机与部署实例", Description: "仅向内置全局检索返回导航摘要，助手查询不按主机地址匹配或返回地址", Effect: "read", Visibility: "compiled_only", PermissionLabel: "检索部署导航摘要"},
	{ID: referenceLookupV1, Title: "查询部署实例关联", Description: "仅按指定标识向内置反向引用索引返回部署实例的可见名称和关联标识", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取部署实例关联摘要"},
	{ID: projectImpactV1, Title: "项目关联实例摘要", Description: "项目回收前核对实例、运行状态和部署任务数量，不公开主机或凭据", Effect: "read", Visibility: "compiled_only"},
	{ID: connectorTargetV1, Title: "查询连接器执行目标", Description: "仅供内置连接器管理器核对远端目标与会话版本", Effect: "read", Visibility: "compiled_only"},
	// 远程访问只解析远端身份，不执行宿主机命令。与远端拨号一样，服务器模式仍由模块开关与原生调用者身份授权。
	{ID: sshTargetV1, Title: "解析远程访问目标", Description: "仅为内置远程访问解析临时 SSH 拨号参数，不开放 JSON 调用", Effect: "read", Visibility: "compiled_only"},
	{ID: hostLinksV1, Title: "组网节点关联", Description: "仅向组网连接器提供主机标识、名称与地址", Effect: "read", Visibility: "compiled_only"},
	{ID: hostTargetV1, Title: "预检远端主机", Description: "向内置穿透模块提供主机摘要或校验 DNS 配置，不传输账号凭据", Effect: "read", Visibility: "compiled_only"},
	{ID: hostJobV1, Title: "提交远端主机任务", Description: "在现有初始化队列中运行授权模块的远端安装任务", Effect: "write", Visibility: "compiled_only"},
	{
		ID:          ensureCaddyV1,
		Title:       "远端主机自动检测与安装 Caddy",
		Description: "通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块）",
		Effect:      "privileged",
		Visibility:  "compiled_only",
	},
	{
		ID:          upsertWildcardDNSV1,
		Title:       "自动配置 Cloudflare 泛解析记录",
		Description: "为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
	{
		ID:          detectProjectV1,
		Title:       "推断本地目录或单文件构建与部署配置",
		Description: "分析本地仓库或构建产物目录的服务类型、框架、默认构建命令与产物映射（仅限编译期项目模块调用）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.HostLookupV1.ID,
		Title:       "按 ID 读取机器名称",
		Description: "把部署机器 ID 解析为显示名称（笔记发布到远端主机时展示目标）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          capDeployHostDialV1,
		Title:       "建立到部署机器的 SSH 会话",
		Description: "按机器 ID 打开托管 SSH 连接（凭据不出部署模块；仅限编译期受信任模块，调用方负责关闭）",
		Effect:      "write", // not "privileged": publishing notes to a host is allowed in server mode
		Visibility:  "compiled_only",
	},
}

// Manifest 无参数，返回部署模块的 module.Manifest，无运行时错误。项目删除不属于部署操作。
func (s *Server) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              s.ID(),
		Title:           "部署",
		Description:     "部署实例、机器与巡检（在「项目」模块中）",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      s.HomeBlocks(),
		Capabilities:    deployCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: records.SudoInputV1, Optional: true, Degradation: "未安装本机服务时只使用系统免密模式，停用或拒绝授权时停止本机提权操作"},
			{ID: frpProbeV1, Optional: true, Degradation: "保留上次成功采集的穿透组件状态"},
			{ID: frpComponentV1, Optional: true, Degradation: "保留主机巡检结果，禁用穿透组件操作"},
			{ID: monitor.DeploymentProcessV1, Optional: true, Degradation: "本机进程无法托管、巡检和清理，远端实例不受影响"},
			{ID: "projects.deployment_ci.v1", Optional: true, Degradation: "指定 CI 运行的预检中止，保留独立的人工核对流程"},
			{ID: "projects.deployment.v1", Optional: true, Degradation: "保留主机和历史实例，停止需要项目配置的构建与发布"},
		},
		Emits: []module.EventSpec{
			{Type: contract.EventHostDeleted, Title: "机器已删除", Description: "本机删除部署机器后发出（payload: host_id），frp 等据此清理该机器的记录"},
			{Type: model.TypeNodeDeployed, Title: "代理节点部署完成", Description: "在远端机器完成代理节点安装后发出，供宿主代理模块自动导入节点"},
			{Type: model.TypeHeadscaleInstalled, Title: "Headscale 安装完成", Description: "在远端机器完成 Headscale 控制面部署后发出，供组网模块记录接入地址"},
		},
	}
}
