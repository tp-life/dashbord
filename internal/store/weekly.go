// 周报偏好由宿主持久化。用户选择走原有 preferences，本机运行记录和调度状态排除同步及按模块备份。
package store

import (
	"context"
	"time"

	"dashbord/internal/weekly/preferences"
)

const (
	weeklyReviewSettingsKey      = "weekly_review"
	weeklyReviewLocalSettingsKey = "weekly_review_local"
)

// 兼容旧宿主和同步适配器对周报偏好的命名，不把旗舰存储依赖带回回顾模块。
type WeeklyReviewSettings = preferences.WeeklyReviewSettings
type WeeklyReviewLocal = preferences.WeeklyReviewLocal
type CachedWeeklyReport = preferences.CachedWeeklyReport

// WeeklyReviewRootID 无参数，返回历史目录标识，无错误。
func WeeklyReviewRootID() string { return preferences.WeeklyReviewRootID() }

// WeeklyReviewNoteID 接收 isoWeek（string，周次），返回稳定标识，无错误。
func WeeklyReviewNoteID(isoWeek string) string { return preferences.WeeklyReviewNoteID(isoWeek) }

// DefaultWeeklyReviewSettings 无参数，返回默认周报配置，无错误。
func DefaultWeeklyReviewSettings() WeeklyReviewSettings {
	return preferences.DefaultWeeklyReviewSettings()
}

// ActivityCounts 接收 ctx（context.Context）、previous、from、to（time.Time，连续两期边界）。
// 返回本期和上期的活动数及数据库错误。单条只读聚合不持有写锁，不返回活动内容，也不受列表分页限制。
func (s *Store) ActivityCounts(ctx context.Context, previous, from, to time.Time) (int, int, error) {
	var current, last int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN at>=? THEN 1 END),COUNT(CASE WHEN at<? THEN 1 END)
        FROM activity WHERE at>=? AND at<?`, from.UTC(), from.UTC(), previous.UTC(), to.UTC()).Scan(&current, &last)
	return current, last, err
}

// GetWeeklyReviewSettings 无参数，返回本机可用设置和查询错误。单键读取无需加锁，未配置时使用默认值。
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

// SaveWeeklyReviewSettings 接收 cfg（WeeklyReviewSettings），返回持久化错误。单键写入成功后使用原有偏好自然键登记出站。
func (s *Store) SaveWeeklyReviewSettings(cfg WeeklyReviewSettings) error {
	if err := s.SyncSaveWeeklyReviewSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "weekly_review", false)
	return nil
}

// SyncSaveWeeklyReviewSettings 接收 cfg（WeeklyReviewSettings），返回写入错误。单键替换由数据库原子提交，远端合入不重复登记。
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

// GetWeeklyReviewLocal 无参数，返回本机调度快照和查询错误。独立读取不锁定后续写入。
func (s *Store) GetWeeklyReviewLocal() (WeeklyReviewLocal, error) {
	loc := WeeklyReviewLocal{AutoGenOnThisDevice: true}
	ok, err := s.GetAppSettingJSON(weeklyReviewLocalSettingsKey, &loc)
	if err != nil || !ok {
		return WeeklyReviewLocal{AutoGenOnThisDevice: true}, err
	}
	return loc, nil
}

// SaveWeeklyReviewLocal 接收 loc（WeeklyReviewLocal），返回本机写入错误。整份本机状态原子替换，调用方负责串行化读改写。
func (s *Store) SaveWeeklyReviewLocal(loc WeeklyReviewLocal) error {
	// 调度和本机报告不登记同步，避免把设备开关和临时正文带到其他设备。
	return s.SaveAppSettingJSON(weeklyReviewLocalSettingsKey, loc)
}
