package notes

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"regexp"
	"strings"
	"time"
)

// Which files in notes-assets/ are still in use.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): the files are local to this
// machine, so what refers to them here is local too. notes_sealed_assets only describes ciphertexts
// stored in this database.

// NoteAssetNameRe matches the name of a stored attachment anywhere in a text.
var NoteAssetNameRe = regexp.MustCompile(`[a-f0-9]{24}\.[a-z0-9]{1,10}`)

func (s *Store) migrateNoteAssets() error {
	// hash identifies a ciphertext (note or revision); names are the attachments its text mentions.
	// Only file names are kept, never any of the text.
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS notes_sealed_assets (
	hash TEXT PRIMARY KEY,
	names TEXT NOT NULL,
	created_at DATETIME NOT NULL
);`)
	return err
}

func sealedHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// RecordSealedAssets remembers which attachments the text behind a ciphertext mentions.
func (s *Store) RecordSealedAssets(sealed []byte, names []string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO notes_sealed_assets (hash, names, created_at) VALUES (?, ?, ?)`,
		sealedHash(sealed), strings.Join(names, ","), time.Now().UTC())
	return err
}

// SealedNoteText is an encrypted note or revision.
type SealedNoteText struct {
	NoteID   string
	Title    string
	Revision bool
	Sealed   []byte
	Known    bool // its attachments were recorded
}

// ListSealedNoteTexts lists every ciphertext, of one note or of all ("").
func (s *Store) ListSealedNoteTexts(noteID string) ([]SealedNoteText, error) {
	rows, err := s.db.Query(`SELECT id, title, 0, lock_data FROM notes_pages WHERE lock_iter > 0 AND lock_data IS NOT NULL AND (?='' OR id=?)
UNION ALL SELECT note_id, title, 1, sealed FROM notes_revisions WHERE sealed IS NOT NULL AND (?='' OR note_id=?)`, noteID, noteID, noteID, noteID)
	if err != nil {
		return nil, err
	}
	var out []SealedNoteText
	for rows.Next() {
		var t SealedNoteText
		if err := rows.Scan(&t.NoteID, &t.Title, &t.Revision, &t.Sealed); err != nil {
			rows.Close()
			return nil, err
		}
		if len(t.Sealed) > 0 {
			out = append(out, t)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	known, err := s.sealedAssets()
	if err != nil {
		return nil, err
	}
	for i := range out {
		_, out[i].Known = known[sealedHash(out[i].Sealed)]
	}
	return out, nil
}

func (s *Store) sealedAssets() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT hash, names FROM notes_sealed_assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var h, names string
		if err := rows.Scan(&h, &names); err != nil {
			return nil, err
		}
		out[h] = names
	}
	return out, rows.Err()
}

// PruneSealedAssets forgets ciphertexts that no longer exist (each save of a locked note makes one).
func (s *Store) PruneSealedAssets() error {
	texts, err := s.ListSealedNoteTexts("")
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, t := range texts {
		live[sealedHash(t.Sealed)] = true
	}
	known, err := s.sealedAssets()
	if err != nil {
		return err
	}
	// Recent rows may belong to a save in progress.
	old := time.Now().UTC().Add(-time.Hour)
	for h := range known {
		if !live[h] {
			if _, err := s.db.Exec(`DELETE FROM notes_sealed_assets WHERE hash=? AND created_at<?`, h, old); err != nil {
				return err
			}
		}
	}
	return nil
}

// UsedNoteAssets returns every attachment name mentioned anywhere in the database: all text and
// binary columns of all tables (other modules embed note attachments too), compressed values
// included, plus what is recorded for encrypted notes.
func (s *Store) UsedNoteAssets() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND sql NOT LIKE 'CREATE VIRTUAL%'`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	add := func(b []byte) {
		for _, m := range NoteAssetNameRe.FindAll(b, -1) {
			used[string(m)] = true
		}
	}
	for _, t := range tables {
		if err := s.scanTable(t, add); err != nil {
			return nil, err
		}
	}
	return used, nil
}

func (s *Store) scanTable(table string, add func([]byte)) error {
	rows, err := s.db.Query(`SELECT * FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for _, v := range vals {
			switch x := v.(type) {
			case string:
				if len(x) >= 26 {
					add([]byte(x))
				}
			case []byte:
				if len(x) > 2 && x[0] == 0x1f && x[1] == 0x8b {
					if zr, err := gzip.NewReader(bytes.NewReader(x)); err == nil {
						if plain, err := io.ReadAll(zr); err == nil {
							add(plain)
							continue
						}
					}
				}
				add(x)
			}
		}
	}
	return rows.Err()
}
