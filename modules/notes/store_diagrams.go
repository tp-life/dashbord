package notes

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	maxDiagramTitle      = 200
	maxDiagramSceneRaw   = 3 << 20 // 3 MiB uncompressed scene JSON (includes compressed WebP image nodes)
	maxDiagramPreviewSVG = 1 << 20 // 1 MiB sanitized vector SVG preview
)

// NoteDiagramRefRe matches diagram IDs referenced in Markdown (<div data-diagram="..."></div>)
// or sealed asset records (diagram:<id>).
var (
	NoteDiagramRefRe   = regexp.MustCompile(`(?:data-diagram="|diagram:)([A-Za-z0-9_-]{8,64})`)
	ErrDiagramConflict = errors.New("画板已在其他端更新")
)

// NoteDiagram is a structured flowchart / architecture / ER diagram embedded in a note.
// Stored separately from notes.content so Markdown stays clean, reading mode renders static SVG
// with zero JS, and diagrams sync across devices under the notes sync module.
type NoteDiagram struct {
	ID         string     `json:"id"`
	NoteID     string     `json:"note_id"`
	Title      string     `json:"title"`
	Kind       string     `json:"kind"` // excalidraw | x6 (legacy, converted when next edited)
	SceneJSON  string     `json:"scene,omitempty"`
	PreviewSVG string     `json:"preview_svg,omitempty"`
	Width      int        `json:"width"`
	Height     int        `json:"height"`
	Locked     bool       `json:"locked"`
	LockIter   int        `json:"-"`
	LockSalt   []byte     `json:"-"`
	LockData   []byte     `json:"-"`
	LockAAD    string     `json:"-"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func (s *Store) migrateNoteDiagrams() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS notes_diagrams (
	id          TEXT PRIMARY KEY,
	note_id     TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL DEFAULT 'x6',
	scene_gz    BLOB,
	preview_svg TEXT NOT NULL DEFAULT '',
	width       INTEGER NOT NULL DEFAULT 0,
	height      INTEGER NOT NULL DEFAULT 0,
	lock_iter   INTEGER NOT NULL DEFAULT 0,
	lock_salt   BLOB,
	lock_data   BLOB,
	lock_aad    TEXT NOT NULL DEFAULT '',
	deleted_at  DATETIME,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_note_diagrams_note ON notes_diagrams(note_id);
CREATE INDEX IF NOT EXISTS idx_note_diagrams_updated ON notes_diagrams(updated_at);
CREATE INDEX IF NOT EXISTS idx_note_diagrams_deleted ON notes_diagrams(deleted_at);
`)
	return err
}

