package collect

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/hostkit/eventx"
)

const (
	capNotesCreateV1      = "notes.create.v1"
	capNotesMetaV1        = "notes.meta.v1"
	capNotesScanContentV1 = "notes.scan_content.v1"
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

type noteCreateReq struct {
	ParentID string `json:"parent_id,omitempty"`
	Title    string `json:"title"`
	Markdown string `json:"markdown,omitempty"`
}

type noteCreateRes struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type noteMetaReq struct {
	IDs []string `json:"ids"`
}

type noteMetaRes struct {
	Notes []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"notes"`
}

type noteScanContentReq struct {
	Contains       string `json:"contains"`
	IncludeTrashed bool   `json:"include_trashed,omitempty"`
}

type noteScanBody struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type noteScanContentRes struct {
	Notes []noteScanBody `json:"notes"`
}

var (
	capNotesCreate      = broker.Cap[noteCreateReq, noteCreateRes](capNotesCreateV1)
	capNotesMeta        = broker.Cap[noteMetaReq, noteMetaRes](capNotesMetaV1)
	capNotesScanContent = broker.Cap[noteScanContentReq, noteScanContentRes](capNotesScanContentV1)
)

// Collect items are linked to notes (收藏转笔记, data-collect embeds, file URLs inside notes)
// without foreign keys. Notes publishes notes.purged / notes.refs_changed and answers
// notes.meta.v1 / notes.scan_content.v1; collect keeps its own link tables in step.

// subscribeNotes installs the notes.purged / notes.refs_changed handlers.
func (m *Module) subscribeNotes(bus *events.Bus) {
	eventx.Subscribe(bus, eventNotesPurged, m.ID(), func(_ context.Context, p notePurgedEvent) (string, error) {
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
	eventx.Subscribe(bus, eventNotesRefsChanged, m.ID(), func(_ context.Context, p noteRefsChangedEvent) (string, error) {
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
			res, err := capNotesMeta.Invoke(context.Background(), b, m.ID(), noteMetaReq{IDs: ids})
			if err != nil {
				return out
			}
			for _, n := range res.Notes {
				out[n.ID] = n.Title
			}
			return out
		}
	}
	scan := func(marker string, includeTrashed bool) ([]noteScanBody, error) {
		res, err := capNotesScanContent.Invoke(context.Background(), b, m.ID(), noteScanContentReq{Contains: marker, IncludeTrashed: includeTrashed})
		if err != nil {
			if broker.IsUnavailable(err) && noNotes(capNotesScanContentV1) {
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
