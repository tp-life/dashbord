package warnings

import (
	"github.com/tp-life/workbench/module"

	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/warnings/contract"
)

// warningsCapabilitySpecs is the single source of truth for warnings' backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var warningsCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              contract.GetSummaryV1.ID,
		Title:           "读取自我警示卡片摘要",
		Description:     "供笔记发布与跨模块引用渲染指定警示条目的文本、级别与状态",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取自我警示条目摘要",
	},
	{
		ID:          contract.DetachNoteV1.ID,
		Title:       "解绑已永久清理的关联笔记",
		Description: "当笔记在本机彻底销毁或同步清除时自动解除自我警示的关联引用",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "自我警示",
		Description:     "首页常驻警示、再犯追踪与场景提醒",
		Version:         "1.0.0",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    warningsCapabilitySpecs,
		Subscribes:      []string{notescontract.EventPurged, notescontract.EventRefsChanged},
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.MetaV1.ID, Optional: true, Degradation: "笔记关闭时保留来自笔记的警示关联状态，不自动判定源笔记已删"},
		},
	}
}
