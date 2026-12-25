package schedule

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

// ErrNotFound aliases wbstore.ErrNotFound for callers and tests.
var ErrNotFound = wbstore.ErrNotFound

const (
	SyncModSchedule    = "schedule"
	SyncModPreferences = "preferences"
	SyncModNotes       = "notes"
)

// scheduleMigrations defines the complete module-isolated schema for `moduleID = "schedule"`.
// Every table starts with `schedule_` so `wbstore.MigrateModule("schedule", ...)` strictly enforces
// namespace isolation in `_module_schema_versions` with zero cross-module SQLite coupling.
func scheduleMigrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS schedule_events (
	id              TEXT PRIMARY KEY,
	title           TEXT NOT NULL,
	description     TEXT NOT NULL DEFAULT '',
	start_at        DATETIME NOT NULL,
	end_at          DATETIME NOT NULL,
	all_day         INTEGER NOT NULL DEFAULT 0,
	location        TEXT NOT NULL DEFAULT '',
	remind_minutes  INTEGER NOT NULL DEFAULT -1,
	repeat          TEXT NOT NULL DEFAULT 'none',
	repeat_until    DATETIME,
	note_id         TEXT,
	reminded_at     DATETIME,
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL,
	project_id      TEXT,
	repeat_interval INTEGER NOT NULL DEFAULT 1,
	repeat_days     TEXT NOT NULL DEFAULT '',
	exdates_json    TEXT NOT NULL DEFAULT '[]',
	series_id       TEXT NOT NULL DEFAULT '',
	occurrence_date TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_schedule_start ON schedule_events(start_at);
CREATE INDEX IF NOT EXISTS idx_schedule_series ON schedule_events(series_id);

CREATE TABLE IF NOT EXISTS schedule_snoozes (
	id      TEXT PRIMARY KEY,
	module  TEXT NOT NULL,
	tab     TEXT NOT NULL DEFAULT '',
	ref     TEXT NOT NULL,
	title   TEXT NOT NULL,
	occ_at  DATETIME NOT NULL,
	fire_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule_todo_lists (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	color      TEXT NOT NULL DEFAULT '',
	icon       TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule_todos (
	id              TEXT PRIMARY KEY,
	list_id         TEXT,
	title           TEXT NOT NULL,
	description     TEXT NOT NULL DEFAULT '',
	done            INTEGER NOT NULL DEFAULT 0,
	done_at         DATETIME,
	priority        INTEGER NOT NULL DEFAULT 0,
	tags_json       TEXT NOT NULL DEFAULT '[]',
	due_at          DATETIME,
	all_day         INTEGER NOT NULL DEFAULT 1,
	remind_minutes  INTEGER NOT NULL DEFAULT -1,
	reminded_at     DATETIME,
	repeat          TEXT NOT NULL DEFAULT 'none',
	repeat_until    DATETIME,
	note_id         TEXT,
	project_id      TEXT,
	goal_id         TEXT NOT NULL DEFAULT '',
	sort_order      INTEGER NOT NULL DEFAULT 0,
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL,
	repeat_day      INTEGER NOT NULL DEFAULT 0,
	repeat_interval INTEGER NOT NULL DEFAULT 1,
	repeat_days     TEXT NOT NULL DEFAULT '',
	repeat_from     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_due ON schedule_todos(done, due_at);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_list ON schedule_todos(list_id, done, sort_order);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_project ON schedule_todos(project_id, done);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_goal ON schedule_todos(goal_id, done);

CREATE TABLE IF NOT EXISTS schedule_todo_subtasks (
	id         TEXT PRIMARY KEY,
	todo_id    TEXT NOT NULL REFERENCES schedule_todos(id) ON DELETE CASCADE,
	title      TEXT NOT NULL,
	done       INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_todo_subtasks_todo ON schedule_todo_subtasks(todo_id, sort_order);

CREATE TABLE IF NOT EXISTS schedule_goals (
	id              TEXT PRIMARY KEY,
	parent_id       TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL,
	description     TEXT NOT NULL DEFAULT '',
	horizon         TEXT NOT NULL DEFAULT 'short',
	status          TEXT NOT NULL DEFAULT 'active',
	priority        INTEGER NOT NULL DEFAULT 2,
	target_date     DATETIME,
	progress_mode   TEXT NOT NULL DEFAULT 'auto',
	manual_progress INTEGER NOT NULL DEFAULT 0,
	color           TEXT NOT NULL DEFAULT '',
	project_id      TEXT NOT NULL DEFAULT '',
	note_id         TEXT NOT NULL DEFAULT '',
	sort_order      INTEGER NOT NULL DEFAULT 0,
	completed_at    DATETIME,
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_goals_parent ON schedule_goals(parent_id);
CREATE INDEX IF NOT EXISTS idx_schedule_goals_status ON schedule_goals(status);

CREATE TABLE IF NOT EXISTS schedule_daily_plans (
	id                    TEXT PRIMARY KEY,
	plan_date             TEXT NOT NULL UNIQUE,
	status                TEXT NOT NULL DEFAULT 'draft',
	summary               TEXT NOT NULL DEFAULT '',
	focus_note            TEXT NOT NULL DEFAULT '',
	items_json            TEXT NOT NULL DEFAULT '[]',
	goal_suggestions_json TEXT NOT NULL DEFAULT '[]',
	sources_used_json     TEXT NOT NULL DEFAULT '[]',
	model                 TEXT NOT NULL DEFAULT '',
	generated_at          DATETIME NOT NULL,
	created_at            DATETIME NOT NULL,
	updated_at            DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_daily_plans_date ON schedule_daily_plans(plan_date DESC);

CREATE TABLE IF NOT EXISTS schedule_note_digests (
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
CREATE INDEX IF NOT EXISTS idx_schedule_note_digests_updated ON schedule_note_digests(note_updated_at DESC);

CREATE TABLE IF NOT EXISTS schedule_kv (
	key        TEXT PRIMARY KEY,
	value_json TEXT NOT NULL DEFAULT '',
	sealed     TEXT NOT NULL DEFAULT '',
	local_only INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);
`,
		},
		{
			Version: 2,
			UpSQL: `
-- Direct jump targets carried by a todo (e.g. multiple practice problems, RSS articles,
-- collect items, codelab repos, or links adopted from 今日规划 / WhatNow). Synced with todo.
ALTER TABLE schedule_todos ADD COLUMN targets_json TEXT NOT NULL DEFAULT '[]';
`,
		},
	}
}

// Migrations returns the module-isolated SQLite migrations for `schedule`.
func Migrations() []module.Migration { return scheduleMigrations() }

// Migrations implements module.Migrator so workbench.App.Register automatically provisions
// all `schedule_*` tables and tracks their version in `_module_schema_versions`.
func (m *Module) Migrations() []module.Migration {
	return scheduleMigrations()
}

type rowScanner interface {
	Scan(dest ...any) error
}

type rowExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// Store aliases scheduleStore so hosts and tests can access schedule persistence directly.
type Store = scheduleStore

// NewStore creates a schedule Store backed by the given Workbench kernel Store.
func NewStore(wb *wbstore.Store) *Store {
	return newScheduleStore(wb)
}

// scheduleStore wraps the pure Workbench Kernel Store with schedule-scoped queries and sync hooks.
type scheduleStore struct {
	wb        *wbstore.Store
	checkNote func(id string) error
	checkProj func(id string) error
}

func newScheduleStore(wb *wbstore.Store) *scheduleStore {
	return &scheduleStore{wb: wb}
}

func (s *scheduleStore) db() *sql.DB      { return s.wb.DB() }
func (s *scheduleStore) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *scheduleStore) ensureHolidayCacheTable() error {
	_, err := s.cacheDB().Exec(`CREATE TABLE IF NOT EXISTS schedule_holidays (
	year       INTEGER PRIMARY KEY,
	raw_json   TEXT NOT NULL DEFAULT '',
	fetched_at INTEGER NOT NULL DEFAULT 0
)`)
	return err
}

func (s *scheduleStore) recordSync(mod, entityType, entityID string, deleted bool) {
	if s.wb != nil {
		_ = s.wb.RecordSyncChange(mod, entityType, entityID, deleted)
	}
}

func syncUUID5(parts ...string) string {
	return wbstore.SyncDeterministicUUID5(parts...)
}

// TodoRepeatNextID returns a deterministic UUIDv5 for the next occurrence of a completed repeating todo,
// matching flagship Dashbord's canonical ("todo-repeat", id, unix) formula for 100% wire compatibility.
func TodoRepeatNextID(completedID string, nextDueUnix int64) string {
	return syncUUID5("todo-repeat", completedID, fmt.Sprintf("%d", nextDueUnix))
}

// TodoRepeatSubtaskID returns a deterministic UUIDv5 for a subtask cloned onto the next repeating todo cycle.
func TodoRepeatSubtaskID(nextTodoID, prevSubtaskID string, idx int) string {
	return syncUUID5("todo-repeat-sub", nextTodoID, prevSubtaskID, fmt.Sprintf("%d", idx))
}

func nullID(v string) any {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return v
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func sqlNullTime(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time.UTC()
	return &t
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.UTC().Equal(b.UTC())
}

func (s *scheduleStore) getAppSettingJSON(key string, sealed bool, dst any) (bool, error) {
	if s.wb != nil {
		var raw string
		var ok bool
		var err error
		if sealed {
			raw, ok, err = s.wb.GetSealedSetting(key)
		} else {
			raw, ok, err = s.wb.GetSetting(key)
		}
		if err != nil {
			return false, err
		}
		if ok && strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), dst); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	if sealed {
		return s.getEncryptedKV(key, dst)
	}
	return s.getKVJSON(key, dst)
}

func (s *scheduleStore) putAppSettingJSON(key string, val any, sealed bool, syncPref bool) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	if s.wb != nil {
		if syncPref {
			return s.wb.PutPrefSetting(key, string(raw), sealed)
		}
		if sealed {
			return s.wb.SyncPutSealedSetting(key, string(raw))
		}
		return s.wb.SyncPutSetting(key, string(raw))
	}
	if sealed {
		return s.putEncryptedKV(key, val)
	}
	return s.putKVJSON(key, val, !syncPref)
}

func (s *scheduleStore) getKVJSON(key string, dst any) (bool, error) {
	var raw string
	err := s.db().QueryRow(`SELECT value_json FROM schedule_kv WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || strings.TrimSpace(raw) == "" {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *scheduleStore) putKVJSON(key string, val any, localOnly bool) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	locInt := 0
	if localOnly {
		locInt = 1
	}
	_, err = s.db().Exec(`
		INSERT INTO schedule_kv (key, value_json, sealed, local_only, updated_at)
		VALUES (?, ?, '', ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value_json = excluded.value_json,
			sealed = '',
			local_only = excluded.local_only,
			updated_at = excluded.updated_at
	`, key, string(raw), locInt, time.Now().UTC())
	return err
}

func (s *scheduleStore) getEncryptedKV(key string, dst any) (bool, error) {
	var raw, sealed string
	err := s.db().QueryRow(`SELECT value_json, sealed FROM schedule_kv WHERE key = ?`, key).Scan(&raw, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	payload := raw
	if sealed != "" && s.wb != nil && s.wb.Cipher() != nil {
		dec, derr := s.wb.Cipher().Decrypt(sealed)
		if derr != nil {
			return false, derr
		}
		payload = dec
	}
	if strings.TrimSpace(payload) == "" {
		return false, nil
	}
	if err := json.Unmarshal([]byte(payload), dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *scheduleStore) putEncryptedKV(key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	valueJSON := string(raw)
	sealed := ""
	if s.wb != nil && s.wb.Cipher() != nil {
		enc, eerr := s.wb.Cipher().Encrypt(valueJSON)
		if eerr != nil {
			return eerr
		}
		sealed = enc
		valueJSON = ""
	}
	_, err = s.db().Exec(`
		INSERT INTO schedule_kv (key, value_json, sealed, local_only, updated_at)
		VALUES (?, ?, ?, 0, ?)
		ON CONFLICT(key) DO UPDATE SET
			value_json = excluded.value_json,
			sealed = excluded.sealed,
			updated_at = excluded.updated_at
	`, key, valueJSON, sealed, time.Now().UTC())
	return err
}
