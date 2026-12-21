package warnings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// WarningSummaryResult is the `warnings.get_summary.v1` response.
type WarningSummaryResult struct {
	Text   string `json:"text"`
	Level  string `json:"level"`
	Status string `json:"status"`
	Found  bool   `json:"found"`
}

// WarningDetachRequest is the `warnings.detach_note.v1` request.
type WarningDetachRequest struct {
	NoteID   string `json:"note_id"`
	EmitSync bool   `json:"emit_sync"`
}

// RegisterCapabilities exposes warnings' summary lookup (`warnings.get_summary.v1`) and note-detachment
// (`warnings.detach_note.v1`) on Broker so notes never holds a direct *warnings.Module pointer.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
		"warnings",
		module.CapabilitySpec{
			ID:              "warnings.get_summary.v1",
			Title:           "读取自我警示卡片摘要",
			Description:     "供笔记发布与跨模块引用渲染指定警示条目的文本、级别与状态",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取自我警示条目摘要",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			text, level, status, ok := m.GetSummaryForRender(strings.TrimSpace(req.ID))
			return WarningSummaryResult{Text: text, Level: level, Status: status, Found: ok}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			id, _ := arg.(string)
			text, level, status, ok := m.GetSummaryForRender(strings.TrimSpace(id))
			return WarningSummaryResult{Text: text, Level: level, Status: status, Found: ok}, nil
		},
	)

	_ = b.ProvideWithLocal(
		"warnings",
		module.CapabilitySpec{
			ID:          "warnings.detach_note.v1",
			Title:       "解绑已永久清理的关联笔记",
			Description: "当笔记在本机彻底销毁或同步清除时自动解除自我警示的关联引用",
			Effect:      "write",
			Visibility:  "compiled_only",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req WarningDetachRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			m.DetachNote(req.NoteID, req.EmitSync)
			return map[string]any{"ok": true}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(WarningDetachRequest)
			if !ok {
				return nil, errors.New("invalid WarningDetachRequest")
			}
			m.DetachNote(req.NoteID, req.EmitSync)
			return true, nil
		},
	)
}
