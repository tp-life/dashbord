package notes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/events"
	wbmodule "github.com/tp-life/workbench/module"
)

// EventDigestsChanged 在笔记摘要集合因删除、AI 排除或同步发生变更时发布，
// 供日程等消费方标记复合画像待重建，彻底消除跨模块存储桥耦合（B3 整改）。
const EventDigestsChanged = "notes.digests_changed"

type digestsChangedEvent struct {
	NoteIDs  []string `json:"note_ids,omitempty"`
	FromSync bool     `json:"from_sync,omitempty"`
}

const noteDigestCols = `note_id, content_hash, summary, themes_json, goal_hints_json, daily_signals_json, source_locked, note_updated_at, digested_at, updated_at`

// digestMigration 在笔记自有命名空间创建 notes_digests 表（Version 9），
// 正式承接笔记增量摘要的存储与同步所有权（B3 整改）。
func digestMigration() wbmodule.Migration {
	return wbmodule.Migration{
		Version: 9,
		UpSQL: `
CREATE TABLE IF NOT EXISTS notes_digests (
	note_id            TEXT PRIMARY KEY,
	content_hash       TEXT NOT NULL,
	summary            TEXT NOT NULL DEFAULT '',
	themes_json        TEXT NOT NULL DEFAULT '[]',
	goal_hints_json    TEXT NOT NULL DEFAULT '[]',
	daily_signals_json TEXT NOT NULL DEFAULT '[]',
	source_locked      INTEGER NOT NULL DEFAULT 0,
	note_updated_at    DATETIME NOT NULL,
	digested_at        DATETIME NOT NULL,
	updated_at         DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_digests_updated ON notes_digests(note_updated_at DESC);
`,
	}
}

func scanNoteDigest(r rowScanner) (NoteDigestRecord, error) {
	var d NoteDigestRecord
	var themesRaw, hintsRaw, sigsRaw string
	err := r.Scan(
		&d.NoteID, &d.ContentHash, &d.Summary,
		&themesRaw, &hintsRaw, &sigsRaw,
		&d.SourceLocked, &d.NoteUpdatedAt, &d.DigestedAt, &d.UpdatedAt,
	)
	if err != nil {
		return d, err
	}
	d.Themes = parseStringSliceJSON(themesRaw)
	d.GoalHints = parseStringSliceJSON(hintsRaw)
	d.DailySignals = parseStringSliceJSON(sigsRaw)
	return d, nil
}

