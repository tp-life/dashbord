// 源码阅读记录模块的能力、事件和宿主依赖声明。
package codelab

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/codelab/contract"
)

// codelabCapabilitySpecs is the single source of truth for codelab's backend capabilities.
// RegisterCapabilities and provideContracts bind handlers via Manifest().MustCapability(...)
// so each capability is declared once and reported identically by GET /api/modules and Broker.
var codelabCapabilitySpecs = []module.CapabilitySpec{
	{ID: tutorExcerptID, Title: "按次读取本人克隆的源码选段", Description: "限内置学习模块按本人指定的起始行读取至多五百字脱敏内容并复核版本", Effect: "read", Visibility: "compiled_only", PermissionLabel: "本次讲解所选本人克隆的源码"},
	{ID: traceID, Title: "核对源码调用路径", Description: "内置学习模块按提交核对本人选定的函数位置、静态关系和版本变化，不返回源码", Effect: "read", Visibility: "compiled_only", PermissionLabel: "核对已选源码位置与调用关系"},
	{
		ID:              "codelab.repos.v1",
		Title:           "查询源码导读仓库与路线进度",
		Description:     "读取正在研读的开源仓库列表、导读路线数量及步骤完成进度（外部插件调用自动隐藏本机绝对路径）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取源码导读仓库与阅读进度摘要",
	},
	{
		ID:              contract.ActivityV1.ID,
		Title:           "源码导读步骤完成时间",
		Description:     "返回已完成导读步骤的时间戳，供学习模块把读源码的日子计入打卡与热力图",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取源码导读步骤的完成时间",
	},
}

// Manifest 无参数，返回模块的静态清单，无外部调用或错误返回。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "源码阅读",
		Description:     "开源项目源码导读、AI 架构分析、导读路线与伴读问答",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Icon:            "Code2",
		Group:           "learning",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    codelabCapabilitySpecs,
		Emits: []module.EventSpec{
			{Type: TypeCodelabChanged, Title: "源码阅读记录变更", Description: "本机编辑或同步更新源码阅读记录后通知订阅方刷新"},
		},
		Consumes: []module.ConsumedCapability{
			{ID: capNotesCreateV1, Optional: true, Degradation: "禁用将源码导读笔记与 AI 伴读总结一键保存为笔记"},
			{ID: projectCheckoutsV1, Optional: true, Degradation: "禁用从项目模块直接导入本地仓库目录"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 仓库架构分析、导读路线生成、伴读问答与测验生成"},
			{Kind: "capability", Name: capFileBrowser, Optional: true, Degradation: "服务端无本机文件访问权限时禁用本地路径导入"},
		},
	}
}
