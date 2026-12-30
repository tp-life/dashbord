package schedule

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ScheduleEvent is a calendar entry. Repeating events describe their first occurrence; later
// occurrences are expanded in the panel's local time zone.
type ScheduleEvent struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	AllDay         bool       `json:"all_day"`
	Location       string     `json:"location"`
	RemindMinutes  int        `json:"remind_minutes"`
	Repeat         string     `json:"repeat"`
	RepeatUntil    *time.Time `json:"repeat_until,omitempty"`
	RepeatInterval int        `json:"repeat_interval"`
	RepeatDays     []int      `json:"repeat_days"`
	ExDates        []string   `json:"exdates"`
	SeriesID       string     `json:"series_id,omitempty"`
	OccurrenceDate string     `json:"occurrence_date,omitempty"`
	NoteID         string         `json:"note_id"`
	ProjectID      string         `json:"project_id"`
	Busy           *bool          `json:"busy,omitempty"`
	EventTZ        string         `json:"event_tz,omitempty"`
	Reminders      []ReminderRule `json:"reminders,omitempty"`
	DeletedAt      *time.Time     `json:"deleted_at,omitempty"`
	DeleteBatchID  string         `json:"delete_batch_id,omitempty"`
	RemindedAt     *time.Time     `json:"-"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// IsBusy 返回日程事件是否占用可安排时间（定时日程默认忙碌，全天事项默认空闲，显式设置优先）。
func (e *ScheduleEvent) IsBusy() bool {
	if e.Busy != nil {
		return *e.Busy
	}
	return !e.AllDay
}

// Rule returns the event's repeat rule.
func (e *ScheduleEvent) Rule() RepeatRule {
	return RepeatRule{Repeat: e.Repeat, Interval: e.RepeatInterval, Days: e.RepeatDays}
}

const eventCols = `id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, COALESCE(note_id, ''), reminded_at, created_at, updated_at, COALESCE(project_id, ''), repeat_interval, repeat_days, exdates_json, series_id, occurrence_date, busy, event_tz, reminders_json, deleted_at, delete_batch_id`

func scanEvent(r rowScanner) (ScheduleEvent, error) {
	var e ScheduleEvent
	var until, reminded, deletedAt sql.NullTime
	var days, exdates, remindersJSON string
	var busyInt int
	if err := r.Scan(
		&e.ID, &e.Title, &e.Description, &e.StartAt, &e.EndAt, &e.AllDay, &e.Location,
		&e.RemindMinutes, &e.Repeat, &until, &e.NoteID, &reminded, &e.CreatedAt, &e.UpdatedAt,
		&e.ProjectID, &e.RepeatInterval, &days, &exdates, &e.SeriesID, &e.OccurrenceDate,
		&busyInt, &e.EventTZ, &remindersJSON, &deletedAt, &e.DeleteBatchID,
	); err != nil {
		return e, err
	}
	e.RepeatDays, e.ExDates = parseRepeatDays(days), parseExDates(exdates)
	e.Reminders = unmarshalRemindersJSON(remindersJSON)
	defaultBusy := !e.AllDay
	if (busyInt != 0) != defaultBusy {
		b := busyInt != 0
		e.Busy = &b
	}
	if until.Valid {
		v := until.Time
		e.RepeatUntil = &v
	}
	if reminded.Valid {
		v := reminded.Time
		e.RemindedAt = &v
	}
	e.DeletedAt = sqlNullTime(deletedAt)
	return e, nil
}

// ListScheduleEvents 无参数，返回未删除的日程或查询错误。单次游标读无需写锁。
func (s *scheduleStore) ListScheduleEvents() ([]ScheduleEvent, error) {
	return listLiveEvents(s.db())
}

// listLiveEvents 接收连接或事务，返回活动日程及读取错误。预约时用同一事务复查，避免并发写入穿透确认。
func listLiveEvents(db scheduleQueryer) ([]ScheduleEvent, error) {
	rows, err := db.Query(`SELECT ` + eventCols + ` FROM schedule_events WHERE deleted_at IS NULL ORDER BY start_at`)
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

// ListAllScheduleEventsForSync 返回包含回收站软删除在内的全部事件，供同步与整机备份导出。
func (s *scheduleStore) ListAllScheduleEventsForSync() ([]ScheduleEvent, error) {
	rows, err := s.db().Query(`SELECT ` + eventCols + ` FROM schedule_events ORDER BY start_at`)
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

func (s *scheduleStore) GetScheduleEvent(id string) (*ScheduleEvent, error) {
	e, err := scanEvent(s.db().QueryRow(`SELECT `+eventCols+` FROM schedule_events WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *scheduleStore) validateEvent(e *ScheduleEvent, old *ScheduleEvent) error {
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
	if e.NoteID != "" && (old == nil || e.NoteID != old.NoteID) && s.checkNote != nil {
		if err := s.checkNote(e.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	if e.ProjectID != "" && (old == nil || e.ProjectID != old.ProjectID) && s.checkProj != nil {
		if err := s.checkProj(e.ProjectID); err != nil {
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

const upsertEventSQL = `
INSERT INTO schedule_events (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, project_id, created_at, updated_at, repeat_interval, repeat_days, exdates_json, series_id, occurrence_date, busy, event_tz, reminders_json, deleted_at, delete_batch_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	title=excluded.title, description=excluded.description, start_at=excluded.start_at, end_at=excluded.end_at,
	all_day=excluded.all_day, location=excluded.location, remind_minutes=excluded.remind_minutes,
	repeat=excluded.repeat, repeat_until=excluded.repeat_until, note_id=excluded.note_id,
	project_id=excluded.project_id, updated_at=excluded.updated_at, repeat_interval=excluded.repeat_interval,
	repeat_days=excluded.repeat_days, exdates_json=excluded.exdates_json, series_id=excluded.series_id,
	occurrence_date=excluded.occurrence_date, busy=excluded.busy, event_tz=excluded.event_tz,
	reminders_json=excluded.reminders_json, deleted_at=excluded.deleted_at, delete_batch_id=excluded.delete_batch_id,
	reminded_at=CASE WHEN start_at IS NOT excluded.start_at OR remind_minutes != excluded.remind_minutes OR repeat != excluded.repeat THEN NULL ELSE reminded_at END`

func upsertEventArgs(e ScheduleEvent) []any {
	busyVal := 0
	if e.IsBusy() {
		busyVal = 1
	}
	return []any{
		e.ID, e.Title, e.Description, e.StartAt.UTC(), e.EndAt.UTC(), e.AllDay, e.Location, e.RemindMinutes, e.Repeat,
		timeArg(e.RepeatUntil), nullID(e.NoteID), nullID(e.ProjectID), e.CreatedAt.UTC(), e.UpdatedAt.UTC(),
		e.RepeatInterval, formatRepeatDays(e.RepeatDays), marshalExDates(e.ExDates), e.SeriesID, e.OccurrenceDate,
		busyVal, e.EventTZ, marshalRemindersJSON(e.Reminders), timeArg(e.DeletedAt), e.DeleteBatchID,
	}
}

func (s *scheduleStore) CreateScheduleEvent(e ScheduleEvent) (*ScheduleEvent, error) {
	if err := s.validateEvent(&e, nil); err != nil {
		return nil, err
	}
	e.ID = uuid.NewString()
	now := time.Now().UTC()
	e.CreatedAt, e.UpdatedAt = now, now
	e.RemindedAt = nil
	e.SeriesID, e.OccurrenceDate = "", ""
	if _, err := s.db().Exec(upsertEventSQL, upsertEventArgs(e)...); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "event", e.ID, false)
	return &e, nil
}

func (s *scheduleStore) UpdateScheduleEvent(id string, e ScheduleEvent) (*ScheduleEvent, error) {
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
	busyVal := 0
	if e.IsBusy() {
		busyVal = 1
	}
	_, err = s.db().Exec(`UPDATE schedule_events SET title=?, description=?, start_at=?, end_at=?, all_day=?, location=?, remind_minutes=?, repeat=?, repeat_until=?, note_id=?, project_id=?, reminded_at=?, updated_at=?, repeat_interval=?, repeat_days=?, exdates_json=?, busy=?, event_tz=?, reminders_json=? WHERE id=?`,
		e.Title, e.Description, e.StartAt, e.EndAt, e.AllDay, e.Location, e.RemindMinutes, e.Repeat, timeArg(e.RepeatUntil), nullID(e.NoteID), nullID(e.ProjectID), timeArg(e.RemindedAt), e.UpdatedAt, e.RepeatInterval, formatRepeatDays(e.RepeatDays), marshalExDates(e.ExDates), busyVal, e.EventTZ, marshalRemindersJSON(e.Reminders), id)
	if err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "event", id, false)
	return &e, nil
}

func (s *scheduleStore) DeleteScheduleEvent(id string) error {
	replaced, err := s.ListSeriesEvents(id)
	if err != nil {
		return err
	}
	res, err := s.db().Exec(`DELETE FROM schedule_events WHERE id=? OR series_id=?`, id, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.recordSync(SyncModSchedule, "event", id, true)
	for _, r := range replaced {
		s.recordSync(SyncModSchedule, "event", r.ID, true)
	}
	return nil
}

func (s *scheduleStore) SyncUpsertScheduleEvent(e ScheduleEvent) error {
	return syncUpsertScheduleEventExec(s.db(), e)
}

func syncUpsertScheduleEventExec(db rowExecer, e ScheduleEvent) error {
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
	_, err := db.Exec(upsertEventSQL, upsertEventArgs(e)...)
	return err
}

func (s *scheduleStore) SyncDeleteScheduleEvent(id string) error {
	return syncDeleteScheduleEventExec(s.db(), id)
}

func syncDeleteScheduleEventExec(db rowExecer, id string) error {
	_, err := db.Exec(`DELETE FROM schedule_events WHERE id=?`, id)
	return err
}

func (s *scheduleStore) SetEventReminded(id string, occ time.Time) error {
	_, err := s.db().Exec(`UPDATE schedule_events SET reminded_at=? WHERE id=?`, occ.UTC(), id)
	return err
}

// ---------------------------------------------------------------- Series editing (one / following)

func OccurrenceEventID(seriesID, date string) string {
	return syncUUID5("event-occurrence", seriesID, date)
}

func SplitSeriesID(seriesID, date string) string {
	return syncUUID5("event-split", seriesID, date)
}

var errNotRepeating = errors.New("该日程不是重复日程")

func (s *scheduleStore) repeatingEvent(id string) (*ScheduleEvent, error) {
	e, err := s.GetScheduleEvent(id)
	if err != nil {
		return nil, err
	}
	if e.Repeat == RepeatNone {
		return nil, errNotRepeating
	}
	return e, nil
}

func (s *scheduleStore) ListSeriesEvents(seriesID string) ([]ScheduleEvent, error) {
	rows, err := s.db().Query(`SELECT `+eventCols+` FROM schedule_events WHERE series_id=? ORDER BY start_at`, seriesID)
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

func (s *scheduleStore) SkipOccurrence(id, date string, repl *ScheduleEvent) (*ScheduleEvent, error) {
	cur, err := s.repeatingEvent(id)
	if err != nil {
		return nil, err
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, errors.New("日期无效")
	}
	now := time.Now().UTC()
	if repl != nil {
		repl.Repeat, repl.RepeatUntil, repl.ExDates = RepeatNone, nil, nil
		if err := s.validateEvent(repl, cur); err != nil {
			return nil, err
		}
		repl.ID, repl.SeriesID, repl.OccurrenceDate = OccurrenceEventID(id, date), id, date
		repl.CreatedAt, repl.UpdatedAt, repl.RemindedAt = cur.CreatedAt, now, nil
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE schedule_events SET exdates_json=?, updated_at=? WHERE id=?`, marshalExDates(append(cur.ExDates, date)), now, id); err != nil {
		return nil, err
	}
	if repl != nil {
		if _, err := tx.Exec(upsertEventSQL, upsertEventArgs(*repl)...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "event", id, false)
	if repl == nil {
		return s.GetScheduleEvent(id)
	}
	s.recordSync(SyncModSchedule, "event", repl.ID, false)
	return s.GetScheduleEvent(repl.ID)
}

func (s *scheduleStore) SplitSeries(id, date string, dayStart time.Time, next *ScheduleEvent) (*ScheduleEvent, error) {
	cur, err := s.repeatingEvent(id)
	if err != nil {
		return nil, err
	}
	var before, after []string
	for _, d := range cur.ExDates {
		if d < date {
			before = append(before, d)
		} else {
			after = append(after, d)
		}
	}
	now := time.Now().UTC()
	if next != nil {
		next.ExDates = after
		if err := s.validateEvent(next, cur); err != nil {
			return nil, err
		}
		next.ID, next.SeriesID, next.OccurrenceDate = SplitSeriesID(id, date), "", ""
		next.CreatedAt, next.UpdatedAt, next.RemindedAt = cur.CreatedAt, now, nil
	}
	replaced, err := s.ListSeriesEvents(id)
	if err != nil {
		return nil, err
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE schedule_events SET repeat_until=?, exdates_json=?, updated_at=? WHERE id=?`,
		dayStart.Add(-time.Second).UTC(), marshalExDates(before), now, id); err != nil {
		return nil, err
	}
	var later []string
	for _, r := range replaced {
		if r.OccurrenceDate < date {
			continue
		}
		later = append(later, r.ID)
		if next == nil {
			_, err = tx.Exec(`DELETE FROM schedule_events WHERE id=?`, r.ID)
		} else {
			_, err = tx.Exec(`UPDATE schedule_events SET series_id=?, updated_at=? WHERE id=?`, next.ID, now, r.ID)
		}
		if err != nil {
			return nil, err
		}
	}
	if next != nil {
		if _, err := tx.Exec(upsertEventSQL, upsertEventArgs(*next)...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "event", id, false)
	for _, rid := range later {
		s.recordSync(SyncModSchedule, "event", rid, next == nil)
	}
	if next == nil {
		return s.GetScheduleEvent(id)
	}
	s.recordSync(SyncModSchedule, "event", next.ID, false)
	return s.GetScheduleEvent(next.ID)
}

// ---------------------------------------------------------------- Settings, Snoozes & Holidays Cache

const (
	scheduleSettingsKey  = "schedule_settings"
	scheduleLastCheckKey = "schedule_last_check"
)

// ScheduleSettings are the calendar & planning preferences shared across devices (`preferences` 模块).
// 新增字段均为 omitempty，确保兼容旧载荷并保留既有用户配置（Q13–Q15 / Q42 / Q44 / Q47 / Q58）。
type ScheduleSettings struct {
	AllDayRemindMinute int  `json:"all_day_remind_minute"`
	ShowLunar          bool `json:"show_lunar"`
	ShowHolidays       bool `json:"show_holidays"`

	// V2 规划时区与地区工作日历
	PlanningTimezone string `json:"planning_timezone,omitempty"`
	HolidayRegion    string `json:"holiday_region,omitempty"`

	// V2 每周可安排窗口与单日覆盖（key: "0"=周日 .. "6"=周六）
	WeeklyWindows map[string][]WeeklyWindow      `json:"weekly_windows,omitempty"`
	DayOverrides  map[string]DayScheduleOverride `json:"day_overrides,omitempty"`

	// V2 排程负载与权限参数（新配置初值：80%、10m、90m、15m、3 项、30m、15m）
	UtilizationPct     int    `json:"utilization_pct,omitempty"`
	BlockBufferMinutes int    `json:"block_buffer_minutes,omitempty"`
	MaxBlockMinutes    int    `json:"max_block_minutes,omitempty"`
	MinBlockMinutes    int    `json:"min_block_minutes,omitempty"`
	FocusCount         int    `json:"focus_count,omitempty"`
	DefaultEstMinutes  int    `json:"default_est_minutes,omitempty"`
	SnapMinutes        int    `json:"snap_minutes,omitempty"`
	AutoScheduleMode   string `json:"auto_schedule_mode,omitempty"` // manual | suggest | auto

	// V2 提醒投递与免打扰策略（Q47 / Q57）
	ReminderDeliveryMode string   `json:"reminder_delivery_mode,omitempty"` // all_devices | specific_devices | active_first
	ReminderDeviceIDs    []string `json:"reminder_device_ids,omitempty"`
	DNDEnabled           bool     `json:"dnd_enabled,omitempty"`
	DNDStartMinute       int      `json:"dnd_start_minute,omitempty"`
	DNDEndMinute         int      `json:"dnd_end_minute,omitempty"`

	// V2 跨端同步的自定义筛选视图与快捷键开关（Q42 / Q44）
	SavedFilters     []SavedFilter `json:"saved_filters,omitempty"`
	ShortcutsEnabled *bool         `json:"shortcuts_enabled,omitempty"`
	CalendarDensity  string        `json:"calendar_density,omitempty"` // compact | normal | comfortable
	FoldNonWorking   bool          `json:"fold_non_working,omitempty"`
	DefaultCalRange  string        `json:"default_cal_range,omitempty"` // day | 3day | 5day | week | month | agenda
}

// EffectiveSchedulePolicy 从设置推导排程约束参数，未显式配置时采用 V2 默认值。
func (c ScheduleSettings) EffectiveSchedulePolicy(dailyBudgetMin int) (utilPct, bufMin, maxBlk, minBlk, focusN, defEst, snapMin int, mode string) {
	utilPct = c.UtilizationPct
	if utilPct <= 0 || utilPct > 100 {
		utilPct = 80
	}
	bufMin = c.BlockBufferMinutes
	if bufMin <= 0 {
		bufMin = 10
	}
	maxBlk = c.MaxBlockMinutes
	if maxBlk <= 0 {
		maxBlk = 90
	}
	minBlk = c.MinBlockMinutes
	if minBlk <= 0 {
		minBlk = 15
	}
	focusN = c.FocusCount
	if focusN <= 0 || focusN > 8 {
		focusN = 3
	}
	defEst = c.DefaultEstMinutes
	if defEst <= 0 {
		defEst = 30
	}
	snapMin = c.SnapMinutes
	if snapMin <= 0 {
		snapMin = 15
	}
	mode = c.AutoScheduleMode
	if mode == "" {
		mode = "suggest"
	}
	_ = dailyBudgetMin
	return
}

func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{AllDayRemindMinute: 9 * 60, ShowLunar: true, ShowHolidays: true}
}

func (s *scheduleStore) GetScheduleSettings() (ScheduleSettings, error) {
	cfg := DefaultScheduleSettings()
	if ok, err := s.getAppSettingJSON(scheduleSettingsKey, false, &cfg); err != nil || !ok {
		return DefaultScheduleSettings(), err
	}
	if cfg.AllDayRemindMinute < 0 || cfg.AllDayRemindMinute >= 24*60 {
		cfg.AllDayRemindMinute = DefaultScheduleSettings().AllDayRemindMinute
	}
	return cfg, nil
}

func (s *scheduleStore) SaveScheduleSettings(cfg ScheduleSettings) error {
	if cfg.AllDayRemindMinute < 0 || cfg.AllDayRemindMinute >= 24*60 {
		return errors.New("提醒时刻无效")
	}
	return s.putAppSettingJSON(scheduleSettingsKey, cfg, false, true)
}

// SyncSaveScheduleSettings persists settings from sync or restore without emitting to the outbox.
func (s *scheduleStore) SyncSaveScheduleSettings(cfg ScheduleSettings) error {
	return s.putAppSettingJSON(scheduleSettingsKey, cfg, false, false)
}

func (s *scheduleStore) ScheduleLastCheck() time.Time {
	var at time.Time
	if ok, err := s.getAppSettingJSON(scheduleLastCheckKey, false, &at); err != nil || !ok {
		return time.Time{}
	}
	return at
}

func (s *scheduleStore) SaveScheduleLastCheck(at time.Time) error {
	return s.putAppSettingJSON(scheduleLastCheckKey, at.UTC(), false, false)
}

// Snooze is a reminder put off until FireAt (strictly machine-local).
type Snooze struct {
	ID     string
	Module string
	Tab    string
	Ref    string
	Title  string
	OccAt  time.Time
	FireAt time.Time
}

func (s *scheduleStore) SaveSnooze(z Snooze) error {
	id := syncUUID5("snooze", z.Module, z.Tab, z.Ref, z.Title)
	_, err := s.db().Exec(`INSERT INTO schedule_snoozes (id, module, tab, ref, title, occ_at, fire_at) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET occ_at=excluded.occ_at, fire_at=excluded.fire_at`,
		id, z.Module, z.Tab, z.Ref, z.Title, z.OccAt.UTC(), z.FireAt.UTC())
	return err
}

func (s *scheduleStore) ListDueSnoozes(now time.Time) ([]Snooze, error) {
	rows, err := s.db().Query(`SELECT id, module, tab, ref, title, occ_at, fire_at FROM schedule_snoozes WHERE fire_at <= ? ORDER BY fire_at ASC, id ASC`, now.UTC())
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

func (s *scheduleStore) DeleteSnooze(id string) error {
	_, err := s.db().Exec(`DELETE FROM schedule_snoozes WHERE id=?`, id)
	return err
}

func (s *scheduleStore) PostponeSnoozeRetry(id string, nextFireAt time.Time) error {
	_, err := s.db().Exec(`UPDATE schedule_snoozes SET fire_at=? WHERE id=?`, nextFireAt.UTC(), id)
	return err
}

func (s *scheduleStore) TakeDueSnoozes(now time.Time) ([]Snooze, error) {
	rows, err := s.db().Query(`DELETE FROM schedule_snoozes WHERE fire_at <= ? RETURNING id, module, tab, ref, title, occ_at, fire_at`, now.UTC())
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

func (s *scheduleStore) SaveHolidayYear(year int, raw []byte, at time.Time) error {
	if err := s.ensureHolidayCacheTable(); err != nil {
		return err
	}
	_, err := s.cacheDB().Exec(`INSERT INTO schedule_holidays (year, raw_json, fetched_at) VALUES (?, ?, ?)
ON CONFLICT(year) DO UPDATE SET raw_json=excluded.raw_json, fetched_at=excluded.fetched_at`, year, string(raw), at.Unix())
	return err
}

func (s *scheduleStore) HolidayYears() ([][]byte, time.Time, error) {
	if err := s.ensureHolidayCacheTable(); err != nil {
		return nil, time.Time{}, err
	}
	rows, err := s.cacheDB().Query(`SELECT year, raw_json, fetched_at FROM schedule_holidays ORDER BY year`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	var out [][]byte
	var checked time.Time
	for rows.Next() {
		var year int
		var raw string
		var at int64
		if err := rows.Scan(&year, &raw, &at); err != nil {
			return nil, time.Time{}, err
		}
		if year == 0 {
			checked = time.Unix(at, 0)
		} else {
			out = append(out, []byte(raw))
		}
	}
	return out, checked, rows.Err()
}
