package warnings

import (
	"context"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/eventx"
)

const (
	capNotesMetaV1        = "notes.meta.v1"
	eventNotesPurged      = "notes.purged"
	eventNotesRefsChanged = "notes.refs_changed"
)

type notePurgedEvent struct {
	NoteID   string `json:"note_id"`
	FromSync bool   `json:"from_sync,omitempty"`
}

type noteRefsChangedEvent struct {
	NoteID   string              `json:"note_id"`
	Refs     map[string][]string `json:"refs,omitempty"`
	FromSync bool                `json:"from_sync,omitempty"`
}

type noteMetaReq struct {
	IDs []string `json:"ids"`
}

type noteMetaRes struct {
	Notes []struct {
		ID string `json:"id"`
	} `json:"notes"`
}

var capNotesMeta = broker.Cap[noteMetaReq, noteMetaRes](capNotesMetaV1)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: warnings publishes its capabilities and, when a source note
// is permanently deleted (notes.purged), turns the warnings quoting it into manual ones.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.RegisterCapabilities(h.Broker())
	if bus := h.Bus(); bus != nil {
		bus.Subscribe(eventNotesPurged, m.ID(), m.onNotePurged)
		// Local edits re-index the note's embedded warnings (sync applies keep the index as it is).
		eventx.Subscribe(bus, eventNotesRefsChanged, m.ID(), func(_ context.Context, p noteRefsChangedEvent) (string, error) {
			if !p.FromSync {
				m.st.SetWarningNoteRefs(p.NoteID, p.Refs["warning"])
			}
			return "", nil
		})
	}
	if b := h.Broker(); b != nil && m.st.NoteExists == nil {
		// A source note counts as gone only when notes says so; unknown (notes off) keeps it.
		m.st.NoteExists = func(noteID string) bool {
			res, err := capNotesMeta.Invoke(context.Background(), b, m.ID(), noteMetaReq{IDs: []string{noteID}})
			return err != nil || len(res.Notes) > 0
		}
	}
	return nil
}

// onNotePurged handles notes.purged. A purge applied from a remote tombstone records no
// sync change (the other device detaches its own copy), so sync stays loop-free.
func (m *Module) onNotePurged(_ context.Context, ev events.Event) (string, error) {
	p, err := eventx.Payload[notePurgedEvent](ev)
	if err != nil {
		return "", err
	}
	if p.NoteID == "" {
		return "", nil
	}
	m.DetachNote(p.NoteID, !p.FromSync)
	return "detached " + p.NoteID, nil
}