func parseStringSliceJSON(raw string) []string {
	var out []string
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func marshalStringSliceJSON(in []string) string {
	if len(in) == 0 {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (s *Store) hasNoteDigestsTable() bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='notes_digests'`).Scan(&n)
	return n > 0
}

// CountNoteDigests 返回 notes_digests 表中的记录数，供宿主受控一次性交接检查。
func (s *Store) CountNoteDigests() int {
	if !s.hasNoteDigestsTable() {
		return 0
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM notes_digests`).Scan(&n)
	return n
}

// ImportLegacyDigests 接收旧所有者受控导出的笔记摘要样本并幂等写入 notes_digests（不产生多余 Outbox）。
func (s *Store) ImportLegacyDigests(records []NoteDigestRecord) (int, error) {
	if !s.hasNoteDigestsTable() || len(records) == 0 {
		return 0, nil
	}
	imported := 0
	for _, d := range records {
		if strings.TrimSpace(d.NoteID) == "" {
			continue
		}
		if err := s.SyncUpsertNoteDigest(d); err != nil {
			return imported, err
		}
		imported++
	}
	return imported, nil
}

// ListNoteDigests 按 note_updated_at 倒序读取笔记摘要（归属 notes 模块自有表）。
func (s *Store) ListNoteDigests(limit int) ([]NoteDigestRecord, error) {
	if s.hasNoteDigestsTable() {
		q := `SELECT ` + noteDigestCols + ` FROM notes_digests ORDER BY note_updated_at DESC, note_id ASC`
		var args []any
		if limit > 0 {
			q += ` LIMIT ?`
			args = append(args, limit)
		}
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []NoteDigestRecord{}
		for rows.Next() {
			d, err := scanNoteDigest(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		return out, rows.Err()
	}
	if s.hooks.DigestBridge == nil {
		return nil, nil
	}
	list, err := s.hooks.DigestBridge.ListNoteDigests()
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}

// GetNoteDigest 按笔记 ID 读取单条摘要。
func (s *Store) GetNoteDigest(noteID string) (*NoteDigestRecord, error) {
	if s.hasNoteDigestsTable() {
		d, err := scanNoteDigest(s.db.QueryRow(`SELECT `+noteDigestCols+` FROM notes_digests WHERE note_id=?`, noteID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		return &d, nil
	}
	if s.hooks.DigestBridge == nil {
		return nil, ErrNotFound
	}
	return s.hooks.DigestBridge.GetNoteDigest(noteID)
}

// UpsertNoteDigest 由笔记所有者写入摘要并统一登记 SyncModNotes Outbox（单一写入权，B3 整改）。
func (s *Store) UpsertNoteDigest(d NoteDigestRecord) error {
	if strings.TrimSpace(d.NoteID) == "" {
		return errors.New("missing note_id")
	}
	if err := s.SyncUpsertNoteDigest(d); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModNotes, "note_digest", d.NoteID, false)
	return nil
}

// SyncUpsertNoteDigest 供同步与恢复引擎写入笔记摘要（严禁写 Outbox）。
func (s *Store) SyncUpsertNoteDigest(d NoteDigestRecord) error {
	if !s.hasNoteDigestsTable() {
		if s.hooks.DigestBridge == nil {
			return nil
		}
		return s.hooks.DigestBridge.SyncUpsertNoteDigest(d)
	}
	now := time.Now().UTC()
	if d.NoteUpdatedAt.IsZero() {
		d.NoteUpdatedAt = now
	}
	if d.DigestedAt.IsZero() {
		d.DigestedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO notes_digests (`+noteDigestCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(note_id) DO UPDATE SET
			content_hash=excluded.content_hash, summary=excluded.summary,
			themes_json=excluded.themes_json, goal_hints_json=excluded.goal_hints_json,
			daily_signals_json=excluded.daily_signals_json, source_locked=excluded.source_locked,
			note_updated_at=excluded.note_updated_at, digested_at=excluded.digested_at,
			updated_at=excluded.updated_at
	`, d.NoteID, d.ContentHash, d.Summary,
		marshalStringSliceJSON(d.Themes), marshalStringSliceJSON(d.GoalHints), marshalStringSliceJSON(d.DailySignals),
		boolToInt(d.SourceLocked), d.NoteUpdatedAt.UTC(), d.DigestedAt.UTC(), d.UpdatedAt.UTC())
	return err
}

// SyncDeleteNoteDigest 供同步与恢复引擎删除笔记摘要（严禁写 Outbox）。
func (s *Store) SyncDeleteNoteDigest(noteID string) error {
	if !s.hasNoteDigestsTable() {
		if s.hooks.DigestBridge == nil {
			return nil
		}
		return s.hooks.DigestBridge.SyncDeleteNoteDigest(noteID)
	}
	_, err := s.db.Exec(`DELETE FROM notes_digests WHERE note_id=?`, noteID)
	return err
}

// DeleteNoteDigests 批量删除笔记摘要并登记 SyncModNotes 墓碑。
func (s *Store) DeleteNoteDigests(noteIDs []string) (int, error) {
	if !s.hasNoteDigestsTable() {
		if s.hooks.DigestBridge == nil {
			return 0, nil
		}
		return s.hooks.DigestBridge.DeleteNoteDigests(noteIDs)
	}
	deleted := 0
	for _, nid := range noteIDs {
		res, err := s.db.Exec(`DELETE FROM notes_digests WHERE note_id=?`, nid)
		if err != nil {
			return deleted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted += int(n)
			s.RecordSyncChange(SyncModNotes, "note_digest", nid, true)
		}
	}
	return deleted, nil
}

func (s *Store) notifyDigestsChanged(noteIDs []string, fromSync bool) {
	if s.publish == nil || len(noteIDs) == 0 {
		return
	}
	s.publish(events.Event{
		Type:    EventDigestsChanged,
		Source:  "notes",
		Payload: digestsChangedEvent{NoteIDs: noteIDs, FromSync: fromSync},
	})
}
