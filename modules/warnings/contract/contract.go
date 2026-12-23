// Package contract is warnings' (自我警示) public capability contract: IDs and request/response
// shapes only.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the provider module's ID.
const ModuleID = "warnings"

// GetSummaryV1 returns a warning card's text, level and status for rendering in other modules
// (published notes).
var GetSummaryV1 = broker.Cap[GetSummaryReq, Summary]("warnings.get_summary.v1")

// GetSummaryReq names a warning.
type GetSummaryReq struct {
	ID string `json:"id"`
}

// Summary is a warning's render summary; Found is false for unknown IDs.
type Summary struct {
	Text   string `json:"text"`
	Level  string `json:"level"`
	Status string `json:"status"`
	Found  bool   `json:"found"`
}

// DetachNoteV1 unlinks a permanently purged note from every warning (compiled_only).
var DetachNoteV1 = broker.Cap[DetachNoteReq, DetachNoteRes]("warnings.detach_note.v1")

// DetachNoteReq names the purged note; EmitSync records the change for sync.
type DetachNoteReq struct {
	NoteID   string `json:"note_id"`
	EmitSync bool   `json:"emit_sync"`
}

// DetachNoteRes always reports OK.
type DetachNoteRes struct {
	OK bool `json:"ok"`
}
