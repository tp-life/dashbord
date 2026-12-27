package deploy

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/model"
	projectscontract "dashbord/modules/projects/contract"
)

// deployCapabilitySpecs is the single source of truth for deploy's backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var deployCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:          hostcaps.EnsureCaddyV1,
		Title:       "远端主机自动检测与安装 Caddy",
		Description: "通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块）",
		Effect:      "privileged",
		Visibility:  "compiled_only",
	},
	{
		ID:          hostcaps.UpsertWildcardDNSV1,
		Title:       "自动配置 Cloudflare 泛解析记录",
		Description: "为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
	{
		ID:          hostcaps.DetectProjectV1,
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
		ID:          hostcaps.HostDialV1,
		Title:       "建立到部署机器的 SSH 会话",
		Description: "按机器 ID 打开托管 SSH 连接（凭据不出部署模块；仅限编译期受信任模块，调用方负责关闭）",
		Effect:      "write", // not "privileged": publishing notes to a host is allowed in server mode
		Visibility:  "compiled_only",
	},
}

// Manifest implements module.Describer.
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
		Emits: []module.EventSpec{
			{Type: contract.EventHostDeleted, Title: "机器已删除", Description: "本机删除部署机器后发出（payload: host_id），frp 等据此清理该机器的记录"},
			{Type: model.TypeNodeDeployed, Title: "代理节点部署完成", Description: "在远端机器完成代理节点安装后发出，供宿主代理模块自动导入节点"},
			{Type: model.TypeHeadscaleInstalled, Title: "Headscale 安装完成", Description: "在远端机器完成 Headscale 控制面部署后发出，供组网模块记录接入地址"},
		},
		Subscribes: []string{projectscontract.EventDeleted},
	}
}
