package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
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

// Goal progress mode constants.
const (
	GoalProgressAuto   = "auto"
	GoalProgressManual = "manual"
)

// Goal represents a long-term goal or an optional short-term milestone nested one level under it.
type Goal struct {
	ID             string     `json:"id"`
	ParentID       string     `json:"parent_id"` // "" = top-level goal; non-empty = short-term stage/milestone
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Horizon        string     `json:"horizon"`  // long | quarterly | monthly | weekly | short
	Status         string     `json:"status"`   // active | paused | done | archived
	Priority       int        `json:"priority"` // 0 none | 1 low | 2 medium | 3 high
	TargetDate     *time.Time `json:"target_date,omitempty"`
	ProgressMode   string     `json:"progress_mode"`   // auto | manual
	ManualProgress int        `json:"manual_progress"` // 0..100
	Color          string     `json:"color"`
	ProjectID      string     `json:"project_id"` // weak cross-module ref
	NoteID         string     `json:"note_id"`    // weak cross-module ref
	SortOrder      int        `json:"sort_order"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	// Computed read-only fields (never synced):
	Progress    int `json:"progress,omitempty"`
	TodoTotal   int `json:"todo_total,omitempty"`
	TodoDone    int `json:"todo_done,omitempty"`
	StalledDays int `json:"stalled_days,omitempty"`
}

// DailyPlanItem is one recommended/adopted focus item inside a DailyPlan.
type DailyPlanItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	IsTop       bool   `json:"is_top"`
	EstMinutes  int    `json:"est_minutes"`
	Reason      string `json:"reason"`
	GoalID      string `json:"goal_id,omitempty"`
	SourceKind  string `json:"source_kind"` // todo | project_task | goal_new | practice | codelab | collect | rss | weekly
	SourceID    string `json:"source_id,omitempty"`
	TodoID      string `json:"todo_id,omitempty"`
	EventID     string `json:"event_id,omitempty"`
	Adopted     bool   `json:"adopted"`
	Dismissed   bool   `json:"dismissed"`
	SortOrder   int    `json:"sort_order"`
}

// GoalSuggestion is an AI-surfaced proposal (potential new goal, milestone, or stalled goal nudge).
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
	ID              string           `json:"id"`
	PlanDate        string           `json:"plan_date"`
	Status          string           `json:"status"` // draft | active
	Summary         string           `json:"summary"`
	FocusNote       string           `json:"focus_note"`
	Items           []DailyPlanItem  `json:"items"`
	GoalSuggestions []GoalSuggestion `json:"goal_suggestions"`
	SourcesUsed     []string         `json:"sources_used"`
	Model           string           `json:"model"`
	GeneratedAt     time.Time        `json:"generated_at"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

// DailyPlanID returns the deterministic UUIDv5 for a local date (YYYY-MM-DD) so two offline
// devices planning the same day converge onto one sync entity.
func DailyPlanID(planDate string) string {
	return SyncDeterministicUUID5("daily-plan", strings.TrimSpace(planDate))
}

// NoteDigest is a compact, content-hashed AI extraction for one note, shared across devices
// via SyncModNotes so unchanged notes are never re-read or re-billed for tokens.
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

// PlannerSources controls which Dashbord data sources feed AI planning and recommendations.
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
}

// DefaultPlannerSources enables every data source by default.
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
	}
}

// EnabledList returns canonical names of enabled sources in stable order.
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
	plannerLocalKey    = "planner_local" // strictly machine-local, NEVER synced
)

// PlannerSettings holds portable daily-planner preferences (synced via preferences module;
// NoteUnlockPassword is stored encrypted with panel master key and gated by sync_credentials).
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

