package store

import (
	"errors"
	"time"
)

const scheduleSettingsKey = "schedule_settings"

// ScheduleSettings are the calendar preferences shared by all devices. Sync: part of the
// preferences module (entity "pref"/"schedule_settings").
type ScheduleSettings struct {
	// AllDayRemindMinute is the local minute of the day at which all-day items remind.
	AllDayRemindMinute int `json:"all_day_remind_minute"`
	// ShowLunar and ShowHolidays control what the week and month views add to each day.
	ShowLunar    bool `json:"show_lunar"`
	ShowHolidays bool `json:"show_holidays"`
}

func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{AllDayRemindMinute: 9 * 60, ShowLunar: true, ShowHolidays: true}
}

func (s *Store) GetScheduleSettings() (ScheduleSettings, error) {
	cfg := DefaultScheduleSettings()
	if ok, err := s.GetAppSettingJSON(scheduleSettingsKey, &cfg); err != nil || !ok {
		return DefaultScheduleSettings(), err
	}
	if cfg.AllDayRemindMinute < 0 || cfg.AllDayRemindMinute >= 24*60 {
		cfg.AllDayRemindMinute = DefaultScheduleSettings().AllDayRemindMinute
	}
	return cfg, nil
}

func (s *Store) SaveScheduleSettings(cfg ScheduleSettings) error {
	if cfg.AllDayRemindMinute < 0 || cfg.AllDayRemindMinute >= 24*60 {
		return errors.New("提醒时刻无效")
	}
	if err := s.SyncSaveScheduleSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", scheduleSettingsKey, false)
	return nil
}

// SyncSaveScheduleSettings persists settings from sync or restore without emitting to the outbox.
func (s *Store) SyncSaveScheduleSettings(cfg ScheduleSettings) error {
	return s.SaveAppSettingJSON(scheduleSettingsKey, cfg)
}

// ---------------------------------------------------------------- snoozed reminders

// Snooze is a reminder put off until FireAt. Not synced: every device delivers reminders on its
// own, so snoozing on one only concerns the copy that device showed.
type Snooze struct {
	ID string
	// Link of the reminder (module / tab / ref) and its summary identify the item.
	Module string
	Tab    string
	Ref    string
	Title  string
	// OccAt is the item's time when it was snoozed; a rescheduled item no longer reminds.
	OccAt  time.Time
	FireAt time.Time
}

func (s *Store) migrateScheduleSnoozes() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schedule_snoozes (
	id TEXT PRIMARY KEY,
	module TEXT NOT NULL,
	tab TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL,
	title TEXT NOT NULL,
	occ_at DATETIME NOT NULL,
	fire_at DATETIME NOT NULL
)`)
	return err
}

// SaveSnooze stores a snooze; snoozing the same occurrence again replaces the earlier time.
func (s *Store) SaveSnooze(z Snooze) error {
	id := SyncDeterministicUUID5("snooze", z.Module, z.Tab, z.Ref, z.Title)
	_, err := s.db.Exec(`INSERT INTO schedule_snoozes (id, module, tab, ref, title, occ_at, fire_at) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET occ_at=excluded.occ_at, fire_at=excluded.fire_at`,
		id, z.Module, z.Tab, z.Ref, z.Title, z.OccAt.UTC(), z.FireAt.UTC())
	return err
}

// TakeDueSnoozes removes and returns the snoozes due by now, oldest first.
func (s *Store) TakeDueSnoozes(now time.Time) ([]Snooze, error) {
	rows, err := s.db.Query(`DELETE FROM schedule_snoozes WHERE fire_at <= ? RETURNING id, module, tab, ref, title, occ_at, fire_at`, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Snooze
	for rows.Next() {
		var z Snooze
		if err := rows.Scan(&z.ID, &z.Module, &z.Tab, &z.Ref, &z.Title, &z.OccAt, &z.FireAt); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}
