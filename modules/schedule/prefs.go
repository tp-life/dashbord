package schedule

import (
	"encoding/json"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// Orders of the schedule items among the "preferences" items: their positions in the former
// host-written adapter, so exported records keep their order and bytes.
const (
	PrefOrderScheduleSettings = 100
	PrefOrderPlannerSettings  = 110
	PrefOrderAIUserProfile    = 120
)

// PrefSpecs implements syncer.PrefProvider: schedule's settings sync inside the shared
// "preferences" module.
func (m *Module) PrefSpecs() []syncer.PrefEntitySpec { return m.st.PrefSpecs() }

// PrefSpecs returns the schedule items of the "preferences" module, each exported once its
// app_settings row exists: schedule_settings, planner_settings (NoteUnlockPassword guarded by
// sync_credentials) and ai_user_profile.
func (s *scheduleStore) PrefSpecs() []syncer.PrefEntitySpec {
	return []syncer.PrefEntitySpec{
		s.prefSingleton("schedule_settings", "日程设置", "schedule_settings", PrefOrderScheduleSettings,
			func(syncer.ExportOpts) (any, error) {
				cfg, err := s.GetScheduleSettings()
				if err != nil {
					return nil, err
				}
				return cfg, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				cfg := DefaultScheduleSettings()
				if err := json.Unmarshal(raw, &cfg); err != nil {
					return err
				}
				return s.SyncSaveScheduleSettings(cfg)
			}),
		s.prefSingleton("planner_settings", "每日规划设置", "planner_settings", PrefOrderPlannerSettings,
			func(opts syncer.ExportOpts) (any, error) {
				ps, err := s.GetPlannerSettings()
				if err != nil {
					return nil, err
				}
				p := plannerSettingsPrefPayload{
					AutoDailyEnabled: ps.AutoDailyEnabled, AutoDailyHour: ps.AutoDailyHour, AutoDailyMinute: ps.AutoDailyMinute,
					MaxDailyFocus: ps.MaxDailyFocus, WorkdayHours: ps.WorkdayHours, WeekendHours: ps.WeekendHours,
					Sources: ps.Sources, NoteDigestRecentDays: ps.NoteDigestRecentDays, NoteDigestBatchSize: ps.NoteDigestBatchSize,
					NoteDigestMaxChars: ps.NoteDigestMaxChars,
				}
				if opts.IncludeCredentials {
					p.NoteUnlockPassword = ps.NoteUnlockPassword
					p.HasSecrets = true
				}
				return p, nil
			},
			func(raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p plannerSettingsPrefPayload
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				return s.SyncSavePlannerSettings(PlannerSettings{
					AutoDailyEnabled: p.AutoDailyEnabled, AutoDailyHour: p.AutoDailyHour, AutoDailyMinute: p.AutoDailyMinute,
					MaxDailyFocus: p.MaxDailyFocus, WorkdayHours: p.WorkdayHours, WeekendHours: p.WeekendHours,
					Sources: p.Sources, NoteDigestRecentDays: p.NoteDigestRecentDays, NoteDigestBatchSize: p.NoteDigestBatchSize,
					NoteDigestMaxChars: p.NoteDigestMaxChars, NoteUnlockPassword: p.NoteUnlockPassword,
				}, opts.IncludeCredentials && p.HasSecrets)
			}),
		s.prefSingleton("ai_user_profile", "AI 个人日常画像", "ai_user_profile", PrefOrderAIUserProfile,
			func(opts syncer.ExportOpts) (any, error) {
				prof, err := s.GetAIUserProfile()
				if err != nil {
					return nil, err
				}
				content := prof.Content
				entries := prof.Entries
				// A8 同步隐私保护：待重建画像可能含已撤权或加锁片段，仅导出用户手写固定偏好段与用户自建记忆。
				if prof.NeedsRebuild {
					content = extractFixedPrefsSection(prof.Content)
					var safe []MemoryEntry
					for _, e := range prof.Entries {
						if e.Source == "user" {
							safe = append(safe, e)
						}
					}
					entries = safe
				}
				_ = opts
				return aiUserProfilePrefPayload{
					Content: content, Entries: entries, NeedsRebuild: prof.NeedsRebuild, DigestedCount: prof.DigestedCount,
					UpdatedAt: prof.UpdatedAt.UTC().Truncate(time.Second),
				}, nil
			},
			func(raw json.RawMessage, _ syncer.ApplyOpts) error {
				var p aiUserProfilePrefPayload
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				return s.SyncSaveAIUserProfile(AIUserProfile{
					Content: p.Content, Entries: p.Entries, NeedsRebuild: p.NeedsRebuild, DigestedCount: p.DigestedCount, UpdatedAt: p.UpdatedAt,
				})
			}),
	}
}

// prefSingleton builds a "pref" spec that exports only once the app_settings row settingKey exists.
func (s *scheduleStore) prefSingleton(id, label, settingKey string, order int, export func(syncer.ExportOpts) (any, error), apply func(json.RawMessage, syncer.ApplyOpts) error) syncer.PrefEntitySpec {
	return syncer.PrefEntitySpec{
		ID: id, Label: label, Order: order,
		Export: func(opts syncer.ExportOpts) (any, bool, error) {
			if s.wb == nil {
				return nil, false, nil
			}
			if ok, _ := s.wb.HasSetting(settingKey); !ok {
				return nil, false, nil
			}
			p, err := export(opts)
			if err != nil || p == nil {
				return nil, false, err
			}
			return p, true, nil
		},
		Apply: func(raw json.RawMessage, opts syncer.ApplyOpts) (bool, error) {
			err := apply(raw, opts)
			return err == nil, err
		},
	}
}

// Wire payloads (field order is part of their bytes).
type plannerSettingsPrefPayload struct {
	AutoDailyEnabled     bool           `json:"auto_daily_enabled"`
	AutoDailyHour        int            `json:"auto_daily_hour"`
	AutoDailyMinute      int            `json:"auto_daily_minute"`
	MaxDailyFocus        int            `json:"max_daily_focus"`
	WorkdayHours         float64        `json:"workday_hours"`
	WeekendHours         float64        `json:"weekend_hours"`
	Sources              PlannerSources `json:"sources"`
	NoteDigestRecentDays int            `json:"note_digest_recent_days"`
	NoteDigestBatchSize  int            `json:"note_digest_batch_size"`
	NoteDigestMaxChars   int            `json:"note_digest_max_chars"`
	NoteUnlockPassword   string         `json:"note_unlock_password,omitempty"`
	HasSecrets           bool           `json:"has_secrets,omitempty"`
}

type aiUserProfilePrefPayload struct {
	Content       string        `json:"content"`
	Entries       []MemoryEntry `json:"entries,omitempty"`
	NeedsRebuild  bool          `json:"needs_rebuild,omitempty"`
	DigestedCount int           `json:"digested_count,omitempty"`
	UpdatedAt     time.Time     `json:"updated_at"`
}
