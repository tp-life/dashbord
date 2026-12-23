package warnings

import (
	"context"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/warnings/contract"
)

// RegisterCapabilities exposes warnings' summary lookup (`warnings.get_summary.v1`) and note-detachment
// (`warnings.detach_note.v1`) on Broker so notes never holds a direct *warnings.Module pointer.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = contract.GetSummaryV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "读取自我警示卡片摘要",
		Description:     "供笔记发布与跨模块引用渲染指定警示条目的文本、级别与状态",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取自我警示条目摘要",
	}, func(_ context.Context, _ broker.Caller, req contract.GetSummaryReq) (contract.Summary, error) {
		text, level, status, ok := m.GetSummaryForRender(strings.TrimSpace(req.ID))
		return contract.Summary{Text: text, Level: level, Status: status, Found: ok}, nil
	})

	_ = contract.DetachNoteV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "解绑已永久清理的关联笔记",
		Description: "当笔记在本机彻底销毁或同步清除时自动解除自我警示的关联引用",
		Effect:      "write",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.DetachNoteReq) (contract.DetachNoteRes, error) {
		m.DetachNote(req.NoteID, req.EmitSync)
		return contract.DetachNoteRes{OK: true}, nil
	})
}