// AIUserProfile is the compact, user-editable personal context profile distilled incrementally
// from non-excluded note digests (synced via preferences module).
type AIUserProfile struct {
	Content       string    `json:"content"`
	NeedsRebuild  bool      `json:"needs_rebuild"`
	DigestedCount int       `json:"digested_count"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PlannerLocal holds strictly machine-local scheduler state and counters (NEVER synced).
type PlannerLocal struct {
	AutoGenOnThisDevice bool      `json:"auto_gen_on_this_device"`
	LastAutoPlanDate    string    `json:"last_auto_plan_date,omitempty"`
	LastDigestRunAt     time.Time `json:"last_digest_run_at,omitempty"`
	LastDigestError     string    `json:"last_digest_error,omitempty"`
	LockedSkippedCount  int       `json:"locked_skipped_count,omitempty"`
}

func (s *Store) migratePlanner() error {
	_, err := s.db.Exec(`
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
`)
	return err
}

// ---------------------------------------------------------------- Goals CRUD

const goalCols = `id, parent_id, title, description, horizon, status, priority, target_date, progress_mode, manual_progress, color, project_id, note_id, sort_order, completed_at, created_at, updated_at`

func scanGoal(r rowScanner) (Goal, error) {
	var g Goal
	var targetDate, completedAt sql.NullTime
	err := r.Scan(
		&g.ID, &g.ParentID, &g.Title, &g.Description, &g.Horizon, &g.Status, &g.Priority,
		&targetDate, &g.ProgressMode, &g.ManualProgress, &g.Color, &g.ProjectID, &g.NoteID,
		&g.SortOrder, &completedAt, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		return g, err
	}
	g.TargetDate = sqlNullTime(targetDate)
	g.CompletedAt = sqlNullTime(completedAt)
	return g, nil
}

func (s *Store) validateGoal(g *Goal, old *Goal) error {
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
	if g.ProgressMode != GoalProgressManual {
		g.ProgressMode = GoalProgressAuto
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
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM schedule_goals WHERE parent_id=?`, old.ID).Scan(&childCount)
			if childCount > 0 {
				return errors.New("该目标下已有阶段子目标，不能降级为子目标")
			}
		}
	}
	// Weak cross-module refs: validate only on creation or when target changed (AGENTS.md 1.2-3).
	g.ProjectID = strings.TrimSpace(g.ProjectID)
	if g.ProjectID != "" && (old == nil || g.ProjectID != old.ProjectID) {
		if _, err := s.GetProject(g.ProjectID); err != nil {
			return errors.New("关联的项目不存在")
		}
	}
	g.NoteID = strings.TrimSpace(g.NoteID)
	if g.NoteID != "" && (old == nil || g.NoteID != old.NoteID) {
		if _, err := s.GetNote(g.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	return nil
}

// ListGoals returns all goals ordered by parent_id=”, sort_order, priority DESC, created_at ASC,
// enriched with computed progress, todo counts, and stalled days.
func (s *Store) ListGoals() ([]Goal, error) {
	rows, err := s.db.Query(`SELECT ` + goalCols + ` FROM schedule_goals ORDER BY sort_order ASC, priority DESC, created_at ASC`)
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
	s.enrichGoalStats(out, time.Now().UTC())
	return out, nil
}

// ListAllGoalsForSync returns raw goal rows without computed fields (parents before children).
func (s *Store) ListAllGoalsForSync() ([]Goal, error) {
	rows, err := s.db.Query(`SELECT ` + goalCols + ` FROM schedule_goals ORDER BY CASE WHEN parent_id='' THEN 0 ELSE 1 END, sort_order ASC, created_at ASC, id ASC`)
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

func (s *Store) enrichGoalStats(goals []Goal, now time.Time) {
	if len(goals) == 0 {
		return
	}
	type stat struct {
		total   int
		done    int
		lastAct time.Time
	}
	todoStats := map[string]*stat{}
	if rows, err := s.db.Query(`SELECT goal_id, done, updated_at, done_at FROM schedule_todos WHERE goal_id IS NOT NULL AND goal_id != ''`); err == nil {
		for rows.Next() {
			var gid string
			var done bool
			var upd time.Time
			var doneAt sql.NullTime
			if rows.Scan(&gid, &done, &upd, &doneAt) == nil {
				st := todoStats[gid]
				if st == nil {
					st = &stat{}
					todoStats[gid] = st
				}
				st.total++
				if done {
					st.done++
				}
				act := upd.UTC()
				if doneAt.Valid && doneAt.Time.UTC().After(act) {
					act = doneAt.Time.UTC()
				}
				if act.After(st.lastAct) {
					st.lastAct = act
				}
			}
		}
		_ = rows.Close()
	}

	projStats := map[string][2]int{}
	if rows, err := s.db.Query(`SELECT project_id, status FROM projects_tasks`); err == nil {
		for rows.Next() {
			var pid, status string
			if rows.Scan(&pid, &status) == nil {
				c := projStats[pid]
				c[0]++
				if status == TaskDone {
					c[1]++
				}
				projStats[pid] = c
			}
		}
		_ = rows.Close()
	}

	// First compute leaf / direct progress and activity.
	idxByID := make(map[string]int, len(goals))
	childrenByParent := map[string][]int{}
	lastActByIdx := make([]time.Time, len(goals))
	for i := range goals {
		idxByID[goals[i].ID] = i
		if goals[i].ParentID != "" {
			childrenByParent[goals[i].ParentID] = append(childrenByParent[goals[i].ParentID], i)
		}
		lastAct := goals[i].UpdatedAt.UTC()
		if st := todoStats[goals[i].ID]; st != nil {
			goals[i].TodoTotal = st.total
			goals[i].TodoDone = st.done
			if st.lastAct.After(lastAct) {
				lastAct = st.lastAct
			}
		}
		lastActByIdx[i] = lastAct
		if goals[i].Status == GoalStatusDone {
			goals[i].Progress = 100
		} else if goals[i].ProgressMode == GoalProgressManual {
			goals[i].Progress = goals[i].ManualProgress
		} else if goals[i].TodoTotal > 0 {
			goals[i].Progress = int(math.Round(float64(goals[i].TodoDone) * 100 / float64(goals[i].TodoTotal)))
		} else if goals[i].ProjectID != "" {
			if pc, ok := projStats[goals[i].ProjectID]; ok && pc[0] > 0 {
				goals[i].Progress = int(math.Round(float64(pc[1]) * 100 / float64(pc[0])))
			}
		}
	}

	// Second pass: aggregate children into top-level parent goals.
	for i := range goals {
		children := childrenByParent[goals[i].ID]
		if len(children) > 0 {
			sumProg := 0
			cnt := 0
			for _, ci := range children {
				goals[i].TodoTotal += goals[ci].TodoTotal
				goals[i].TodoDone += goals[ci].TodoDone
				if lastActByIdx[ci].After(lastActByIdx[i]) {
					lastActByIdx[i] = lastActByIdx[ci]
				}
				if goals[ci].Status != GoalStatusArchived {
					sumProg += goals[ci].Progress
					cnt++
				}
			}
			if goals[i].Status == GoalStatusDone {
				goals[i].Progress = 100
			} else if goals[i].ProgressMode == GoalProgressAuto && cnt > 0 {
				goals[i].Progress = int(math.Round(float64(sumProg) / float64(cnt)))
			}
		}
		if goals[i].Status == GoalStatusActive && !lastActByIdx[i].IsZero() && now.After(lastActByIdx[i]) {
			goals[i].StalledDays = int(now.Sub(lastActByIdx[i]).Hours() / 24)
		}
	}
}

func (s *Store) GetGoal(id string) (*Goal, error) {
	g, err := scanGoal(s.db.QueryRow(`SELECT `+goalCols+` FROM schedule_goals WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	list := []Goal{g}
	s.enrichGoalStats(list, time.Now().UTC())
	return &list[0], nil
}

func (s *Store) CreateGoal(g Goal) (*Goal, error) {
	if err := s.validateGoal(&g, nil); err != nil {
		return nil, err
	}
	g.ID = uuid.NewString()
	now := time.Now().UTC()
	if g.SortOrder == 0 {
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_goals WHERE parent_id=?`, g.ParentID).Scan(&g.SortOrder)
	}
	if g.Status == GoalStatusDone && g.CompletedAt == nil {
		g.CompletedAt = &now
	}
	g.CreatedAt, g.UpdatedAt = now, now
	_, err := s.db.Exec(
		`INSERT INTO schedule_goals (`+goalCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, g.SortOrder, timeArg(g.CompletedAt), g.CreatedAt, g.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "goal", g.ID, false)
	return s.GetGoal(g.ID)
}

func (s *Store) UpdateGoal(id string, g Goal) (*Goal, error) {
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
	_, err = s.db.Exec(
		`UPDATE schedule_goals SET parent_id=?, title=?, description=?, horizon=?, status=?, priority=?, target_date=?, progress_mode=?, manual_progress=?, color=?, project_id=?, note_id=?, sort_order=?, completed_at=?, updated_at=? WHERE id=?`,
		g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, sortOrder, timeArg(completedAt), now, id,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "goal", id, false)
	return s.GetGoal(id)
}

// DeleteGoal removes the goal, detaches child goals to root (or deletes them if cascadeChildren=true),
// and clears goal_id on linked schedule_todos without deleting any todos.
func (s *Store) DeleteGoal(id string, cascadeChildren bool) error {
	if _, err := s.GetGoal(id); err != nil {
		return err
	}
	tx, err := s.db.Begin()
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
		s.RecordSyncChange(SyncModSchedule, "goal", gid, true)
	}
	for _, cid := range promotedChildIDs {
		s.RecordSyncChange(SyncModSchedule, "goal", cid, false)
	}
	for _, tid := range affectedTodos {
		s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
	}
	return nil
}

// SyncUpsertGoal upserts a goal from sync/restore without emitting to outbox or validating weak refs.
func (s *Store) SyncUpsertGoal(g Goal) error {
	if g.Horizon == "" {
		g.Horizon = GoalHorizonShort
	}
	if g.Status == "" {
		g.Status = GoalStatusActive
	}
	if g.ProgressMode != GoalProgressManual {
		g.ProgressMode = GoalProgressAuto
	}
	now := time.Now().UTC()
	if g.CreatedAt.IsZero() {
		g.CreatedAt = now
	}
	if g.UpdatedAt.IsZero() {
		g.UpdatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO schedule_goals (`+goalCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id=excluded.parent_id, title=excluded.title, description=excluded.description,
			horizon=excluded.horizon, status=excluded.status, priority=excluded.priority,
			target_date=excluded.target_date, progress_mode=excluded.progress_mode,
			manual_progress=excluded.manual_progress, color=excluded.color,
			project_id=excluded.project_id, note_id=excluded.note_id,
			sort_order=excluded.sort_order, completed_at=excluded.completed_at,
			updated_at=excluded.updated_at
	`, g.ID, g.ParentID, g.Title, g.Description, g.Horizon, g.Status, g.Priority,
		timeArg(g.TargetDate), g.ProgressMode, g.ManualProgress, g.Color,
		g.ProjectID, g.NoteID, g.SortOrder, timeArg(g.CompletedAt), g.CreatedAt.UTC(), g.UpdatedAt.UTC())
	return err
}

// SyncDeleteGoal deletes a goal from sync without emitting to outbox.
func (s *Store) SyncDeleteGoal(id string) error {
	_, _ = s.db.Exec(`UPDATE schedule_todos SET goal_id='' WHERE goal_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM schedule_goals WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Daily Plans CRUD

const dailyPlanCols = `id, plan_date, status, summary, focus_note, items_json, goal_suggestions_json, sources_used_json, model, generated_at, created_at, updated_at`

func scanDailyPlan(r rowScanner) (DailyPlan, error) {
	var p DailyPlan
	var itemsRaw, suggRaw, srcRaw string
	err := r.Scan(
		&p.ID, &p.PlanDate, &p.Status, &p.Summary, &p.FocusNote,
		&itemsRaw, &suggRaw, &srcRaw, &p.Model, &p.GeneratedAt, &p.CreatedAt, &p.UpdatedAt,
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

func (s *Store) GetDailyPlanByDate(planDate string) (*DailyPlan, error) {
	p, err := scanDailyPlan(s.db.QueryRow(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans WHERE plan_date=?`, strings.TrimSpace(planDate)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetDailyPlan(id string) (*DailyPlan, error) {
	p, err := scanDailyPlan(s.db.QueryRow(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) ListDailyPlans(limit int) ([]DailyPlan, error) {
	if limit <= 0 {
		limit = 14
	}
	rows, err := s.db.Query(`SELECT `+dailyPlanCols+` FROM schedule_daily_plans ORDER BY plan_date DESC LIMIT ?`, limit)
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

func (s *Store) ListAllDailyPlansForSync() ([]DailyPlan, error) {
	rows, err := s.db.Query(`SELECT ` + dailyPlanCols + ` FROM schedule_daily_plans ORDER BY plan_date ASC, id ASC`)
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

// SaveDailyPlan creates or replaces the plan for planDate and records a sync change under its deterministic ID.
func (s *Store) SaveDailyPlan(p DailyPlan) (*DailyPlan, error) {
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
	s.RecordSyncChange(SyncModSchedule, "daily_plan", p.ID, false)
	return s.GetDailyPlan(p.ID)
}

func (s *Store) DeleteDailyPlan(id string) error {
	res, err := s.db.Exec(`DELETE FROM schedule_daily_plans WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModSchedule, "daily_plan", id, true)
	return nil
}

func (s *Store) SyncUpsertDailyPlan(p DailyPlan) error {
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
	_, err := s.db.Exec(`
		INSERT INTO schedule_daily_plans (`+dailyPlanCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			plan_date=excluded.plan_date, status=excluded.status, summary=excluded.summary,
			focus_note=excluded.focus_note, items_json=excluded.items_json,
			goal_suggestions_json=excluded.goal_suggestions_json,
			sources_used_json=excluded.sources_used_json, model=excluded.model,
			generated_at=excluded.generated_at, updated_at=excluded.updated_at
	`, p.ID, p.PlanDate, p.Status, p.Summary, p.FocusNote,
		string(itemsJSON), string(suggJSON), string(srcJSON), p.Model,
		p.GeneratedAt.UTC(), p.CreatedAt.UTC(), p.UpdatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteDailyPlan(id string) error {
	_, err := s.db.Exec(`DELETE FROM schedule_daily_plans WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Note Digests CRUD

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

func (s *Store) GetNoteDigest(noteID string) (*NoteDigest, error) {
	d, err := scanNoteDigest(s.db.QueryRow(`SELECT `+noteDigestCols+` FROM schedule_note_digests WHERE note_id=?`, noteID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Store) ListNoteDigests(limit int) ([]NoteDigest, error) {
	q := `SELECT ` + noteDigestCols + ` FROM schedule_note_digests ORDER BY note_updated_at DESC, note_id ASC`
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

func (s *Store) ListAllNoteDigestsMap() (map[string]NoteDigest, error) {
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

func (s *Store) UpsertNoteDigest(d NoteDigest) error {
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
	s.RecordSyncChange(SyncModNotes, "note_digest", d.NoteID, false)
	return nil
}

func (s *Store) DeleteNoteDigest(noteID string) error {
	res, err := s.db.Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, noteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.RecordSyncChange(SyncModNotes, "note_digest", noteID, true)
	}
	return nil
}

func (s *Store) DeleteNoteDigests(noteIDs []string) (int, error) {
	deleted := 0
	for _, nid := range noteIDs {
		res, err := s.db.Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, nid)
		if err != nil {
			return deleted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted++
			s.RecordSyncChange(SyncModNotes, "note_digest", nid, true)
		}
	}
	return deleted, nil
}

func (s *Store) SyncUpsertNoteDigest(d NoteDigest) error {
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

func (s *Store) SyncDeleteNoteDigest(noteID string) error {
	_, err := s.db.Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, noteID)
	return err
}

// ---------------------------------------------------------------- Planner Settings / Profile / Local

func (s *Store) GetPlannerSettings() (PlannerSettings, error) {
	out := DefaultPlannerSettings()
	ok, err := s.getEncryptedSetting(plannerSettingsKey, &out)
	if err != nil || !ok {
		return DefaultPlannerSettings(), err
	}
	out = normalizePlannerSettings(out)
	out.HasNoteUnlockPassword = out.NoteUnlockPassword != ""
	return out, nil
}

// SavePlannerSettings persists portable planner settings (encrypted at rest because of NoteUnlockPassword).
// Empty NoteUnlockPassword preserves the existing saved password unless clearPassword is true.
func (s *Store) SavePlannerSettings(in PlannerSettings, clearPassword bool) (PlannerSettings, error) {
	cur, err := s.GetPlannerSettings()
	if err != nil {
		return cur, err
	}
	in = normalizePlannerSettings(in)
	if in.NoteUnlockPassword == "" && !clearPassword {
		in.NoteUnlockPassword = cur.NoteUnlockPassword
	}
	in.HasNoteUnlockPassword = false
	if err := s.saveEncryptedSetting(plannerSettingsKey, in); err != nil {
		return cur, err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", plannerSettingsKey, false)
	in.HasNoteUnlockPassword = in.NoteUnlockPassword != ""
	return in, nil
}

// SyncSavePlannerSettings persists planner settings from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local NoteUnlockPassword is preserved untouched.
func (s *Store) SyncSavePlannerSettings(in PlannerSettings, includeSecrets bool) error {
	cur, _ := s.GetPlannerSettings()
	in = normalizePlannerSettings(in)
	if !includeSecrets {
		in.NoteUnlockPassword = cur.NoteUnlockPassword
	}
	in.HasNoteUnlockPassword = false
	return s.saveEncryptedSetting(plannerSettingsKey, in)
}

func (s *Store) GetAIUserProfile() (AIUserProfile, error) {
	var p AIUserProfile
	ok, err := s.GetAppSettingJSON(aiUserProfileKey, &p)
	if err != nil || !ok {
		return AIUserProfile{}, err
	}
	return p, nil
}

func (s *Store) SaveAIUserProfile(p AIUserProfile) error {
	p.Content = strings.TrimSpace(p.Content)
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	} else {
		p.UpdatedAt = p.UpdatedAt.UTC().Truncate(time.Second)
	}
	if err := s.SyncSaveAIUserProfile(p); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", aiUserProfileKey, false)
	return nil
}

func (s *Store) MarkAIUserProfileNeedsRebuild() error {
	p, err := s.GetAIUserProfile()
	if err != nil {
		return err
	}
	if p.Content == "" && !p.NeedsRebuild {
		return nil
	}
	p.NeedsRebuild = true
	p.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	return s.SaveAIUserProfile(p)
}

func (s *Store) SyncSaveAIUserProfile(p AIUserProfile) error {
	p.Content = strings.TrimSpace(p.Content)
	if !p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.UpdatedAt.UTC().Truncate(time.Second)
	}
	return s.SaveAppSettingJSON(aiUserProfileKey, p)
}

func (s *Store) GetPlannerLocal() (PlannerLocal, error) {
	loc := PlannerLocal{AutoGenOnThisDevice: true}
	ok, err := s.GetAppSettingJSON(plannerLocalKey, &loc)
	if err != nil || !ok {
		return PlannerLocal{AutoGenOnThisDevice: true}, err
	}
	return loc, nil
}

func (s *Store) SavePlannerLocal(loc PlannerLocal) error {
	// Strictly machine-local: NEVER calls RecordSyncChange!
	return s.SaveAppSettingJSON(plannerLocalKey, loc)
}

// Helper for stable sorted string slice normalization in tests/adapters.
func SortedUniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
