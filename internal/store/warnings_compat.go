package store

import (
	"time"

	modwarnings "github.com/tp-life/dashbord/modules/warnings"
)

// Self-warnings live in modules/warnings; these aliases and forwarders keep flagship callers
// (workspace weekly report, notes ref index, sync integration tests) source-compatible.

const (
	WarningLevelNotice   = modwarnings.WarningLevelNotice
	WarningLevelWarning  = modwarnings.WarningLevelWarning
	WarningLevelCritical = modwarnings.WarningLevelCritical

	WarningStatusActive   = modwarnings.WarningStatusActive
	WarningStatusPaused   = modwarnings.WarningStatusPaused
	WarningStatusResolved = modwarnings.WarningStatusResolved

	WarningSourceManual = modwarnings.WarningSourceManual
	WarningSourceNote   = modwarnings.WarningSourceNote

	WarningEventRelapse = modwarnings.WarningEventRelapse
	WarningEventResolve = modwarnings.WarningEventResolve
	WarningEventReopen  = modwarnings.WarningEventReopen
	WarningEventPause   = modwarnings.WarningEventPause
	WarningEventResume  = modwarnings.WarningEventResume
)

type (
	Warning      = modwarnings.Warning
	WarningEvent = modwarnings.WarningEvent
	WarningPatch = modwarnings.WarningPatch
)

// ReplayWarningState derives status / streak / relapse count from the event timeline.
func ReplayWarningState(w *Warning, evs []WarningEvent, now time.Time) {
	modwarnings.ReplayWarningState(w, evs, now)
}

// migrateWarnings preserves the exact legacy flagship SQLite DDL so the schema fingerprint is unchanged.
func (s *Store) migrateWarnings() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS warnings (
	id             TEXT PRIMARY KEY,
	text           TEXT NOT NULL,
	detail         TEXT NOT NULL DEFAULT '',
	level          TEXT NOT NULL DEFAULT 'warning',
	status         TEXT NOT NULL DEFAULT 'active',
	paused_until   DATETIME,
	scenes         TEXT NOT NULL DEFAULT '[]',
	source_kind    TEXT NOT NULL DEFAULT 'manual',
	source_note_id TEXT NOT NULL DEFAULT '',
	created_at     DATETIME NOT NULL,
	resolved_at    DATETIME,
	reflection     TEXT NOT NULL DEFAULT '',
	sort           INTEGER NOT NULL DEFAULT 0,
	updated_at     DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_warnings_status ON warnings(status);

CREATE TABLE IF NOT EXISTS warning_events (
	id           TEXT PRIMARY KEY,
	warning_id   TEXT NOT NULL,
	kind         TEXT NOT NULL,
	note         TEXT NOT NULL DEFAULT '',
	paused_until DATETIME,
	at           DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_warning_events_wid ON warning_events(warning_id, at);

-- Local regenerable index mapping note_id -> warning_id (explicitly excluded from sync).
CREATE TABLE IF NOT EXISTS warning_note_refs (
	note_id    TEXT NOT NULL,
	warning_id TEXT NOT NULL,
	PRIMARY KEY (note_id, warning_id)
);
CREATE INDEX IF NOT EXISTS idx_warning_note_refs_wid ON warning_note_refs(warning_id);`)
	return err
}

// WarningsStore returns modules/warnings' store bound to this database; note-sourced warnings
// check their source note against the notes module's table.
func (s *Store) WarningsStore() *modwarnings.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("WarningsStore: " + err.Error())
	}
	ws := modwarnings.NewStore(wb)
	ws.NoteExists = func(noteID string) bool {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM notes_pages WHERE id=? AND deleted_at IS NULL`, noteID).Scan(&n)
		return n > 0
	}
	return ws
}

// ---------- Thin compatibility forwarders to modules/warnings ----------

func mapWarningsErr(err error) error {
	if err == modwarnings.ErrNotFound {
		return ErrNotFound
	}
	return err
}

func (s *Store) ListWarnings(status, scene string) ([]Warning, error) {
	return s.WarningsStore().ListWarnings(status, scene)
}

func (s *Store) ListWarningEvents(warningID string) ([]WarningEvent, error) {
	return s.WarningsStore().ListWarningEvents(warningID)
}

func (s *Store) GetWarning(id string) (*Warning, error) {
	w, err := s.WarningsStore().GetWarning(id)
	return w, mapWarningsErr(err)
}

func (s *Store) CreateWarning(w Warning) (*Warning, error) {
	return s.WarningsStore().CreateWarning(w)
}

func (s *Store) AddWarningEvent(warningID, kind, note string, pausedUntil *time.Time) (*Warning, *WarningEvent, error) {
	w, ev, err := s.WarningsStore().AddWarningEvent(warningID, kind, note, pausedUntil)
	return w, ev, mapWarningsErr(err)
}

func (s *Store) RebuildWarningNoteRefs(noteID, content string) {
	s.WarningsStore().RebuildWarningNoteRefs(noteID, content)
}

func (s *Store) DeleteWarning(id string) error {
	return mapWarningsErr(s.WarningsStore().DeleteWarning(id))
}
