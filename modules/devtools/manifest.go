package devtools

import (
	"github.com/tp-life/workbench/module"

	githubcontract "dashbord/modules/github/contract"
)

// devtoolsCapabilitySpecs is the single source of truth for devtools' backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var devtoolsCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "devtools.collections.v1",
		Title:           "查询接口调试集合与请求定义目录",
		Description:     "读取已保存的 HTTP/SSE/WebSocket 调试集合与请求元数据（严格脱敏剔除 Auth Secret 与密文环境变量）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取接口调试集合与请求结构（不含密钥）",
	},
}

// Manifest implements module.Describer.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "开发",
		Description:     "HTTP / SSE / WebSocket 接口调试工作台，支持集合、环境变量、Postman/OpenAPI 导入与多端加密同步",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		Capabilities:    devtoolsCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: githubcontract.RestoreLegacySettingsV1.ID, Optional: true, Degradation: "恢复早期混合备份快照时跳过旧版 GitHub 设置迁回"},
		},
		Emits: []module.EventSpec{
			{Type: TypeDevtoolsChanged, Title: "接口调试数据变更", Description: "集合、目录、请求、环境或变量变更时发出的实时刷新通知"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "请求勾选走代理时无法解析宿主代理地址，改为直连"},
			{Kind: "capability", Name: capPrivateNet, Optional: true, Degradation: "禁止向本机回环及内网私有地址发起 HTTP/WS 调试请求以防 SSRF"},
		},
	}
}