// NormalizeDiagramJSON canonicalizes JSON key ordering so identical scenes hash identically across devices.
func NormalizeDiagramJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", nil
	}
	if len(trimmed) > maxDiagramSceneRaw {
		return "", fmt.Errorf("画板数据过大（超过 %d MB）", maxDiagramSceneRaw>>20)
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return "", fmt.Errorf("无效的画板 JSON：%w", err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if len(b) > maxDiagramSceneRaw {
		return "", fmt.Errorf("画板数据过大（超过 %d MB）", maxDiagramSceneRaw>>20)
	}
	return string(b), nil
}

func gzipDeterministic(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	zw.Header.ModTime = time.Time{}
	zw.Header.OS = 255
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipDiagramBytes(gz []byte, maxBytes int64) ([]byte, error) {
	if len(gz) == 0 {
		return nil, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxBytes {
		return nil, errors.New("画板数据解压超过大小限制")
	}
	return out, nil
}

// Diagram scene formats. Excalidraw is the editor; x6 scenes stay readable (their stored SVG preview
// keeps rendering) and the frontend converts them the next time they are edited.
const (
	DiagramKindExcalidraw = "excalidraw"
	DiagramKindX6         = "x6"
)

func sanitizeDiagramMeta(d *NoteDiagram) error {
	d.Title = truncateRunes(strings.TrimSpace(d.Title), maxDiagramTitle)
	d.Kind = strings.TrimSpace(d.Kind)
	if d.Kind == "" {
		d.Kind = DiagramKindX6 // rows, sealed blobs and payloads without a kind predate Excalidraw
	}
	if d.Kind != DiagramKindExcalidraw && d.Kind != DiagramKindX6 {
		return fmt.Errorf("不支持的画板类型：%s", d.Kind)
	}
	if d.Width < 0 {
		d.Width = 0
	}
	if d.Height < 0 {
		d.Height = 0
	}
	if len(d.PreviewSVG) > maxDiagramPreviewSVG {
		return errors.New("画板预览 SVG 过大")
	}
	return nil
}

const noteDiagramCols = `id, note_id, title, kind, scene_gz, preview_svg, width, height, lock_iter, COALESCE(lock_salt, x''), COALESCE(lock_data, x''), COALESCE(lock_aad, ''), deleted_at, created_at, updated_at`

func scanNoteDiagram(r rowScanner) (NoteDiagram, error) {
	var d NoteDiagram
	var sceneGZ []byte
	var del sql.NullTime
	err := r.Scan(
		&d.ID, &d.NoteID, &d.Title, &d.Kind, &sceneGZ, &d.PreviewSVG,
		&d.Width, &d.Height, &d.LockIter, &d.LockSalt, &d.LockData, &d.LockAAD,
		&del, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return d, err
	}
	d.Locked = d.LockIter > 0
	if del.Valid {
		t := del.Time.UTC()
		d.DeletedAt = &t
	}
	if !d.Locked && len(sceneGZ) > 0 {
		if raw, err := gunzipDiagramBytes(sceneGZ, maxDiagramSceneRaw); err == nil {
			d.SceneJSON = string(raw)
		}
	}
	if d.LockAAD == d.ID {
		d.LockAAD = ""
	}
	return d, nil
}

// CreateNoteDiagram inserts a new diagram (plain or pre-sealed) and records a sync outbox change.
func (s *Store) CreateNoteDiagram(d NoteDiagram) (*NoteDiagram, error) {
	if err := sanitizeDiagramMeta(&d); err != nil {
		return nil, err
	}
	if d.ID == "" {
		d.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = now
	}
	var sceneGZ []byte
	if d.LockIter > 0 {
		d.Title = ""
		d.SceneJSON = ""
		d.PreviewSVG = ""
	} else {
		norm, err := NormalizeDiagramJSON(d.SceneJSON)
		if err != nil {
			return nil, err
		}
		d.SceneJSON = norm
		sceneGZ, err = gzipDeterministic([]byte(norm))
		if err != nil {
			return nil, err
		}
	}
	_, err := s.db.Exec(`
INSERT INTO notes_diagrams (id, note_id, title, kind, scene_gz, preview_svg, width, height, lock_iter, lock_salt, lock_data, lock_aad, deleted_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.NoteID, d.Title, d.Kind, sceneGZ, d.PreviewSVG,
		d.Width, d.Height, d.LockIter, d.LockSalt, d.LockData, d.LockAAD,
		d.DeletedAt, d.CreatedAt, d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", d.ID, false)
	d.Locked = d.LockIter > 0
	return &d, nil
}

// GetNoteDiagram fetches one diagram by ID (including soft-deleted rows if caller inspects them;
// returns ErrNotFound if absent).
func (s *Store) GetNoteDiagram(id string) (*NoteDiagram, error) {
	d, err := scanNoteDiagram(s.db.QueryRow(`SELECT `+noteDiagramCols+` FROM notes_diagrams WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListNoteDiagramsByNote returns non-deleted diagrams whose note_id matches.
func (s *Store) ListNoteDiagramsByNote(noteID string) ([]NoteDiagram, error) {
	rows, err := s.db.Query(`SELECT `+noteDiagramCols+` FROM notes_diagrams WHERE note_id=? AND deleted_at IS NULL ORDER BY created_at ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteDiagram
	for rows.Next() {
		d, err := scanNoteDiagram(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListNoteDiagramsByIDs fetches diagrams matching any of the given IDs (non-deleted).
func (s *Store) ListNoteDiagramsByIDs(ids []string) (map[string]NoteDiagram, error) {
	out := make(map[string]NoteDiagram, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	if len(args) == 0 {
		return out, nil
	}
	q := `SELECT ` + noteDiagramCols + ` FROM notes_diagrams WHERE deleted_at IS NULL AND id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanNoteDiagram(rows)
		if err != nil {
			return nil, err
		}
		out[d.ID] = d
	}
	return out, rows.Err()
}

// ListAllNoteDiagrams lists all diagrams (optionally including soft-deleted ones) for sync/snapshot.
func (s *Store) ListAllNoteDiagrams(includeDeleted bool) ([]NoteDiagram, error) {
	q := `SELECT ` + noteDiagramCols + ` FROM notes_diagrams`
	if !includeDeleted {
		q += ` WHERE deleted_at IS NULL`
	}
	q += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteDiagram
	for rows.Next() {
		d, err := scanNoteDiagram(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateNoteDiagram updates an existing diagram and records a sync change.
// When expectedUpdatedAt is non-nil and does not match the stored updated_at (second precision),
// ErrNoteConflict is returned.
func (s *Store) UpdateNoteDiagram(d NoteDiagram, expectedUpdatedAt *time.Time) (*NoteDiagram, error) {
	if err := sanitizeDiagramMeta(&d); err != nil {
		return nil, err
	}
	cur, err := s.GetNoteDiagram(d.ID)
	if err != nil {
		return nil, err
	}
	if expectedUpdatedAt != nil && !cur.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(expectedUpdatedAt.UTC().Truncate(time.Millisecond)) {
		return nil, ErrDiagramConflict
	}
	now := time.Now().UTC()
	var sceneGZ []byte
	if d.LockIter > 0 {
		d.Title = ""
		d.SceneJSON = ""
		d.PreviewSVG = ""
	} else {
		norm, err := NormalizeDiagramJSON(d.SceneJSON)
		if err != nil {
			return nil, err
		}
		d.SceneJSON = norm
		sceneGZ, err = gzipDeterministic([]byte(norm))
		if err != nil {
			return nil, err
		}
	}
	if d.NoteID == "" {
		d.NoteID = cur.NoteID
	}
	_, err = s.db.Exec(`
UPDATE notes_diagrams
SET note_id=?, title=?, kind=?, scene_gz=?, preview_svg=?, width=?, height=?,
    lock_iter=?, lock_salt=?, lock_data=?, lock_aad=?, deleted_at=NULL, updated_at=?
WHERE id=?`,
		d.NoteID, d.Title, d.Kind, sceneGZ, d.PreviewSVG, d.Width, d.Height,
		d.LockIter, d.LockSalt, d.LockData, d.LockAAD, now, d.ID,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", d.ID, false)
	d.CreatedAt = cur.CreatedAt
	d.UpdatedAt = now
	d.Locked = d.LockIter > 0
	return &d, nil
}

// SetNoteDiagramLock seals a diagram in-place (clearing plaintext columns) and emits a sync change.
func (s *Store) SetNoteDiagramLock(id string, iter int, salt, data []byte, aad string) error {
	if aad == id {
		aad = ""
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
UPDATE notes_diagrams
SET title='', scene_gz=NULL, preview_svg='', lock_iter=?, lock_salt=?, lock_data=?, lock_aad=?, updated_at=?
WHERE id=?`,
		iter, salt, data, aad, now, id,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", id, false)
	return nil
}

// ClearNoteDiagramLock restores plaintext columns and clears lock columns, emitting a sync change.
func (s *Store) ClearNoteDiagramLock(id, title, kind, sceneJSON, previewSVG string) error {
	if kind == "" {
		kind = "x6"
	}
	norm, err := NormalizeDiagramJSON(sceneJSON)
	if err != nil {
		return err
	}
	sceneGZ, err := gzipDeterministic([]byte(norm))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
UPDATE notes_diagrams
SET title=?, kind=?, scene_gz=?, preview_svg=?, lock_iter=0, lock_salt=NULL, lock_data=NULL, lock_aad='', updated_at=?
WHERE id=?`,
		truncateRunes(strings.TrimSpace(title), maxDiagramTitle), kind, sceneGZ, previewSVG, now, id,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", id, false)
	return nil
}

// SoftDeleteNoteDiagram marks a diagram deleted and emits an upsert sync change.
func (s *Store) SoftDeleteNoteDiagram(id string) error {
	now := time.Now().UTC()
	res, err := s.db.Exec(`UPDATE notes_diagrams SET deleted_at=?, updated_at=? WHERE id=?`, now, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", id, false)
	return nil
}

// PurgeNoteDiagram permanently deletes a diagram row and emits a sync tombstone.
func (s *Store) PurgeNoteDiagram(id string) error {
	res, err := s.db.Exec(`DELETE FROM notes_diagrams WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "note_diagram", id, true)
	return nil
}

// SyncUpsertNoteDiagram applies a remote diagram state without re-emitting a sync outbox change.
func (s *Store) SyncUpsertNoteDiagram(d NoteDiagram) error {
	if err := sanitizeDiagramMeta(&d); err != nil {
		return err
	}
	if d.ID == "" {
		return errors.New("note_diagram id required")
	}
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = now
	}
	var sceneGZ []byte
	if d.LockIter > 0 {
		d.Title = ""
		d.SceneJSON = ""
		d.PreviewSVG = ""
	} else if d.SceneJSON != "" {
		norm, err := NormalizeDiagramJSON(d.SceneJSON)
		if err != nil {
			return err
		}
		sceneGZ, err = gzipDeterministic([]byte(norm))
		if err != nil {
			return err
		}
	}
	_, err := s.remoteExec(`
INSERT INTO notes_diagrams (id, note_id, title, kind, scene_gz, preview_svg, width, height, lock_iter, lock_salt, lock_data, lock_aad, deleted_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	note_id=excluded.note_id,
	title=excluded.title,
	kind=excluded.kind,
	scene_gz=excluded.scene_gz,
	preview_svg=excluded.preview_svg,
	width=excluded.width,
	height=excluded.height,
	lock_iter=excluded.lock_iter,
	lock_salt=excluded.lock_salt,
	lock_data=excluded.lock_data,
	lock_aad=excluded.lock_aad,
	deleted_at=excluded.deleted_at,
	created_at=excluded.created_at,
	updated_at=excluded.updated_at`,
		d.ID, d.NoteID, d.Title, d.Kind, sceneGZ, d.PreviewSVG,
		d.Width, d.Height, d.LockIter, d.LockSalt, d.LockData, d.LockAAD,
		d.DeletedAt, d.CreatedAt, d.UpdatedAt,
	)
	return err
}

// SyncDeleteNoteDiagram deletes a diagram row from remote tombstone without re-emitting a sync change.
func (s *Store) SyncDeleteNoteDiagram(id string) error {
	_, err := s.remoteExec(`DELETE FROM notes_diagrams WHERE id=?`, id)
	return err
}

// UsedNoteDiagramIDs scans notes, notes_revisions (including gzipped blobs), and notes_sealed_assets
// to collect every diagram ID still referenced anywhere.
func (s *Store) UsedNoteDiagramIDs() (map[string]bool, error) {
	used := map[string]bool{}
	add := func(b []byte) {
		for _, m := range NoteDiagramRefRe.FindAllSubmatch(b, -1) {
			if len(m) > 1 {
				used[string(m[1])] = true
			}
		}
	}
	for _, table := range []string{"notes_pages", "notes_revisions", "notes_sealed_assets"} {
		if err := s.scanTable(table, add); err != nil {
			return nil, err
		}
	}
	return used, nil
}

// ListOrphanNoteDiagrams returns diagrams not referenced by any note/revision/sealed index and
// older than grace.
func (s *Store) ListOrphanNoteDiagrams(grace time.Duration) ([]NoteDiagram, error) {
	used, err := s.UsedNoteDiagramIDs()
	if err != nil {
		return nil, err
	}
	all, err := s.ListAllNoteDiagrams(true)
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().UTC().Add(-grace)
	var orphans []NoteDiagram
	for _, d := range all {
		if used[d.ID] {
			continue
		}
		if d.UpdatedAt.After(cutoff) || d.CreatedAt.After(cutoff) {
			continue
		}
		orphans = append(orphans, d)
	}
	return orphans, nil
}
