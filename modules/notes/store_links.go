package notes

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Links between notes are ordinary Markdown links to "#notes/<id>". notes_links indexes them so a page
// can list what refers to it.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): the table is rebuilt from
// notes.content, which syncs; every device derives its own copy. The text of password-protected notes
// is never indexed, so links made inside them are not listed anywhere.

var noteLinkRe = regexp.MustCompile(`\[((?:[^\[\]\\]|\\.)*)\]\(<?#notes/([A-Za-z0-9_-]{8,64})(?:\?anchor=[A-Za-z0-9_-]{8,64})?>?(?:\s+"[^"]*")?\)`)

// NoteBacklink is a note linking to another one.
type NoteBacklink struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon"`
	Context   string    `json:"context"` // plain text around the first link
	UpdatedAt time.Time `json:"updated_at"`
}

// NoteLinkEdge is one link of the note graph.
type NoteLinkEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

func (s *Store) migrateNoteLinks() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS notes_links (
	src_id TEXT NOT NULL REFERENCES notes_pages(id) ON DELETE CASCADE,
	dst_id TEXT NOT NULL,
	PRIMARY KEY (src_id, dst_id)
);
CREATE INDEX IF NOT EXISTS idx_note_links_dst ON notes_links(dst_id);
`); err != nil {
		return err
	}
	return s.RebuildAllNoteLinks()
}

// NoteLinksInMarkdown returns the IDs of the notes content links to.
func NoteLinksInMarkdown(content string) []string {
	if !strings.Contains(content, "#notes/") {
		return nil
	}
	var ids []string
	for _, m := range noteLinkRe.FindAllStringSubmatch(content, -1) {
		ids = append(ids, m[2])
	}
	return sortedUnique(ids)
}

// StripNoteLinks replaces links to other notes with their text (they lead nowhere outside the panel).
func StripNoteLinks(content string) string {
	if !strings.Contains(content, "#notes/") {
		return content
	}
	return noteLinkRe.ReplaceAllString(content, "$1")
}

// MapNoteLinks replaces each link to another note with target(id) as its address, or with its text
// when target returns "".
func MapNoteLinks(content string, target func(id string) string) string {
	return noteLinkRe.ReplaceAllStringFunc(content, func(link string) string {
		m := noteLinkRe.FindStringSubmatch(link)
		if to := target(m[2]); to != "" {
			return "[" + m[1] + "](" + to + ")"
		}
		return m[1]
	})
}

// rebuildNoteLinks refreshes the links going out of one note; content is empty for locked notes.
func (s *Store) rebuildNoteLinks(id, content string) {
	_, _ = s.db.Exec(`DELETE FROM notes_links WHERE src_id=?`, id)
	for _, dst := range NoteLinksInMarkdown(content) {
		if dst != id {
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO notes_links (src_id, dst_id) VALUES (?, ?)`, id, dst)
		}
	}
}

// RebuildAllNoteLinks rebuilds the index from every unlocked note.
func (s *Store) RebuildAllNoteLinks() error {
	rows, err := s.db.Query(`SELECT id, content FROM notes_pages WHERE lock_iter=0 AND content LIKE '%#notes/%'`)
	if err != nil {
		return err
	}
	var edges []NoteLinkEdge
	for rows.Next() {
		var id, content string
		if err := rows.Scan(&id, &content); err != nil {
			rows.Close()
			return err
		}
		for _, dst := range NoteLinksInMarkdown(content) {
			if dst != id {
				edges = append(edges, NoteLinkEdge{id, dst})
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM notes_links`); err != nil {
		return err
	}
	for _, e := range edges {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO notes_links (src_id, dst_id) VALUES (?, ?)`, e.Source, e.Target); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListNoteBacklinks returns the active notes linking to id, most recently edited first.
func (s *Store) ListNoteBacklinks(id string) ([]NoteBacklink, error) {
	rows, err := s.db.Query(`SELECT n.id, n.title, n.icon, n.content, n.updated_at FROM notes_links l JOIN notes_pages n ON n.id = l.src_id
WHERE l.dst_id=? AND n.deleted_at IS NULL AND n.lock_iter=0 ORDER BY n.updated_at DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NoteBacklink{}
	for rows.Next() {
		var b NoteBacklink
		var content string
		if err := rows.Scan(&b.ID, &b.Title, &b.Icon, &content, &b.UpdatedAt); err != nil {
			return nil, err
		}
		for _, m := range noteLinkRe.FindAllStringSubmatchIndex(content, -1) {
			if content[m[4]:m[5]] == id {
				b.Context = snippetAround(content, m[0], m[1], plainMarkdown(content[m[2]:m[3]]))
				break
			}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// NoteSearchSnippet returns plain text around the first match of q in the Markdown, or the usual
// excerpt when only the title (or a URL) matched.
func NoteSearchSnippet(md, q string) string {
	if i := indexFold(md, q); q != "" && i >= 0 {
		if s := snippetAround(md, i, i+len(q), q); indexFold(s, q) >= 0 {
			return s
		}
	}
	return NoteExcerpt(md)
}

const (
	snippetBefore = 30
	snippetWindow = 900 // bytes of Markdown read on each side of a match
)

// snippetAround strips the Markdown around md[from:to] and centres the result on needle.
func snippetAround(md string, from, to int, needle string) string {
	start, end := max(0, from-snippetWindow), min(len(md), to+snippetWindow)
	for start > 0 && !utf8.RuneStart(md[start]) {
		start++
	}
	for end < len(md) && !utf8.RuneStart(md[end]) {
		end--
	}
	// Start at a line when possible so block markers (#, -, >) are recognised and removed.
	if start > 0 {
		if nl := strings.IndexByte(md[start:from], '\n'); nl >= 0 {
			start += nl + 1
		}
	}
	head, tail := plainMarkdown(md[start:from]), plainMarkdown(md[start:end])
	// Look for the needle near where the text before it ends, not at an earlier occurrence.
	at := 0
	if n := len(head) - len(needle) - 8; n > 0 && n < len(tail) {
		for n > 0 && !utf8.RuneStart(tail[n]) {
			n--
		}
		at = n
	}
	i := indexFold(tail[at:], needle)
	if i < 0 {
		at, i = 0, max(0, indexFold(tail, needle))
	}
	pre := []rune(tail[:at+i])
	cut := start > 0
	if len(pre) > snippetBefore {
		pre, cut = pre[len(pre)-snippetBefore:], true
	}
	out := truncateRunes(string(pre)+tail[at+i:], excerptRunes)
	if cut {
		out = "…" + out
	}
	return out
}

// indexFold finds q ignoring ASCII case, the same way SQLite's LIKE matches.
func indexFold(s, q string) int {
	return strings.Index(lowerASCII(s), lowerASCII(q))
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// ListNoteLinks returns the links between active notes.
func (s *Store) ListNoteLinks() ([]NoteLinkEdge, error) {
	rows, err := s.db.Query(`SELECT l.src_id, l.dst_id FROM notes_links l
JOIN notes_pages a ON a.id = l.src_id AND a.deleted_at IS NULL AND a.lock_iter = 0
JOIN notes_pages b ON b.id = l.dst_id AND b.deleted_at IS NULL ORDER BY l.src_id, l.dst_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NoteLinkEdge{}
	for rows.Next() {
		var e NoteLinkEdge
		if err := rows.Scan(&e.Source, &e.Target); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
