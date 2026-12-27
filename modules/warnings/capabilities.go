package warnings

import (
	"context"
	"strings"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/warnings/contract"
)

// RegisterCapabilities exposes warnings' summary lookup (`warnings.get_summary.v1`) and note-detachment
// (`warnings.detach_note.v1`) on Broker so notes never holds a direct *warnings.Module pointer.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	man := m.Manifest()

	_ = contract.GetSummaryV1.Provide(b, contract.ModuleID, man.MustCapability(contract.GetSummaryV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.GetSummaryReq) (contract.Summary, error) {
			text, level, status, ok := m.GetSummaryForRender(strings.TrimSpace(req.ID))
			return contract.Summary{Text: text, Level: level, Status: status, Found: ok}, nil
		})

	_ = contract.DetachNoteV1.Provide(b, contract.ModuleID, man.MustCapability(contract.DetachNoteV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.DetachNoteReq) (contract.DetachNoteRes, error) {
			m.DetachNote(req.NoteID, req.EmitSync)
			return contract.DetachNoteRes{OK: true}, nil
		})
}
