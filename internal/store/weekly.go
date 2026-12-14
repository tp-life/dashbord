package store

import (
	"strings"
)

const (
	weeklyReviewSettingsKey      = "weekly_review"
	weeklyReviewLocalSettingsKey = "weekly_review_local" // machine-local device auto-gen flag & non-note fallback cache
)

// WeeklyReviewSettings holds portable weekly review preferences (synced via preferences module).
type WeeklyReviewSettings struct {
	AutoEnabled  bool     `json:"auto_enabled"`
	Weekday      int      `json:"weekday"` // 0=Sunday .. 6=Saturday
	Hour         int      `json:"hour"`    // 0..23
	Minute       int      `json:"minute"`  // 0..59
	Modules      []string `json:"modules"` // empty means all enabled modules
	ParentNoteID string   `json:"parent_note_id,omitempty"`
}

type CachedWeeklyReport struct {
	Week        string   `json:"week"`
	NoteID      string   `json:"note_id,omitempty"`
	Overview    string   `json:"overview"`
	NextSteps   []string `json:"next_steps"`
	Markdown    string   `json:"markdown"`
	GeneratedAt int64    `json:"generated_at"`
}

// WeeklyReviewLocal holds machine-local scheduling & fallback cache (NEVER synced).
type WeeklyReviewLocal struct {
	AutoGenOnThisDevice bool                          `json:"auto_gen_on_this_device"`
	LastAutoWeek        string                        `json:"last_auto_week,omitempty"`
	LastReport          *CachedWeeklyReport           `json:"last_report,omitempty"`
	Reports             map[string]CachedWeeklyReport `json:"reports,omitempty"`
}

func WeeklyReviewRootID() string {
	return SyncDeterministicUUID5("weekly-review", "root")
}

func WeeklyReviewNoteID(isoWeek string) string {
	return SyncDeterministicUUID5("weekly-review", strings.TrimSpace(isoWeek))
}

func DefaultWeeklyReviewSettings() WeeklyReviewSettings {
	return WeeklyReviewSettings{
		AutoEnabled: true,
		Weekday:     0, // Sunday
		Hour:        21,
		Minute:      0,
		Modules:     []string{},
	}
}

func (s *Store) GetWeeklyReviewSettings() (WeeklyReviewSettings, error) {
	cfg := DefaultWeeklyReviewSettings()
	ok, err := s.GetAppSettingJSON(weeklyReviewSettingsKey, &cfg)
	if err != nil || !ok {
		return DefaultWeeklyReviewSettings(), err
	}
	if cfg.Weekday < 0 || cfg.Weekday > 6 {
		cfg.Weekday = 0
	}
	if cfg.Hour < 0 || cfg.Hour > 23 {
		cfg.Hour = 21
	}
	if cfg.Minute < 0 || cfg.Minute > 59 {
		cfg.Minute = 0
	}
	if cfg.Modules == nil {
		cfg.Modules = []string{}
	}
	return cfg, nil
}

func (s *Store) SaveWeeklyReviewSettings(cfg WeeklyReviewSettings) error {
	if err := s.SyncSaveWeeklyReviewSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "weekly_review", false)
	return nil
}

func (s *Store) SyncSaveWeeklyReviewSettings(cfg WeeklyReviewSettings) error {
	if cfg.Weekday < 0 || cfg.Weekday > 6 {
		cfg.Weekday = 0
	}
	if cfg.Hour < 0 || cfg.Hour > 23 {
		cfg.Hour = 21
	}
	if cfg.Minute < 0 || cfg.Minute > 59 {
		cfg.Minute = 0
	}
	if cfg.Modules == nil {
		cfg.Modules = []string{}
	}
	return s.SaveAppSettingJSON(weeklyReviewSettingsKey, cfg)
}

func (s *Store) GetWeeklyReviewLocal() (WeeklyReviewLocal, error) {
	loc := WeeklyReviewLocal{AutoGenOnThisDevice: true}
	ok, err := s.GetAppSettingJSON(weeklyReviewLocalSettingsKey, &loc)
	if err != nil || !ok {
		return WeeklyReviewLocal{AutoGenOnThisDevice: true}, err
	}
	return loc, nil
}

func (s *Store) SaveWeeklyReviewLocal(loc WeeklyReviewLocal) error {
	// Strictly machine-local: NEVER calls RecordSyncChange!
	return s.SaveAppSettingJSON(weeklyReviewLocalSettingsKey, loc)
}
