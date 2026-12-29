package market

import (
	"context"
	"time"

	"github.com/tp-life/workbench/broker"
)

const (
	capNotesCreateV1 = "notes.create.v1"
	capNotesAppendV1 = "notes.append.v1"
	capNotesSearchV1 = "notes.search.v1"
	capNotesMetaV1   = "notes.meta.v1"
)

type noteMetaItem struct {
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon"`
	Pinned    bool      `json:"pinned"`
	SortOrder int       `json:"sort_order"`
	Tags      []string  `json:"tags"`
	Locked    bool      `json:"locked"`
	Excerpt   string    `json:"excerpt,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type noteMetaReq struct {
	IDs            []string `json:"ids"`
	IncludeTrashed bool     `json:"include_trashed,omitempty"`
}

type noteMetaRes struct {
	Notes []noteMetaItem `json:"notes"`
}

type noteSearchReq struct {
	Query string `json:"query,omitempty"`
}

type noteSearchItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id,omitempty"`
	Locked    bool      `json:"locked"`
	Pinned    bool      `json:"pinned"`
	Tags      []string  `json:"tags,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type noteSearchRes struct {
	Notes []noteSearchItem `json:"notes"`
}

type noteCreateReq struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown,omitempty"`
}

type noteCreateRes struct {
	ID string `json:"id"`
}

type noteAppendReq struct {
	NoteID   string `json:"note_id"`
	Markdown string `json:"markdown,omitempty"`
}

type noteAppendRes struct {
	ID string `json:"id"`
}

var (
	capNotesCreate = broker.Cap[noteCreateReq, noteCreateRes](capNotesCreateV1)
	capNotesAppend = broker.Cap[noteAppendReq, noteAppendRes](capNotesAppendV1)
	capNotesSearch = broker.Cap[noteSearchReq, noteSearchRes](capNotesSearchV1)
	capNotesMeta   = broker.Cap[noteMetaReq, noteMetaRes](capNotesMetaV1)
)

// Linked notes (行情 › 关联笔记) live in market_note_links; their titles, excerpts and existence
// come from notes.meta.v1. With notes off the store's own fallbacks answer (IDs and raw counts).

// installNoteLookups wires the store's linked-note reads to notes.meta.v1 unless the host set them.
func (m *Module) installNoteLookups(b *broker.Broker) {
	if b == nil {
		return
	}
	h := m.st.hooks
	meta := func(ids []string, includeTrashed bool) ([]noteMetaItem, error) {
		res, err := capNotesMeta.Invoke(context.Background(), b, m.ID(), noteMetaReq{IDs: ids, IncludeTrashed: includeTrashed})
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
				return []noteMetaItem{}, nil // notes switched off: nothing to show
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
