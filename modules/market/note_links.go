package market

import (
	"context"

	"github.com/tp-life/workbench/broker"

	notescontract "dashbord/modules/notes/contract"
)

// Linked notes (行情 › 关联笔记) live in market_note_links; their titles, excerpts and existence
// come from notes.meta.v1. With notes off the store's own fallbacks answer (IDs and raw counts).

// installNoteLookups wires the store's linked-note reads to notes.meta.v1 unless the host set them.
func (m *Module) installNoteLookups(b *broker.Broker) {
	if b == nil {
		return
	}
	h := m.st.hooks
	meta := func(ids []string, includeTrashed bool) ([]notescontract.Note, error) {
		res, err := notescontract.MetaV1.Invoke(context.Background(), b, m.ID(), notescontract.MetaReq{IDs: ids, IncludeTrashed: includeTrashed})
		return res.Notes, err
	}
	if h.ListLinkedNotes == nil {
		h.ListLinkedNotes = func(ref string) (any, error) {
			links, err := m.st.linkedNoteIDs(ref)
			if err != nil {
				return nil, err
			}
			notes, err := meta(links, false)
			if broker.IsUnavailable(err) {
				return []notescontract.Note{}, nil // notes switched off: nothing to show
			}
			if err != nil {
				return nil, err
			}
			return notes, nil
		}
	}
	if h.NoteCounts == nil {
		h.NoteCounts = func() (map[string]int, error) {
			links, err := m.st.allNoteLinks()
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(links))
			for _, l := range links {
				ids = append(ids, l.noteID)
			}
			notes, err := meta(ids, true)
			if err != nil {
				return m.st.rawNoteCounts()
			}
			exists := make(map[string]bool, len(notes))
			for _, n := range notes {
				exists[n.ID] = true
			}
			out := map[string]int{}
			for _, l := range links {
				if exists[l.noteID] {
					out[l.ref]++
				}
			}
			return out, nil
		}
	}
	if h.NoteExists == nil {
		h.NoteExists = func(id string) bool {
			notes, err := meta([]string{id}, true)
			return err == nil && len(notes) > 0
		}
	}
	m.st.hooks = h
}

type noteLink struct{ ref, noteID string }

func (s *Store) linkedNoteIDs(ref string) ([]string, error) {
	rows, err := s.wb.DB().Query(`SELECT note_id FROM market_note_links WHERE ref=?`, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func (s *Store) allNoteLinks() ([]noteLink, error) {
	rows, err := s.wb.DB().Query(`SELECT ref, note_id FROM market_note_links`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []noteLink
	for rows.Next() {
		var l noteLink
		if rows.Scan(&l.ref, &l.noteID) == nil {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}
