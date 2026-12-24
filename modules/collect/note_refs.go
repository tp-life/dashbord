package collect

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/hostkit/eventx"
	notescontract "dashbord/modules/notes/contract"
)

// Collect items are linked to notes (收藏转笔记, data-collect embeds, file URLs inside notes)
// without foreign keys. Notes publishes notes.purged / notes.refs_changed and answers
// notes.meta.v1 / notes.scan_content.v1; collect keeps its own link tables in step.

// subscribeNotes installs the notes.purged / notes.refs_changed handlers.
func (m *Module) subscribeNotes(bus *events.Bus) {
	eventx.Subscribe(bus, notescontract.EventPurged, m.ID(), func(_ context.Context, p notescontract.PurgedEvent) (string, error) {
		if p.NoteID == "" {
			return "", nil
		}
		if p.FromSync {
			m.st.DropCollectNoteEmbeds(p.NoteID)
		} else {
			m.st.DetachCollectNote([]string{p.NoteID})
		}
		return "", nil
	})
	eventx.Subscribe(bus, notescontract.EventRefsChanged, m.ID(), func(_ context.Context, p notescontract.RefsChangedEvent) (string, error) {
		m.st.SetCollectNoteEmbeds(p.NoteID, p.Refs["collect"])
		return "", nil
	})
}

// errNotesUnknown marks a notes read that could not be answered (notes switched off).
var errNotesUnknown = errors.New("collect: notes unavailable")

// installNoteLookups points the store's note reads at the notes capabilities (unless the host set
// its own). Without a notes module at all there is nothing to read: the lookups answer empty.
func (m *Module) installNoteLookups(b *broker.Broker) {
	if b == nil {
		return
	}
	noNotes := func(id string) bool {
		_, _, _, ok := b.LookupCapability(id)
		return !ok
	}
	if m.st.NoteTitleLookup == nil {
		m.st.NoteTitleLookup = func(ids []string) map[string]string {
			out := map[string]string{}
			res, err := notescontract.MetaV1.Invoke(context.Background(), b, m.ID(), notescontract.MetaReq{IDs: ids})
			if err != nil {
				return out
			}
			for _, n := range res.Notes {
				out[n.ID] = n.Title
			}
			return out
		}
	}
	scan := func(marker string, includeTrashed bool) ([]notescontract.NoteBody, error) {
		res, err := notescontract.ScanContentV1.Invoke(context.Background(), b, m.ID(), notescontract.ScanContentReq{Contains: marker, IncludeTrashed: includeTrashed})
		if err != nil {
			if broker.IsUnavailable(err) && noNotes(notescontract.ScanContentV1.ID) {
				return nil, nil
			}
			return nil, errors.Join(errNotesUnknown, err)
		}
		return res.Notes, nil
	}
	if m.st.NoteBlobRefs == nil {
		m.st.NoteBlobRefs = func() ([]string, error) {
			notes, err := scan("/api/collect/blobs/", true)
			if err != nil {
				return nil, err
			}
			var out []string
			for _, n := range notes {
				for _, mm := range CollectBlobURLRe.FindAllStringSubmatch(n.Content, -1) {
					out = append(out, mm[1])
				}
			}
			return out, nil
		}
	}
	if m.st.NoteEmbedDocs == nil {
		m.st.NoteEmbedDocs = func() ([]NoteEmbedDoc, error) {
			notes, err := scan("data-collect=", false)
			if err != nil {
				return nil, err
			}
			out := make([]NoteEmbedDoc, 0, len(notes))
			for _, n := range notes {
				out = append(out, NoteEmbedDoc{ID: n.ID, Content: n.Content})
			}
			return out, nil
		}
	}
}
