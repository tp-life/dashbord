package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Repeat rules of a schedule event.
const (
	RepeatNone     = "none"
	RepeatDaily    = "daily"
	RepeatWeekdays = "weekdays" // Monday to Friday
	RepeatWorkdays = "workdays" // legal workdays of China: holidays off, make-up days on
	RepeatWeekly   = "weekly"
	RepeatMonthly  = "monthly"
	RepeatYearly   = "yearly"
)

var validRepeat = map[string]bool{RepeatNone: true, RepeatDaily: true, RepeatWeekdays: true, RepeatWorkdays: true, RepeatWeekly: true, RepeatMonthly: true, RepeatYearly: true}

// NoReminder disables the reminder of an event.
const NoReminder = -1

// ScheduleEvent is a calendar entry. Repeating events describe their first occurrence; later
// occurrences are expanded in the panel's local time zone.
type ScheduleEvent struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	StartAt     time.Time `json:"start_at"`
	EndAt       time.Time `json:"end_at"`
	AllDay      bool      `json:"all_day"`
	Location    string    `json:"location"`
	// RemindMinutes is how long before the start to remind (0 = at the start, NoReminder = never).
	RemindMinutes int        `json:"remind_minutes"`
	Repeat        string     `json:"repeat"`
	RepeatUntil   *time.Time `json:"repeat_until,omitempty"`
	// RepeatInterval repeats every N units; RepeatDays (weekly) are ISO weekdays, empty = the start's.
	RepeatInterval int   `json:"repeat_interval"`
	RepeatDays     []int `json:"repeat_days"`
	// ExDates are the local dates ("2006-01-02") whose occurrence is skipped.
	ExDates []string `json:"exdates"`
	// SeriesID and OccurrenceDate are set on an event that replaces one occurrence of a series.
	SeriesID       string `json:"series_id,omitempty"`
	OccurrenceDate string `json:"occurrence_date,omitempty"`
	NoteID         string `json:"note_id"`
	ProjectID      string `json:"project_id"`
	// RemindedAt is the start of the latest occurrence a reminder was sent for.
	RemindedAt *time.Time `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Rule returns the event's repeat rule.
func (e *ScheduleEvent) Rule() RepeatRule {
	return RepeatRule{Repeat: e.Repeat, Interval: e.RepeatInterval, Days: e.RepeatDays}
}

func (s *Store) migrateSchedule() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schedule_events (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	start_at DATETIME NOT NULL,
	end_at DATETIME NOT NULL,
	all_day INTEGER NOT NULL DEFAULT 0,
	location TEXT NOT NULL DEFAULT '',
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	reminded_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	project_id TEXT
);
CREATE INDEX IF NOT EXISTS idx_schedule_start ON schedule_events(start_at);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_events", "project_id", "TEXT"); err != nil {
		return err
	}
	if err := s.migrateWeakenScheduleFKs(); err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"repeat_interval", "INTEGER NOT NULL DEFAULT 1"},
		{"repeat_days", "TEXT NOT NULL DEFAULT ''"},
		{"exdates_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"series_id", "TEXT NOT NULL DEFAULT ''"},
		{"occurrence_date", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("schedule_events", c[0], c[1]); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_schedule_series ON schedule_events(series_id)`); err != nil {
		return err
	}
	if err := s.migrateScheduleSnoozes(); err != nil {
		return err
	}
	return s.migrateScheduleTodos()
}

