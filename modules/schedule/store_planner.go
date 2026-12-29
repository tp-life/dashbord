package schedule

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/schedule/domain"
)

// Goal horizon constants.
const (
	GoalHorizonLong      = "long"
	GoalHorizonQuarterly = "quarterly"
	GoalHorizonMonthly   = "monthly"
	GoalHorizonWeekly    = "weekly"
	GoalHorizonShort     = "short"
)

var validGoalHorizon = map[string]bool{
	GoalHorizonLong:      true,
	GoalHorizonQuarterly: true,
	GoalHorizonMonthly:   true,
	GoalHorizonWeekly:    true,
	GoalHorizonShort:     true,
}

// Goal status constants.
const (
	GoalStatusActive   = "active"
	GoalStatusPaused   = "paused"
	GoalStatusDone     = "done"
	GoalStatusArchived = "archived"
)

var validGoalStatus = map[string]bool{
	GoalStatusActive:   true,
	GoalStatusPaused:   true,
	GoalStatusDone:     true,
	GoalStatusArchived: true,
}

// Goal progress mode constants (Q29: 4 modes).
const (
	GoalProgressAuto        = "auto"
	GoalProgressStageWeight = "stage_weight"
	GoalProgressNumeric     = "numeric"
	GoalProgressManual      = "manual"
)

// Goal represents a long-term goal or an optional short-term milestone nested one level under it.
type Goal struct {
	ID                 string     `json:"id"`
	ParentID           string     `json:"parent_id"`
	Title              string     `json:"title"`
	Description        string     `json:"description"`
	Horizon            string     `json:"horizon"`
	Status             string     `json:"status"`
	Priority           int        `json:"priority"`
	TargetDate         *time.Time `json:"target_date,omitempty"`
	ProgressMode       string     `json:"progress_mode"`
	ManualProgress     int        `json:"manual_progress"`
	Weight             int        `json:"weight,omitempty"`
	DirectWeight       int        `json:"direct_weight,omitempty"`
	MetricUnit         string     `json:"metric_unit,omitempty"`
	MetricTarget       float64    `json:"metric_target,omitempty"`
	MetricCurrent      float64    `json:"metric_current,omitempty"`
	AcceptanceCriteria string     `json:"acceptance_criteria,omitempty"`
	Color              string     `json:"color"`
	ProjectID          string     `json:"project_id"`
	NoteID             string     `json:"note_id"`
	SortOrder          int        `json:"sort_order"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	DeletedAt          *time.Time `json:"deleted_at,omitempty"`
	DeleteBatchID      string     `json:"delete_batch_id,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`

	Progress          int                        `json:"progress,omitempty"`
	TodoTotal         int                        `json:"todo_total,omitempty"`
	TodoDone          int                        `json:"todo_done,omitempty"`
	StalledDays       int                        `json:"stalled_days,omitempty"`
	NeedsConfirmation bool                       `json:"needs_confirmation,omitempty"`
	ProgressDetail    *domain.GoalProgressResult `json:"progress_detail,omitempty"`
}

// PlanTarget is one concrete jump destination attached to a DailyPlanItem (e.g. one or more
// practice problems, RSS articles, collect items, codelab repos, project tasks, notes, or URLs).
type PlanTarget struct {
	Kind  string `json:"kind"`            // practice | codelab | collect | rss | note | weekly | project_task | project | todo | url
	ID    string `json:"id"`              // slug / repo_id / collect_id / article_id / note_id / task_id / project_id / todo_id / url
	Label string `json:"label,omitempty"` // human-readable label for direct click chips
	Meta  string `json:"meta,omitempty"`  // optional secondary context (e.g. project_id for project_task, difficulty for practice)
}

// PlanTargetView extends PlanTarget with live read-time status (never persisted or synced).
type PlanTargetView struct {
	PlanTarget
	Done bool `json:"done,omitempty"`
}

// DailyPlanItem is one recommended/adopted focus item inside a DailyPlan.
type DailyPlanItem struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	IsTop       bool         `json:"is_top"`
	EstMinutes  int          `json:"est_minutes"`
	Reason      string       `json:"reason"`
	GoalID      string       `json:"goal_id,omitempty"`
	SourceKind  string       `json:"source_kind"`
	SourceID    string       `json:"source_id,omitempty"`
	Targets     []PlanTarget `json:"targets,omitempty"`
	TodoID      string       `json:"todo_id,omitempty"`
	EventID     string       `json:"event_id,omitempty"`
	Adopted     bool         `json:"adopted"`
	Dismissed   bool         `json:"dismissed"`
	SortOrder   int          `json:"sort_order"`
}

// GoalSuggestion is an AI/rule-surfaced proposal (potential new goal, milestone, or stalled goal nudge).
type GoalSuggestion struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // new_goal | new_milestone | stalled_nudge
	Title       string `json:"title"`
	Description string `json:"description"`
	Horizon     string `json:"horizon,omitempty"`
	ParentID    string `json:"parent_id,omitempty"`
	Reason      string `json:"reason"`
	Status      string `json:"status"` // pending | accepted | dismissed
}

// DailyPlan is one day's generated focus plan, keyed deterministically by local date (YYYY-MM-DD).
type DailyPlan struct {
	ID              string                       `json:"id"`
	PlanDate        string                       `json:"plan_date"`
	PlanTimezone    string                       `json:"plan_timezone,omitempty"`
	Status          string                       `json:"status"` // draft | active
	Summary         string                       `json:"summary"`
	FocusNote       string                       `json:"focus_note"`
	Items           []DailyPlanItem              `json:"items"`
	GoalSuggestions []GoalSuggestion             `json:"goal_suggestions"`
	SourcesUsed     []string                     `json:"sources_used"`
	LockedFocusIDs  []string                     `json:"locked_focus_ids,omitempty"`
	Baseline        *domain.PlanBaselineSnapshot `json:"baseline,omitempty"`
	Changes         []IntraDayChange             `json:"changes,omitempty"`
	Review          *DailyReviewRecord           `json:"review,omitempty"`
	Model           string                       `json:"model"`
	GeneratedAt     time.Time                    `json:"generated_at"`
	CreatedAt       time.Time                    `json:"created_at"`
	UpdatedAt       time.Time                    `json:"updated_at"`
}

