package notes

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Tags and manual page order.
//
// Multi-device sync (AGENTS.md 1.1-1): both live in the notes row and travel with the existing "notes"
// module; the adapter merges them separately from the text (syncer/adapters/notes_merge.go).

// NoteSortStep is the distance between neighbouring pages after renumbering.
const NoteSortStep = 1024

const (
	maxNoteTags = 20
	// noteSortStep is the gap left between siblings so a page can be dropped between two others
	// without renumbering (and re-syncing) all of them.
	noteSortStep = NoteSortStep
)

// NormalizeNoteTags trims, de-duplicates (ignoring case) and sorts tags. Commas and spaces cannot be
// part of a tag: they separate tags in search and in the sync baseline.
func NormalizeNoteTags(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range normalizeTags(in) {
		t = strings.TrimLeft(strings.Join(strings.FieldsFunc(t, func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == '　' || r <= ' '
		}), "-"), "#")
		if k := strings.ToLower(t); t != "" && !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	if len(out) > maxNoteTags {
		out = out[:maxNoteTags]
	}
	return out
}

func marshalNoteTags(tags []string) string { return marshalTags(NormalizeNoteTags(tags)) }

// splitTagQuery takes "tag:x" terms out of a search query.
func splitTagQuery(q string) (text string, tags []string) {
	var rest []string
	for _, f := range strings.Fields(q) {
		if len(f) > 4 && strings.EqualFold(f[:4], "tag:") {
			tags = append(tags, f[4:])
		} else {
			rest = append(rest, f)
		}
	}
	if len(tags) == 0 {
		return strings.TrimSpace(q), nil
	}
	return strings.Join(rest, " "), tags
}

func hasAllTags(have, want []string) bool {
	for _, w := range want {
		ok := false
		for _, h := range have {
			ok = ok || strings.EqualFold(h, w)
		}
		if !ok {
			return false
		}
	}
	return true
}

type noteSibling struct {
	id      string
	sort    int
	created time.Time
}

// noteSiblings lists the active pages under parentID in display order.
func (s *Store) noteSiblings(parentID string) ([]noteSibling, error) {
	rows, err := s.db.Query(`SELECT id, sort_order, created_at FROM notes_pages WHERE deleted_at IS NULL AND COALESCE(parent_id, '')=?`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []noteSibling
	for rows.Next() {
		var n noteSibling
		if err := rows.Scan(&n.id, &n.sort, &n.created); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.sort != b.sort {
			return a.sort < b.sort
		}
		if !a.created.Equal(b.created) {
			return a.created.Before(b.created)
		}
		return a.id < b.id
	})
	return out, rows.Err()
}

// nextNoteSort is the sort_order that puts a new page after its siblings (0 while nobody reordered
// them: equal values fall back to creation time).
func (s *Store) nextNoteSort(parentID string) int {
	top := s.LastNoteSort(parentID)
	if top <= 0 {
		return 0
	}
	return top + noteSortStep
}

// LastNoteSort is the highest sort_order under parentID.
func (s *Store) LastNoteSort(parentID string) int {
	var top int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM notes_pages WHERE COALESCE(parent_id, '')=?`, parentID).Scan(&top)
	return top
}

// MoveNote puts a page under parentID right before the sibling beforeID ("" = last). Reordering does
// not count as an edit: updated_at only changes when the parent does.
func (s *Store) MoveNote(id, parentID, beforeID string) (*Note, error) {
	cur, err := s.GetNote(id)
	if err != nil {
		return nil, err
	}
	if cur.DeletedAt != nil {
		return nil, errors.New("笔记在回收站中，请先恢复")
	}
	if beforeID == id {
		return cur, nil
	}
	if parentID != cur.ParentID {
		if cur, err = s.UpdateNote(id, NotePatch{ParentID: &parentID}); err != nil {
			return nil, err
		}
	}
	all, err := s.noteSiblings(parentID)
	if err != nil {
		return nil, err
	}
	list := make([]noteSibling, 0, len(all))
	for _, n := range all {
		if n.id != id {
			list = append(list, n)
		}
	}
	at := len(list)
	if beforeID != "" {
		at = -1
		for i, n := range list {
			if n.id == beforeID {
				at = i
			}
		}
		if at < 0 {
			return nil, errors.New("目标位置已变化，请重试")
		}
	}
	want := map[string]int{}
	switch {
	case len(list) == 0:
		want[id] = cur.SortOrder
	case at == len(list):
		want[id] = list[at-1].sort + noteSortStep
	case at == 0:
		want[id] = list[0].sort - noteSortStep
	case list[at].sort-list[at-1].sort >= 2:
		want[id] = list[at-1].sort + (list[at].sort-list[at-1].sort)/2
	default:
		list = append(list[:at], append([]noteSibling{{id: id}}, list[at:]...)...)
		for i, n := range list {
			want[n.id] = (i + 1) * noteSortStep
		}
	}
	now := map[string]int{}
	for _, n := range all {
		now[n.id] = n.sort
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var changed []string
	for nid, v := range want {
		if now[nid] == v {
			continue
		}
		if _, err := tx.Exec(`UPDATE notes_pages SET sort_order=? WHERE id=?`, v, nid); err != nil {
			return nil, err
		}
		changed = append(changed, nid)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, nid := range changed {
		s.RecordSyncChange(SyncModNotes, "note", nid, false)
	}
	return s.GetNote(id)
}

// ListNotesForExport returns every active note with its content (empty for locked ones).
func (s *Store) ListNotesForExport() ([]Note, error) {
	rows, err := s.db.Query(`SELECT ` + noteCols + ` FROM notes_pages WHERE deleted_at IS NULL ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Note
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