// migrateWeakenScheduleFKs removes cross-module hard foreign keys (notes, projects) on schedule_events
// so syncing "schedule" independently of "notes"/"projects" never fails SQLite FK checks.
func (s *Store) migrateWeakenScheduleFKs() error {
	var tableSQL string
	err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='schedule_events'`).Scan(&tableSQL)
	if err != nil || !strings.Contains(tableSQL, "REFERENCES") {
		return nil
	}
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = s.db.Exec(`PRAGMA foreign_keys = ON`) }()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`
CREATE TABLE schedule_events_new (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	start_at DATETIME NOT NULL,
	end_at DATETIME NOT NULL,
	all_day INTEGER NOT NULL DEFAULT 0,
	location TEXT NOT NULL DEFAULT '',
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	reminded_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	project_id TEXT
);
INSERT INTO schedule_events_new (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, reminded_at, created_at, updated_at, project_id)
SELECT id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, reminded_at, created_at, updated_at, project_id FROM schedule_events;
DROP TABLE schedule_events;
ALTER TABLE schedule_events_new RENAME TO schedule_events;
CREATE INDEX IF NOT EXISTS idx_schedule_start ON schedule_events(start_at);
`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

const eventCols = `id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, COALESCE(note_id, ''), reminded_at, created_at, updated_at, COALESCE(project_id, ''), repeat_interval, repeat_days, exdates_json, series_id, occurrence_date`

func scanEvent(r rowScanner) (ScheduleEvent, error) {
	var e ScheduleEvent
	var until, reminded sql.NullTime
	var days, exdates string
	if err := r.Scan(&e.ID, &e.Title, &e.Description, &e.StartAt, &e.EndAt, &e.AllDay, &e.Location, &e.RemindMinutes, &e.Repeat, &until, &e.NoteID, &reminded, &e.CreatedAt, &e.UpdatedAt, &e.ProjectID, &e.RepeatInterval, &days, &exdates, &e.SeriesID, &e.OccurrenceDate); err != nil {
		return e, err
	}
	e.RepeatDays, e.ExDates = parseRepeatDays(days), parseExDates(exdates)
	if until.Valid {
		v := until.Time
		e.RepeatUntil = &v
	}
	if reminded.Valid {
		v := reminded.Time
		e.RemindedAt = &v
	}
	return e, nil
}

// ListScheduleEvents returns every event ordered by start.
func (s *Store) ListScheduleEvents() ([]ScheduleEvent, error) {
	rows, err := s.db.Query(`SELECT ` + eventCols + ` FROM schedule_events ORDER BY start_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduleEvent{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetScheduleEvent returns one event.
func (s *Store) GetScheduleEvent(id string) (*ScheduleEvent, error) {
	e, err := scanEvent(s.db.QueryRow(`SELECT `+eventCols+` FROM schedule_events WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) validateEvent(e *ScheduleEvent, old *ScheduleEvent) error {
	e.Title = strings.TrimSpace(e.Title)
	if e.Title == "" {
		return errors.New("请填写日程标题")
	}
	if len([]rune(e.Title)) > 300 {
		return errors.New("标题不能超过 300 个字符")
	}
	if len([]rune(e.Description)) > 20000 {
		return errors.New("说明过长")
	}
	if e.StartAt.IsZero() {
		return errors.New("请填写开始时间")
	}
	if e.EndAt.IsZero() || e.EndAt.Before(e.StartAt) {
		e.EndAt = e.StartAt
	}
	if e.Repeat == "" {
		e.Repeat = RepeatNone
	}
	if !validRepeat[e.Repeat] {
		return fmt.Errorf("不支持的重复规则: %s", e.Repeat)
	}
	if e.Repeat == RepeatNone {
		e.RepeatUntil, e.ExDates = nil, nil
	}
	if err := normalizeRepeat(e.Repeat, &e.RepeatInterval, &e.RepeatDays); err != nil {
		return err
	}
	e.ExDates = normalizeExDates(e.ExDates)
	if e.RemindMinutes < NoReminder || e.RemindMinutes > 60*24*30 {
		return errors.New("提醒时间应在开始前 30 天以内")
	}
	// Weak cross-module references: validate when newly assigned or changed, while allowing
	// existing synced/dangling IDs to remain untouched on update.
	if e.NoteID != "" && (old == nil || e.NoteID != old.NoteID) {
		if _, err := s.GetNote(e.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	if e.ProjectID != "" && (old == nil || e.ProjectID != old.ProjectID) {
		if _, err := s.GetProject(e.ProjectID); err != nil {
			return errors.New("关联的项目不存在")
		}
	}
	e.StartAt, e.EndAt = e.StartAt.UTC(), e.EndAt.UTC()
	if e.RepeatUntil != nil {
		u := e.RepeatUntil.UTC()
		e.RepeatUntil = &u
	}
	return nil
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

// CreateScheduleEvent stores e and returns it with ID and timestamps set.
func (s *Store) CreateScheduleEvent(e ScheduleEvent) (*ScheduleEvent, error) {
	if err := s.validateEvent(&e, nil); err != nil {
		return nil, err
	}
	e.ID = uuid.NewString()
	now := time.Now().UTC()
	e.CreatedAt, e.UpdatedAt = now, now
	e.RemindedAt = nil
	e.SeriesID, e.OccurrenceDate = "", ""
	if _, err := s.db.Exec(upsertEventSQL, upsertEventArgs(e)...); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "event", e.ID, false)
	return &e, nil
}

// UpdateScheduleEvent replaces the editable fields of an event. Changing the time or the
// reminder re-arms reminders that have not happened yet.
func (s *Store) UpdateScheduleEvent(id string, e ScheduleEvent) (*ScheduleEvent, error) {
	old, err := s.GetScheduleEvent(id)
	if err != nil {
		return nil, err
	}
	if err := s.validateEvent(&e, old); err != nil {
		return nil, err
	}
	e.ID, e.CreatedAt, e.UpdatedAt = id, old.CreatedAt, time.Now().UTC()
	e.RemindedAt = old.RemindedAt
	e.SeriesID, e.OccurrenceDate = old.SeriesID, old.OccurrenceDate
	if !e.StartAt.Equal(old.StartAt) || e.RemindMinutes != old.RemindMinutes || e.Repeat != old.Repeat {
		e.RemindedAt = nil
	}
	_, err = s.db.Exec(`UPDATE schedule_events SET title=?, description=?, start_at=?, end_at=?, all_day=?, location=?, remind_minutes=?, repeat=?, repeat_until=?, note_id=?, project_id=?, reminded_at=?, updated_at=?, repeat_interval=?, repeat_days=?, exdates_json=? WHERE id=?`,
		e.Title, e.Description, e.StartAt, e.EndAt, e.AllDay, e.Location, e.RemindMinutes, e.Repeat, timeArg(e.RepeatUntil), nullID(e.NoteID), nullID(e.ProjectID), timeArg(e.RemindedAt), e.UpdatedAt, e.RepeatInterval, formatRepeatDays(e.RepeatDays), marshalExDates(e.ExDates), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "event", id, false)
	return &e, nil
}

// DeleteScheduleEvent removes an event with all its occurrences, including the replaced ones.
func (s *Store) DeleteScheduleEvent(id string) error {
	replaced, err := s.ListSeriesEvents(id)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`DELETE FROM schedule_events WHERE id=? OR series_id=?`, id, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModSchedule, "event", id, true)
	for _, r := range replaced {
		s.RecordSyncChange(SyncModSchedule, "event", r.ID, true)
	}
	return nil
}

// SyncUpsertScheduleEvent inserts or updates an event from sync/restore without emitting to outbox
// and without requiring cross-module note_id / project_id targets to exist locally.
func (s *Store) SyncUpsertScheduleEvent(e ScheduleEvent) error {
	if e.Repeat == "" {
		e.Repeat = RepeatNone
	}
	now := time.Now().UTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	if e.UpdatedAt.IsZero() {
		e.UpdatedAt = now
	}
	if e.RepeatInterval < 1 {
		e.RepeatInterval = 1
	}
	_, err := s.db.Exec(upsertEventSQL, upsertEventArgs(e)...)
	return err
}

// upsertEventSQL re-arms the reminder when the time, lead or rule changed.
const upsertEventSQL = `
INSERT INTO schedule_events (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, project_id, created_at, updated_at, repeat_interval, repeat_days, exdates_json, series_id, occurrence_date)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	title=excluded.title, description=excluded.description, start_at=excluded.start_at, end_at=excluded.end_at,
	all_day=excluded.all_day, location=excluded.location, remind_minutes=excluded.remind_minutes,
	repeat=excluded.repeat, repeat_until=excluded.repeat_until, note_id=excluded.note_id,
	project_id=excluded.project_id, updated_at=excluded.updated_at, repeat_interval=excluded.repeat_interval,
	repeat_days=excluded.repeat_days, exdates_json=excluded.exdates_json, series_id=excluded.series_id,
	occurrence_date=excluded.occurrence_date,
	reminded_at=CASE WHEN start_at IS NOT excluded.start_at OR remind_minutes != excluded.remind_minutes OR repeat != excluded.repeat THEN NULL ELSE reminded_at END`

func upsertEventArgs(e ScheduleEvent) []any {
	return []any{
		e.ID, e.Title, e.Description, e.StartAt.UTC(), e.EndAt.UTC(), e.AllDay, e.Location, e.RemindMinutes, e.Repeat,
		timeArg(e.RepeatUntil), nullID(e.NoteID), nullID(e.ProjectID), e.CreatedAt.UTC(), e.UpdatedAt.UTC(),
		e.RepeatInterval, formatRepeatDays(e.RepeatDays), marshalExDates(e.ExDates), e.SeriesID, e.OccurrenceDate,
	}
}

// SyncDeleteScheduleEvent deletes an event from sync without emitting to outbox.
func (s *Store) SyncDeleteScheduleEvent(id string) error {
	_, err := s.db.Exec(`DELETE FROM schedule_events WHERE id=?`, id)
	return err
}

// SetEventReminded records that the occurrence starting at occ has been reminded.
func (s *Store) SetEventReminded(id string, occ time.Time) error {
	_, err := s.db.Exec(`UPDATE schedule_events SET reminded_at=? WHERE id=?`, occ.UTC(), id)
	return err
}

// scheduleLastCheckKey holds when reminders were last checked on this machine. Runtime state of the
// local reminder loop, strictly machine-local: never synced (AGENTS.md §1.1, option 3).
const scheduleLastCheckKey = "schedule_last_check"

// ScheduleLastCheck returns when reminders were last checked (zero when never).
func (s *Store) ScheduleLastCheck() time.Time {
	var at time.Time
	if ok, err := s.GetAppSettingJSON(scheduleLastCheckKey, &at); err != nil || !ok {
		return time.Time{}
	}
	return at
}

func (s *Store) SaveScheduleLastCheck(at time.Time) error {
	return s.SaveAppSettingJSON(scheduleLastCheckKey, at.UTC())
}
