package github

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/github/contract"
)

// githubCapabilitySpecs is the single source of truth for github's backend capabilities.
// RegisterCapabilities and provideLegacyRestore bind handlers via Manifest().MustCapability(...)
// so each capability is declared once and reported identically by GET /api/modules and Broker.
var githubCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "github.inbox_summary.v1",
		Title:           "读取 GitHub 动态收件箱快照",
		Description:     "返回已缓存的未读通知、待 Review PR、关注仓库 Issue 与新版本发布动态（绝不暴露 GitHub Token）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取 GitHub 通知、PR 与版本动态摘要",
	},
	{
		ID:              "github.stars_search.v1",
		Title:           "检索 GitHub Star 仓库与个人标签备注",
		Description:     "按关键词、编程语言、自定义标签或关注更新状态筛选已缓存的 Star 仓库与个人批注",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "检索 GitHub Star 列表及自定义标签备注",
	},
	{
		ID:          contract.RestoreLegacySettingsV1.ID,
		Title:       "恢复旧版开发快照中的 GitHub 设置",
		Description: "GitHub 成为独立同步模块之前，其设置随「开发」快照保存；恢复这类快照时由开发模块转交（仅限编译期模块）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "GitHub",
		Description:     "Star 管理与 GitHub 动态",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    githubCapabilitySpecs,
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 Release 更新说明 AI 摘要功能"},
		},
	}
}
