package notes

import (
	"sort"
	"strings"
)

// Read-only queries behind notes.meta.v1 / notes.scan_content.v1: modules that reference notes
// weakly (收藏, 预警, 行情 …) resolve them here instead of reading notes_pages themselves.

// NotesMeta returns the notes among ids, newest first, without Content (Excerpt is set for
// unlocked notes). Unknown IDs are skipped; trashed notes are included only with includeTrashed.
func (s *Store) NotesMeta(ids []string, includeTrashed bool) ([]Note, error) {
	out := []Note{}
	seen := map[string]bool{}
	var uniq []string
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	const chunk = 500
	for start := 0; start < len(uniq); start += chunk {
		part := uniq[start:min(start+chunk, len(uniq))]
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		q := `SELECT ` + noteCols + ` FROM notes_pages WHERE id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(part)), ",") + `)`
		if !includeTrashed {
			q += ` AND deleted_at IS NULL`
		}
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			n, err := scanNote(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			if !n.Locked {
				n.Excerpt = NoteExcerpt(n.Content)
			}
			n.Content = ""
			out = append(out, n)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// NoteBody is one note's ID and plain (unlocked) body.
type NoteBody struct {
	ID      string
	Content string
}

// ScanNoteContent returns the unlocked notes whose body contains marker (trashed ones only with
// includeTrashed). An empty marker matches nothing.
func (s *Store) ScanNoteContent(marker string, includeTrashed bool) ([]NoteBody, error) {
	out := []NoteBody{}
	if marker == "" {
		return out, nil
	}
	q := `SELECT id, content FROM notes_pages WHERE lock_iter=0 AND instr(content, ?) > 0`
	if !includeTrashed {
		q += ` AND deleted_at IS NULL`
	}
	rows, err := s.db.Query(q, marker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b NoteBody
		if err := rows.Scan(&b.ID, &b.Content); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