// DailyPlanID returns the deterministic UUIDv5 for a local date (YYYY-MM-DD).
func DailyPlanID(planDate string) string {
	return syncUUID5("daily-plan", strings.TrimSpace(planDate))
}

// NoteDigest is a compact, content-hashed AI extraction for one note.
type NoteDigest struct {
	NoteID        string    `json:"note_id"`
	ContentHash   string    `json:"content_hash"`
	Summary       string    `json:"summary"`
	Themes        []string  `json:"themes"`
	GoalHints     []string  `json:"goal_hints"`
	DailySignals  []string  `json:"daily_signals"`
	SourceLocked  bool      `json:"source_locked"`
	NoteUpdatedAt time.Time `json:"note_updated_at"`
	DigestedAt    time.Time `json:"digested_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PlannerSources controls which data sources feed AI/rule planning and recommendations.
type PlannerSources struct {
	Goals          bool `json:"goals"`
	ScheduleEvents bool `json:"schedule_events"`
	Todos          bool `json:"todos"`
	Projects       bool `json:"projects"`
	Notes          bool `json:"notes"`
	WeeklyReview   bool `json:"weekly_review"`
	Practice       bool `json:"practice"`
	Codelab        bool `json:"codelab"`
	Collect        bool `json:"collect"`
	RSS            bool `json:"rss"`
	GitHub         bool `json:"github,omitempty"`
	Books          bool `json:"books,omitempty"`
}

func DefaultPlannerSources() PlannerSources {
	return PlannerSources{
		Goals:          true,
		ScheduleEvents: true,
		Todos:          true,
		Projects:       true,
		Notes:          true,
		WeeklyReview:   true,
		Practice:       true,
		Codelab:        true,
		Collect:        true,
		RSS:            true,
		GitHub:         true,
		Books:          true,
	}
}

func (p PlannerSources) EnabledList() []string {
	var out []string
	if p.Goals {
		out = append(out, "goals")
	}
	if p.ScheduleEvents {
		out = append(out, "schedule_events")
	}
	if p.Todos {
		out = append(out, "todos")
	}
	if p.Projects {
		out = append(out, "projects")
	}
	if p.Notes {
		out = append(out, "notes")
	}
	if p.WeeklyReview {
		out = append(out, "weekly_review")
	}
	if p.Practice {
		out = append(out, "practice")
	}
	if p.Codelab {
		out = append(out, "codelab")
	}
	if p.Collect {
		out = append(out, "collect")
	}
	if p.RSS {
		out = append(out, "rss")
	}
	if out == nil {
		return []string{}
	}
	return out
}

const (
	plannerSettingsKey = "planner_settings"
	aiUserProfileKey   = "ai_user_profile"
	plannerLocalKey    = "planner_local"
)

// PlannerSettings holds portable daily-planner preferences.
type PlannerSettings struct {
	AutoDailyEnabled      bool           `json:"auto_daily_enabled"`
	AutoDailyHour         int            `json:"auto_daily_hour"`
	AutoDailyMinute       int            `json:"auto_daily_minute"`
	MaxDailyFocus         int            `json:"max_daily_focus"`
	WorkdayHours          float64        `json:"workday_hours"`
	WeekendHours          float64        `json:"weekend_hours"`
	Sources               PlannerSources `json:"sources"`
	NoteDigestRecentDays  int            `json:"note_digest_recent_days"`
	NoteDigestBatchSize   int            `json:"note_digest_batch_size"`
	NoteDigestMaxChars    int            `json:"note_digest_max_chars"`
	NoteUnlockPassword    string         `json:"note_unlock_password,omitempty"`
	HasNoteUnlockPassword bool           `json:"has_note_unlock_password,omitempty"`
}

func DefaultPlannerSettings() PlannerSettings {
	return PlannerSettings{
		AutoDailyEnabled:     true,
		AutoDailyHour:        8,
		AutoDailyMinute:      30,
		MaxDailyFocus:        4,
		WorkdayHours:         4.0,
		WeekendHours:         5.0,
		Sources:              DefaultPlannerSources(),
		NoteDigestRecentDays: 30,
		NoteDigestBatchSize:  5,
		NoteDigestMaxChars:   16000,
	}
}

func normalizePlannerSettings(cfg PlannerSettings) PlannerSettings {
	if cfg.AutoDailyHour < 0 || cfg.AutoDailyHour > 23 {
		cfg.AutoDailyHour = 8
	}
	if cfg.AutoDailyMinute < 0 || cfg.AutoDailyMinute > 59 {
		cfg.AutoDailyMinute = 30
	}
	if cfg.MaxDailyFocus < 1 || cfg.MaxDailyFocus > 8 {
		cfg.MaxDailyFocus = 4
	}
	if cfg.WorkdayHours <= 0 || cfg.WorkdayHours > 16 || math.IsNaN(cfg.WorkdayHours) {
		cfg.WorkdayHours = 4.0
	}
	cfg.WorkdayHours = math.Round(cfg.WorkdayHours*2) / 2
	if cfg.WeekendHours <= 0 || cfg.WeekendHours > 16 || math.IsNaN(cfg.WeekendHours) {
		cfg.WeekendHours = 5.0
	}
	cfg.WeekendHours = math.Round(cfg.WeekendHours*2) / 2
	if cfg.NoteDigestRecentDays < 1 || cfg.NoteDigestRecentDays > 3650 {
		cfg.NoteDigestRecentDays = 30
	}
	if cfg.NoteDigestBatchSize < 1 || cfg.NoteDigestBatchSize > 20 {
		cfg.NoteDigestBatchSize = 5
	}
	if cfg.NoteDigestMaxChars < 2000 || cfg.NoteDigestMaxChars > 100000 {
		cfg.NoteDigestMaxChars = 16000
	}
	return cfg
}

// AIUserProfile is the compact, user-editable personal context profile (includes structured V2 memory entries).
type AIUserProfile struct {
	Content       string        `json:"content"`
	Entries       []MemoryEntry `json:"entries,omitempty"`
	NeedsRebuild  bool          `json:"needs_rebuild"`
	DigestedCount int           `json:"digested_count"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

// PlannerLocal holds strictly machine-local scheduler state and counters.
type PlannerLocal struct {
	AutoGenOnThisDevice bool      `json:"auto_gen_on_this_device"`
	LastAutoPlanDate    string    `json:"last_auto_plan_date,omitempty"`
	LastDigestRunAt     time.Time `json:"last_digest_run_at,omitempty"`
	LastDigestError     string    `json:"last_digest_error,omitempty"`
	LockedSkippedCount  int       `json:"locked_skipped_count,omitempty"`
}

// ---------------------------------------------------------------- Goals (`schedule_goals`)

const goalCols = `id, parent_id, title, description, horizon, status, priority, target_date, progress_mode, manual_progress, color, project_id, note_id, sort_order, completed_at, created_at, updated_at, weight, direct_weight, metric_unit, metric_target, metric_current, acceptance_criteria, deleted_at, delete_batch_id`

func scanGoal(r rowScanner) (Goal, error) {
	var g Goal
	var targetDate, completedAt, deletedAt sql.NullTime
	err := r.Scan(
		&g.ID, &g.ParentID, &g.Title, &g.Description, &g.Horizon, &g.Status, &g.Priority,
		&targetDate, &g.ProgressMode, &g.ManualProgress, &g.Color, &g.ProjectID, &g.NoteID,
		&g.SortOrder, &completedAt, &g.CreatedAt, &g.UpdatedAt,
		&g.Weight, &g.DirectWeight, &g.MetricUnit, &g.MetricTarget, &g.MetricCurrent, &g.AcceptanceCriteria,
		&deletedAt, &g.DeleteBatchID,
	)
	if err != nil {
		return g, err
	}
	g.TargetDate = sqlNullTime(targetDate)
	g.CompletedAt = sqlNullTime(completedAt)
	g.DeletedAt = sqlNullTime(deletedAt)
	return g, nil
}

func (s *scheduleStore) validateGoal(g *Goal, old *Goal) error {
	g.Title = strings.TrimSpace(g.Title)
	if g.Title == "" {
		return errors.New("请填写目标标题")
	}
	if len([]rune(g.Title)) > 200 {
		return errors.New("目标标题不能超过 200 个字符")
	}
	if len([]rune(g.Description)) > 20000 {
		return errors.New("目标描述过长")
	}
	g.Horizon = strings.TrimSpace(g.Horizon)
	if g.Horizon == "" {
		if g.ParentID != "" {
			g.Horizon = GoalHorizonShort
		} else {
			g.Horizon = GoalHorizonLong
		}
	}
	if !validGoalHorizon[g.Horizon] {
		return fmt.Errorf("不支持的目标周期: %s", g.Horizon)
	}
	g.Status = strings.TrimSpace(g.Status)
	if g.Status == "" {
		g.Status = GoalStatusActive
	}
	if !validGoalStatus[g.Status] {
		return fmt.Errorf("不支持的目标状态: %s", g.Status)
	}
	if g.Priority < 0 || g.Priority > 3 {
		g.Priority = 2
	}
	switch g.ProgressMode {
	case GoalProgressAuto, GoalProgressStageWeight, GoalProgressNumeric, GoalProgressManual:
	default:
		g.ProgressMode = GoalProgressAuto
	}
	if g.ProgressMode == GoalProgressNumeric && g.MetricTarget <= 0 {
		return errors.New("数值指标模式的目标值必须大于 0")
	}
	if g.Weight < 0 {
		g.Weight = 0
	}
	if g.Weight > 100 {
		g.Weight = 100
	}
	if g.DirectWeight < 0 {
		g.DirectWeight = 0
	}
	if g.DirectWeight > 100 {
		g.DirectWeight = 100
	}
	if g.ManualProgress < 0 {
		g.ManualProgress = 0
	}
	if g.ManualProgress > 100 {
		g.ManualProgress = 100
	}
	g.Color = strings.TrimSpace(g.Color)
	if g.TargetDate != nil {
		u := g.TargetDate.UTC()
		g.TargetDate = &u
	}
	g.ParentID = strings.TrimSpace(g.ParentID)
	if g.ParentID != "" && (old == nil || g.ParentID != old.ParentID) {
		if old != nil && g.ParentID == old.ID {
			return errors.New("目标不能作为自己的子目标")
		}
		parent, err := s.GetGoal(g.ParentID)
		if err != nil {
			return errors.New("上级目标不存在")
		}
		if parent.ParentID != "" {
			return errors.New("目标最多支持两层（远期目标 → 短期阶段目标）")
		}
		if old != nil {
			var childCount int
			_ = s.db().QueryRow(`SELECT COUNT(*) FROM schedule_goals WHERE parent_id=?`, old.ID).Scan(&childCount)
			if childCount > 0 {
				return errors.New("该目标下已有阶段子目标，不能降级为子目标")
			}
		}
	}
	g.ProjectID = strings.TrimSpace(g.ProjectID)
	if g.ProjectID != "" && (old == nil || g.ProjectID != old.ProjectID) && s.checkProj != nil {
		if err := s.checkProj(g.ProjectID); err != nil {
			return errors.New("关联的项目不存在")
		}
	}
	g.NoteID = strings.TrimSpace(g.NoteID)
	if g.NoteID != "" && (old == nil || g.NoteID != old.NoteID) && s.checkNote != nil {
		if err := s.checkNote(g.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	return nil
}

func (s *scheduleStore) ListGoals() ([]Goal, error) {
	rows, err := s.db().Query(`SELECT ` + goalCols + ` FROM schedule_goals WHERE deleted_at IS NULL ORDER BY sort_order ASC, priority DESC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Goal{}
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.enrichGoalStats(out, time.Now().UTC(), nil)
	return out, nil
}

// enrichGoalStats 统一通过 domain.ComputeGoalProgress 计算目标详情与列表进度（A11 修复）：
// 1. 直属任务与有效阶段下任务并集去重，不再被阶段均值覆盖直属任务进度；
// 2. 排除已放弃与回收站条目；3. 支持完成率、阶段权重、数值指标、手动进度四种模式及满格验收提示。
func (s *scheduleStore) enrichGoalStats(goals []Goal, now time.Time, projStats map[string][2]int) {
	if len(goals) == 0 {
		return
	}
	allGoals := goals
	if len(goals) == 1 {
		if rows, err := s.db().Query(`SELECT ` + goalCols + ` FROM schedule_goals WHERE deleted_at IS NULL`); err == nil {
			var full []Goal
			for rows.Next() {
				if g, serr := scanGoal(rows); serr == nil {
					full = append(full, g)
				}
			}
			_ = rows.Close()
			if len(full) > 0 {
				allGoals = full
			}
		}
	}

	var allTasks []domain.GoalTaskRef
	lastActByGoal := map[string]time.Time{}
	if rows, err := s.db().Query(`SELECT id, goal_id, done, status, deleted_at, updated_at, done_at FROM schedule_todos WHERE goal_id IS NOT NULL AND goal_id != ''`); err == nil {
		for rows.Next() {
			var tid, gid, status string
			var done bool
			var delAt, doneAt sql.NullTime
			var upd time.Time
			if rows.Scan(&tid, &gid, &done, &status, &delAt, &upd, &doneAt) == nil {
				abandoned := status == TodoStatusAbandoned
				deleted := delAt.Valid
				allTasks = append(allTasks, domain.GoalTaskRef{
					ID: tid, GoalID: gid, Done: done || status == TodoStatusDone,
					Abandoned: abandoned, Deleted: deleted,
				})
				if !deleted && !abandoned {
					act := upd.UTC()
					if doneAt.Valid && doneAt.Time.UTC().After(act) {
						act = doneAt.Time.UTC()
					}
					if act.After(lastActByGoal[gid]) {
						lastActByGoal[gid] = act
					}
				}
			}
		}
		_ = rows.Close()
	}

	stagesByParent := map[string][]domain.GoalStageInput{}
	for _, g := range allGoals {
		if g.ParentID != "" {
			stagesByParent[g.ParentID] = append(stagesByParent[g.ParentID], domain.GoalStageInput{
				ID:       g.ID,
				Title:    g.Title,
				Weight:   g.Weight,
				Archived: g.Status == GoalStatusArchived,
				Deleted:  g.DeletedAt != nil,
			})
		}
	}

	for i := range goals {
		g := &goals[i]
		stages := stagesByParent[g.ID]
		res := domain.ComputeGoalProgress(domain.GoalProgressInput{
			GoalID:         g.ID,
			Status:         g.Status,
			Mode:           g.ProgressMode,
			ManualProgress: g.ManualProgress,
			DirectWeight:   g.DirectWeight,
			MetricUnit:     g.MetricUnit,
			MetricTarget:   g.MetricTarget,
			MetricCurrent:  g.MetricCurrent,
			Stages:         stages,
			Tasks:          allTasks,
		})
		g.TodoTotal = res.TotalCount
		g.TodoDone = res.DoneCount
		g.Progress = res.Percent
		g.NeedsConfirmation = res.NeedsConfirmation
		if !res.Calculable && g.ProgressMode == GoalProgressAuto && g.ProjectID != "" && projStats != nil {
			if pc, ok := projStats[g.ProjectID]; ok && pc[0] > 0 {
				g.Progress = int(math.Round(float64(pc[1]) * 100 / float64(pc[0])))
				res.Percent = g.Progress
				res.Calculable = true
			}
		}
		resCopy := res
		g.ProgressDetail = &resCopy

		lastAct := g.UpdatedAt.UTC()
		if t := lastActByGoal[g.ID]; t.After(lastAct) {
			lastAct = t
		}
		for _, st := range stages {
			if t := lastActByGoal[st.ID]; t.After(lastAct) {
				lastAct = t
			}
		}
		if g.Status == GoalStatusActive && !lastAct.IsZero() && now.After(lastAct) {
			g.StalledDays = int(now.Sub(lastAct).Hours() / 24)
		}
	}
}

func (s *scheduleStore) GetGoal(id string) (*Goal, error) {
	g, err := scanGoal(s.db().QueryRow(`SELECT `+goalCols+` FROM schedule_goals WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	list := []Goal{g}
	s.enrichGoalStats(list, time.Now().UTC(), nil)
	return &list[0], nil
}

func (s *scheduleStore) CreateGoal(g Goal) (*Goal, error) {
	if err := s.validateGoal(&g, nil); err != nil {
		return nil, err
	}
	g.ID = uuid.NewString()
	now := time.Now().UTC()
	if g.SortOrder == 0 {
		_ = s.db().QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_goals WHERE parent_id=?`, g.ParentID).Scan(&g.SortOrder)
	}
	if g.Status == GoalStatusDone && g.CompletedAt == nil {
		g.CompletedAt = &now
	}
	g.CreatedAt, g.UpdatedAt = now, now
	_, err := s.db().Exec(
		`INSERT INTO schedule_goals (`+goalCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, g.SortOrder, timeArg(g.CompletedAt), g.CreatedAt, g.UpdatedAt,
		g.Weight, g.DirectWeight, g.MetricUnit, g.MetricTarget, g.MetricCurrent, g.AcceptanceCriteria,
		timeArg(g.DeletedAt), g.DeleteBatchID,
	)
	if err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "goal", g.ID, false)
	return s.GetGoal(g.ID)
}

func (s *scheduleStore) UpdateGoal(id string, g Goal) (*Goal, error) {
	old, err := s.GetGoal(id)
	if err != nil {
		return nil, err
	}
	if err := s.validateGoal(&g, old); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	completedAt := old.CompletedAt
	if g.Status == GoalStatusDone && old.Status != GoalStatusDone {
		completedAt = &now
	} else if g.Status != GoalStatusDone {
		completedAt = nil
	}
	sortOrder := old.SortOrder
	if g.SortOrder != 0 {
		sortOrder = g.SortOrder
	}
	_, err = s.db().Exec(
		`UPDATE schedule_goals SET parent_id=?, title=?, description=?, horizon=?, status=?, priority=?, target_date=?, progress_mode=?, manual_progress=?, color=?, project_id=?, note_id=?, sort_order=?, completed_at=?, weight=?, direct_weight=?, metric_unit=?, metric_target=?, metric_current=?, acceptance_criteria=?, updated_at=? WHERE id=?`,
		g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, sortOrder, timeArg(completedAt), g.Weight, g.DirectWeight, g.MetricUnit, g.MetricTarget, g.MetricCurrent, g.AcceptanceCriteria, now, id,
	)
	if err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "goal", id, false)
	return s.GetGoal(id)
}

func (s *scheduleStore) DeleteGoal(id string, cascadeChildren bool) error {
	if _, err := s.GetGoal(id); err != nil {
		return err
	}
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var childIDs []string
	if rows, err := tx.Query(`SELECT id FROM schedule_goals WHERE parent_id=?`, id); err == nil {
		for rows.Next() {
			var cid string
			if rows.Scan(&cid) == nil {
				childIDs = append(childIDs, cid)
			}
		}
		_ = rows.Close()
	}

	deletedGoalIDs := []string{id}
	var promotedChildIDs []string
	if cascadeChildren {
		deletedGoalIDs = append(deletedGoalIDs, childIDs...)
	} else {
		promotedChildIDs = childIDs
		now := time.Now().UTC()
		for _, cid := range promotedChildIDs {
			if _, err := tx.Exec(`UPDATE schedule_goals SET parent_id='', updated_at=? WHERE id=?`, now, cid); err != nil {
				return err
			}
		}
	}

	var affectedTodos []string
	now := time.Now().UTC()
	for _, gid := range deletedGoalIDs {
		if rows, err := tx.Query(`SELECT id FROM schedule_todos WHERE goal_id=?`, gid); err == nil {
			for rows.Next() {
				var tid string
				if rows.Scan(&tid) == nil {
					affectedTodos = append(affectedTodos, tid)
				}
			}
			_ = rows.Close()
		}
		if _, err := tx.Exec(`UPDATE schedule_todos SET goal_id='', updated_at=? WHERE goal_id=?`, now, gid); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM schedule_goals WHERE id=?`, gid); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	for _, gid := range deletedGoalIDs {
		s.recordSync(SyncModSchedule, "goal", gid, true)
	}
	for _, cid := range promotedChildIDs {
		s.recordSync(SyncModSchedule, "goal", cid, false)
	}
	for _, tid := range affectedTodos {
		s.recordSync(SyncModSchedule, "todo", tid, false)
	}
	return nil
}

// ---------------------------------------------------------------- Daily Plans (`schedule_daily_plans`)

const dailyPlanCols = `id, plan_date, status, summary, focus_note, items_json, goal_suggestions_json, sources_used_json, model, generated_at, created_at, updated_at, plan_timezone, baseline_json, changes_json, review_json, locked_focus_ids_json`

func scanDailyPlan(r rowScanner) (DailyPlan, error) {
	var p DailyPlan
	var itemsRaw, suggRaw, srcRaw, baselineRaw, changesRaw, reviewRaw, lockedRaw string
	err := r.Scan(
		&p.ID, &p.PlanDate, &p.Status, &p.Summary, &p.FocusNote,
		&itemsRaw, &suggRaw, &srcRaw, &p.Model, &p.GeneratedAt, &p.CreatedAt, &p.UpdatedAt,
		&p.PlanTimezone, &baselineRaw, &changesRaw, &reviewRaw, &lockedRaw,
	)
	if err != nil {
		return p, err
	}
	if strings.TrimSpace(itemsRaw) != "" {
		_ = json.Unmarshal([]byte(itemsRaw), &p.Items)
	}
	if p.Items == nil {
		p.Items = []DailyPlanItem{}
	}
	if strings.TrimSpace(suggRaw) != "" {
		_ = json.Unmarshal([]byte(suggRaw), &p.GoalSuggestions)
	}
	if p.GoalSuggestions == nil {
		p.GoalSuggestions = []GoalSuggestion{}
	}
	if strings.TrimSpace(srcRaw) != "" {
		_ = json.Unmarshal([]byte(srcRaw), &p.SourcesUsed)
	}
	if p.SourcesUsed == nil {
		p.SourcesUsed = []string{}
	}
	if strings.TrimSpace(baselineRaw) != "" {
		var b domain.PlanBaselineSnapshot
		if json.Unmarshal([]byte(baselineRaw), &b) == nil && b.PlanDate != "" {
			p.Baseline = &b
		}
	}
	if strings.TrimSpace(changesRaw) != "" && changesRaw != "[]" {
		_ = json.Unmarshal([]byte(changesRaw), &p.Changes)
	}
	if strings.TrimSpace(reviewRaw) != "" {
		var rv DailyReviewRecord
		if json.Unmarshal([]byte(reviewRaw), &rv) == nil {
			p.Review = &rv
		}
	}
	if strings.TrimSpace(lockedRaw) != "" && lockedRaw != "[]" {
		_ = json.Unmarshal([]byte(lockedRaw), &p.LockedFocusIDs)
	}
	return p, nil
}

func normalizeDailyPlan(p *DailyPlan) {
	p.PlanDate = strings.TrimSpace(p.PlanDate)
	if p.ID == "" && p.PlanDate != "" {
		p.ID = DailyPlanID(p.PlanDate)
	}
	if p.Status != "active" {
		p.Status = "draft"
	}
	if p.Items == nil {
		p.Items = []DailyPlanItem{}
	}
	for i := range p.Items {
		if p.Items[i].ID == "" {
			p.Items[i].ID = uuid.NewString()
		}
		if p.Items[i].SortOrder == 0 {
			p.Items[i].SortOrder = i + 1
		}
		p.Items[i].Targets = normalizePlanTargets(p.Items[i].Targets)
	}
	if p.GoalSuggestions == nil {
		p.GoalSuggestions = []GoalSuggestion{}
	}
	for i := range p.GoalSuggestions {
		if p.GoalSuggestions[i].ID == "" {
			p.GoalSuggestions[i].ID = uuid.NewString()
		}
		if p.GoalSuggestions[i].Status == "" {
			p.GoalSuggestions[i].Status = "pending"
		}
	}
	if p.SourcesUsed == nil {
		p.SourcesUsed = []string{}
	}
}

func (s *scheduleStore) GetDailyPlanByDate(planDate string) (*DailyPlan, error) {
	p, err := scanDailyPlan(s.db().QueryRow(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans WHERE plan_date=?`, strings.TrimSpace(planDate)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *scheduleStore) GetDailyPlan(id string) (*DailyPlan, error) {
	p, err := scanDailyPlan(s.db().QueryRow(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *scheduleStore) ListDailyPlans(limit int) ([]DailyPlan, error) {
	if limit <= 0 {
		limit = 14
	}
	rows, err := s.db().Query(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans ORDER BY plan_date DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DailyPlan{}
	for rows.Next() {
		p, err := scanDailyPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *scheduleStore) SaveDailyPlan(p DailyPlan) (*DailyPlan, error) {
	if strings.TrimSpace(p.PlanDate) == "" {
		return nil, errors.New("缺少计划日期")
	}
	p.ID = DailyPlanID(p.PlanDate)
	normalizeDailyPlan(&p)
	now := time.Now().UTC()
	if old, err := s.GetDailyPlan(p.ID); err == nil {
		p.CreatedAt = old.CreatedAt
	} else {
		p.CreatedAt = now
	}
	if p.GeneratedAt.IsZero() {
		p.GeneratedAt = now
	}
	p.UpdatedAt = now
	if err := s.SyncUpsertDailyPlan(p); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "daily_plan", p.ID, false)
	return s.GetDailyPlan(p.ID)
}

func (s *scheduleStore) SyncUpsertDailyPlan(p DailyPlan) error {
	return syncUpsertDailyPlanExec(s.db(), p)
}

func syncUpsertDailyPlanExec(db rowExecer, p DailyPlan) error {
	normalizeDailyPlan(&p)
	now := time.Now().UTC()
	if p.GeneratedAt.IsZero() {
		p.GeneratedAt = now
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	itemsJSON, _ := json.Marshal(p.Items)
	suggJSON, _ := json.Marshal(p.GoalSuggestions)
	srcJSON, _ := json.Marshal(p.SourcesUsed)
	baselineJSON := ""
	if p.Baseline != nil {
		if b, err := json.Marshal(p.Baseline); err == nil {
			baselineJSON = string(b)
		}
	}
	changesJSON := "[]"
	if len(p.Changes) > 0 {
		if b, err := json.Marshal(p.Changes); err == nil {
			changesJSON = string(b)
		}
	}
	reviewJSON := ""
	if p.Review != nil {
		if b, err := json.Marshal(p.Review); err == nil {
			reviewJSON = string(b)
		}
	}
	lockedJSON := "[]"
	if len(p.LockedFocusIDs) > 0 {
		if b, err := json.Marshal(p.LockedFocusIDs); err == nil {
			lockedJSON = string(b)
		}
	}
	_, err := db.Exec(`
		INSERT INTO schedule_daily_plans (`+dailyPlanCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			plan_date=excluded.plan_date, status=excluded.status, summary=excluded.summary,
			focus_note=excluded.focus_note, items_json=excluded.items_json,
			goal_suggestions_json=excluded.goal_suggestions_json,
			sources_used_json=excluded.sources_used_json, model=excluded.model,
			generated_at=excluded.generated_at, updated_at=excluded.updated_at,
			plan_timezone=excluded.plan_timezone, baseline_json=excluded.baseline_json,
			changes_json=excluded.changes_json, review_json=excluded.review_json,
			locked_focus_ids_json=excluded.locked_focus_ids_json
	`, p.ID, p.PlanDate, p.Status, p.Summary, p.FocusNote,
		string(itemsJSON), string(suggJSON), string(srcJSON), p.Model,
		p.GeneratedAt.UTC(), p.CreatedAt.UTC(), p.UpdatedAt.UTC(),
		p.PlanTimezone, baselineJSON, changesJSON, reviewJSON, lockedJSON)
	return err
}

func (s *scheduleStore) ListAllGoalsForSync() ([]Goal, error) {
	rows, err := s.db().Query(`SELECT ` + goalCols + ` FROM schedule_goals ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Goal{}
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *scheduleStore) SyncUpsertGoal(g Goal) error {
	return syncUpsertGoalExec(s.db(), g)
}

func syncUpsertGoalExec(db rowExecer, g Goal) error {
	if g.Horizon == "" {
		g.Horizon = GoalHorizonShort
	}
	if g.Status == "" {
		g.Status = GoalStatusActive
	}
	switch g.ProgressMode {
	case GoalProgressAuto, GoalProgressStageWeight, GoalProgressNumeric, GoalProgressManual:
	default:
		g.ProgressMode = GoalProgressAuto
	}
	now := time.Now().UTC()
	if g.CreatedAt.IsZero() {
		g.CreatedAt = now
	}
	if g.UpdatedAt.IsZero() {
		g.UpdatedAt = now
	}
	_, err := db.Exec(`
		INSERT INTO schedule_goals (`+goalCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id=excluded.parent_id, title=excluded.title, description=excluded.description,
			horizon=excluded.horizon, status=excluded.status, priority=excluded.priority,
			target_date=excluded.target_date, progress_mode=excluded.progress_mode,
			manual_progress=excluded.manual_progress, color=excluded.color,
			project_id=excluded.project_id, note_id=excluded.note_id,
			sort_order=excluded.sort_order, completed_at=excluded.completed_at,
			updated_at=excluded.updated_at,
			weight=excluded.weight, direct_weight=excluded.direct_weight,
			metric_unit=excluded.metric_unit, metric_target=excluded.metric_target,
			metric_current=excluded.metric_current, acceptance_criteria=excluded.acceptance_criteria,
			deleted_at=excluded.deleted_at, delete_batch_id=excluded.delete_batch_id
	`, g.ID, g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, g.SortOrder, timeArg(g.CompletedAt), g.CreatedAt.UTC(), g.UpdatedAt.UTC(),
		g.Weight, g.DirectWeight, g.MetricUnit, g.MetricTarget, g.MetricCurrent, g.AcceptanceCriteria,
		timeArg(g.DeletedAt), g.DeleteBatchID)
	return err
}

func (s *scheduleStore) SyncDeleteGoal(id string) error {
	return syncDeleteGoalExec(s.db(), id)
}

func syncDeleteGoalExec(db rowExecer, id string) error {
	if _, err := db.Exec(`UPDATE schedule_todos SET goal_id='' WHERE goal_id=?`, id); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM schedule_goals WHERE id=?`, id)
	return err
}

func (s *scheduleStore) ListAllDailyPlansForSync() ([]DailyPlan, error) {
	rows, err := s.db().Query(`SELECT ` + dailyPlanCols + ` FROM schedule_daily_plans ORDER BY plan_date ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DailyPlan{}
	for rows.Next() {
		p, err := scanDailyPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *scheduleStore) SyncDeleteDailyPlan(id string) error {
	return syncDeleteDailyPlanExec(s.db(), id)
}

func syncDeleteDailyPlanExec(db rowExecer, id string) error {
	_, err := db.Exec(`DELETE FROM schedule_daily_plans WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Note Digests (`schedule_note_digests`)

const noteDigestCols = `note_id, content_hash, summary, themes_json, goal_hints_json, daily_signals_json, source_locked, note_updated_at, digested_at, updated_at`

func scanNoteDigest(r rowScanner) (NoteDigest, error) {
	var d NoteDigest
	var themesRaw, hintsRaw, sigRaw string
	err := r.Scan(
		&d.NoteID, &d.ContentHash, &d.Summary, &themesRaw, &hintsRaw, &sigRaw,
		&d.SourceLocked, &d.NoteUpdatedAt, &d.DigestedAt, &d.UpdatedAt,
	)
	if err != nil {
		return d, err
	}
	d.Themes = parseTagsJSON(themesRaw)
	d.GoalHints = parseTagsJSON(hintsRaw)
	d.DailySignals = parseTagsJSON(sigRaw)
	return d, nil
}

func marshalStringSlice(in []string) string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (s *scheduleStore) GetNoteDigest(noteID string) (*NoteDigest, error) {
	d, err := scanNoteDigest(s.db().QueryRow(`SELECT `+noteDigestCols+` FROM schedule_note_digests WHERE note_id=?`, noteID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *scheduleStore) ListNoteDigests(limit int) ([]NoteDigest, error) {
	q := `SELECT ` + noteDigestCols + ` FROM schedule_note_digests ORDER BY note_updated_at DESC, note_id ASC`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NoteDigest{}
	for rows.Next() {
		d, err := scanNoteDigest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ExportLegacyNoteDigests 供宿主在 B3 一次性所有权交接时受控导出旧表中的历史笔记摘要。
func (s *scheduleStore) ExportLegacyNoteDigests() ([]NoteDigest, error) {
	return s.ListNoteDigests(0)
}

func (s *scheduleStore) ListAllNoteDigestsMap() (map[string]NoteDigest, error) {
	list, err := s.ListNoteDigests(0)
	if err != nil {
		return nil, err
	}
	m := make(map[string]NoteDigest, len(list))
	for _, d := range list {
		m[d.NoteID] = d
	}
	return m, nil
}

func (s *scheduleStore) UpsertNoteDigest(d NoteDigest) error {
	if strings.TrimSpace(d.NoteID) == "" {
		return errors.New("missing note_id")
	}
	now := time.Now().UTC()
	if d.DigestedAt.IsZero() {
		d.DigestedAt = now
	}
	if d.NoteUpdatedAt.IsZero() {
		d.NoteUpdatedAt = now
	}
	d.UpdatedAt = now
	if err := s.SyncUpsertNoteDigest(d); err != nil {
		return err
	}
	s.recordSync(SyncModNotes, "note_digest", d.NoteID, false)
	return nil
}

// SyncUpsertNoteDigest persists a note digest during sync/restore without emitting to outbox.
func (s *scheduleStore) SyncUpsertNoteDigest(d NoteDigest) error {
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
	_, err := s.db().Exec(`
		INSERT INTO schedule_note_digests (`+noteDigestCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(note_id) DO UPDATE SET
			content_hash=excluded.content_hash, summary=excluded.summary,
			themes_json=excluded.themes_json, goal_hints_json=excluded.goal_hints_json,
			daily_signals_json=excluded.daily_signals_json, source_locked=excluded.source_locked,
			note_updated_at=excluded.note_updated_at, digested_at=excluded.digested_at,
			updated_at=excluded.updated_at
	`, d.NoteID, d.ContentHash, d.Summary,
		marshalStringSlice(d.Themes), marshalStringSlice(d.GoalHints), marshalStringSlice(d.DailySignals),
		d.SourceLocked, d.NoteUpdatedAt.UTC(), d.DigestedAt.UTC(), d.UpdatedAt.UTC())
	return err
}

// SyncDeleteNoteDigest removes a note digest during sync/restore without emitting to outbox.
func (s *scheduleStore) SyncDeleteNoteDigest(noteID string) error {
	_, err := s.db().Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, noteID)
	return err
}

// DeleteNoteDigests deletes digests for purged notes and records sync tombstones.
func (s *scheduleStore) DeleteNoteDigests(noteIDs []string) (int, error) {
	deleted := 0
	for _, nid := range noteIDs {
		res, err := s.db().Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, nid)
		if err != nil {
			return deleted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted++
			s.recordSync(SyncModNotes, "note_digest", nid, true)
		}
	}
	return deleted, nil
}

// ---------------------------------------------------------------- Planner Settings / Profile / Local

func (s *scheduleStore) GetPlannerSettings() (PlannerSettings, error) {
	out := DefaultPlannerSettings()
	ok, err := s.getAppSettingJSON(plannerSettingsKey, true, &out)
	if err != nil || !ok {
		return DefaultPlannerSettings(), err
	}
	out = normalizePlannerSettings(out)
	out.HasNoteUnlockPassword = out.NoteUnlockPassword != ""
	return out, nil
}

func (s *scheduleStore) SavePlannerSettings(in PlannerSettings, clearPassword bool) (PlannerSettings, error) {
	cur, err := s.GetPlannerSettings()
	if err != nil {
		return cur, err
	}
	in = normalizePlannerSettings(in)
	if in.NoteUnlockPassword == "" && !clearPassword {
		in.NoteUnlockPassword = cur.NoteUnlockPassword
	}
	in.HasNoteUnlockPassword = false
	if err := s.putAppSettingJSON(plannerSettingsKey, in, true, true); err != nil {
		return cur, err
	}
	in.HasNoteUnlockPassword = in.NoteUnlockPassword != ""
	return in, nil
}

// SyncSavePlannerSettings persists planner settings from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local NoteUnlockPassword is preserved untouched.
func (s *scheduleStore) SyncSavePlannerSettings(in PlannerSettings, includeSecrets bool) error {
	cur, _ := s.GetPlannerSettings()
	in = normalizePlannerSettings(in)
	if !includeSecrets {
		in.NoteUnlockPassword = cur.NoteUnlockPassword
	}
	in.HasNoteUnlockPassword = false
	return s.putAppSettingJSON(plannerSettingsKey, in, true, false)
}

func (s *scheduleStore) GetAIUserProfile() (AIUserProfile, error) {
	var p AIUserProfile
	ok, err := s.getAppSettingJSON(aiUserProfileKey, false, &p)
	if err != nil || !ok {
		return AIUserProfile{}, err
	}
	return p, nil
}

func (s *scheduleStore) SaveAIUserProfile(p AIUserProfile) error {
	p.Content = strings.TrimSpace(p.Content)
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	} else {
		p.UpdatedAt = p.UpdatedAt.UTC().Truncate(time.Second)
	}
	return s.putAppSettingJSON(aiUserProfileKey, p, false, true)
}

// MarkAIUserProfileNeedsRebuild flags the AI user profile for regeneration after notes/digests change.
func (s *scheduleStore) MarkAIUserProfileNeedsRebuild() error {
	p, err := s.GetAIUserProfile()
	if err != nil {
		return err
	}
	if p.Content == "" && len(p.Entries) == 0 && !p.NeedsRebuild {
		return nil
	}
	p.NeedsRebuild = true
	p.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	return s.SaveAIUserProfile(p)
}

// SyncSaveAIUserProfile persists AI user profile from sync/restore without emitting to outbox.
func (s *scheduleStore) SyncSaveAIUserProfile(p AIUserProfile) error {
	p.Content = strings.TrimSpace(p.Content)
	if !p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.UpdatedAt.UTC().Truncate(time.Second)
	}
	return s.putAppSettingJSON(aiUserProfileKey, p, false, false)
}

func (s *scheduleStore) GetPlannerLocal() (PlannerLocal, error) {
	loc := PlannerLocal{AutoGenOnThisDevice: true}
	ok, err := s.getAppSettingJSON(plannerLocalKey, false, &loc)
	if err != nil || !ok {
		return PlannerLocal{AutoGenOnThisDevice: true}, err
	}
	return loc, nil
}

func (s *scheduleStore) SavePlannerLocal(loc PlannerLocal) error {
	return s.putAppSettingJSON(plannerLocalKey, loc, false, false)
}

func noteExcerpt(plaintext string) string {
	s := strings.TrimSpace(strings.ReplaceAll(plaintext, "\n", " "))
	r := []rune(s)
	if len(r) <= 140 {
		return s
	}
	return string(r[:140]) + "…"
}
