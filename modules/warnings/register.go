package warnings

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/eventx"
	notescontract "dashbord/modules/notes/contract"
)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: warnings publishes its capabilities and, when a source note
// is permanently deleted (notes.purged), turns the warnings quoting it into manual ones.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.RegisterCapabilities(h.Broker())
	if bus := h.Bus(); bus != nil {
		bus.Subscribe(notescontract.EventPurged, m.ID(), m.onNotePurged)
		// Local edits re-index the note's embedded warnings (sync applies keep the index as it is).
		eventx.Subscribe(bus, notescontract.EventRefsChanged, m.ID(), func(_ context.Context, p notescontract.RefsChangedEvent) (string, error) {
			if !p.FromSync {
				m.st.SetWarningNoteRefs(p.NoteID, p.Refs["warning"])
			}
			return "", nil
		})
	}
	if b := h.Broker(); b != nil && m.st.NoteExists == nil {
		// A source note counts as gone only when notes says so; unknown (notes off) keeps it.
		m.st.NoteExists = func(noteID string) bool {
			res, err := notescontract.MetaV1.Invoke(context.Background(), b, m.ID(), notescontract.MetaReq{IDs: []string{noteID}})
			return err != nil || len(res.Notes) > 0
		}
	}
	return nil
}

// onNotePurged handles notescontract.EventPurged. A purge applied from a remote tombstone records no
// sync change (the other device detaches its own copy), so sync stays loop-free.
func (m *Module) onNotePurged(_ context.Context, ev events.Event) (string, error) {
	p, ok := ev.Payload.(notescontract.PurgedEvent)
	if !ok {
		raw, err := json.Marshal(ev.Payload)
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", err
		}
	}
	if p.NoteID == "" {
		return "", nil
	}
	m.DetachNote(p.NoteID, !p.FromSync)
	return "detached " + p.NoteID, nil
}
