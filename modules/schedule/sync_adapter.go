// 日程同步适配器负责便携投影、远端合入及快照恢复，时间块的弱引用随块本身往返。
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/schedule/domain"
)

// Compile-time sync interface assertions.
var (
	_ syncer.Adapter          = (*SyncAdapter)(nil)
	_ syncer.ConflictResolver = (*SyncAdapter)(nil)
)

// SyncAdapter syncs schedule_events, schedule_todo_lists, schedule_todos (with embedded subtasks),
// schedule_goals, and schedule_daily_plans using HLC LWW, commutative subtask/plan merges, and
// weak cross-module IDs (note_id / project_id / list_id).
//
// Wire payloads and canonical hashes are 100% byte-compatible with flagship Dashbord's R2 sync format.
type SyncAdapter struct {
	st *scheduleStore
}

// NewSyncAdapter constructs a SyncAdapter backed by scheduleStore.
func NewSyncAdapter(st *scheduleStore) *SyncAdapter {
	return &SyncAdapter{st: st}
}

// NewSyncAdapterFromStore constructs a SyncAdapter directly from a Workbench Kernel Store.
func NewSyncAdapterFromStore(wb *wbstore.Store) *SyncAdapter {
	return &SyncAdapter{st: newScheduleStore(wb)}
}

func (a *SyncAdapter) Module() string { return SyncModSchedule }

type scheduleEventPayload struct {
	Title          string         `json:"title"`
	Description    string         `json:"description"`
	StartAt        time.Time      `json:"start_at"`
	EndAt          time.Time      `json:"end_at"`
	AllDay         bool           `json:"all_day"`
	Location       string         `json:"location"`
	RemindMinutes  int            `json:"remind_minutes"`
	Repeat         string         `json:"repeat"`
	RepeatUntil    *time.Time     `json:"repeat_until,omitempty"`
	NoteID         string         `json:"note_id,omitempty"`
	ProjectID      string         `json:"project_id,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	RepeatInterval int            `json:"repeat_interval,omitempty"`
	RepeatDays     []int          `json:"repeat_days,omitempty"`
	ExDates        []string       `json:"exdates,omitempty"`
	SeriesID       string         `json:"series_id,omitempty"`
	OccurrenceDate string         `json:"occurrence_date,omitempty"`
	Busy           *bool          `json:"busy,omitempty"`
	EventTZ        string         `json:"event_tz,omitempty"`
	Reminders      []ReminderRule `json:"reminders,omitempty"`
	DeletedAt      *time.Time     `json:"deleted_at,omitempty"`
	DeleteBatchID  string         `json:"delete_batch_id,omitempty"`
}

type todoListPayload struct {
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	Icon      string    `json:"icon"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

type todoSubtaskPayload struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Done        bool       `json:"done"`
	Status      string     `json:"status,omitempty"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	PlannedDate string     `json:"planned_date,omitempty"`
	EstMinutes  int        `json:"est_minutes,omitempty"`
	SortOrder   int        `json:"sort_order"`
	CreatedAt   time.Time  `json:"created_at"`
}

type scheduleTodoPayload struct {
	ListID           string               `json:"list_id,omitempty"`
	Title            string               `json:"title"`
	Description      string               `json:"description"`
	Done             bool                 `json:"done"`
	DoneAt           *time.Time           `json:"done_at,omitempty"`
	Status           string               `json:"status,omitempty"`
	PlannedDate      string               `json:"planned_date,omitempty"`
	EstMinutes       int                  `json:"est_minutes,omitempty"`
	WaitingUntil     *time.Time           `json:"waiting_until,omitempty"`
	AbandonReason    string               `json:"abandon_reason,omitempty"`
	Priority         int                  `json:"priority"`
	Tags             []string             `json:"tags"`
	DueAt            *time.Time           `json:"due_at,omitempty"`
	AllDay           bool                 `json:"all_day"`
	RemindMinutes    int                  `json:"remind_minutes"`
	Reminders        []ReminderRule       `json:"reminders,omitempty"`
	Repeat           string               `json:"repeat"`
	RepeatUntil      *time.Time           `json:"repeat_until,omitempty"`
	RepeatMode       string               `json:"repeat_mode,omitempty"`
	InvalidDayPolicy string               `json:"invalid_day_policy,omitempty"`
	RepeatPaused     bool                 `json:"repeat_paused,omitempty"`
	RepeatSeriesID   string               `json:"repeat_series_id,omitempty"`
	NoteID           string               `json:"note_id,omitempty"`
	ProjectID        string               `json:"project_id,omitempty"`
	GoalID           string               `json:"goal_id,omitempty"`
	Targets          []PlanTarget         `json:"targets,omitempty"`
	SortOrder        int                  `json:"sort_order"`
	RepeatDay        int                  `json:"repeat_day,omitempty"`
	RepeatFrom       string               `json:"repeat_from,omitempty"`
	RepeatInterval   int                  `json:"repeat_interval,omitempty"`
	RepeatDays       []int                `json:"repeat_days,omitempty"`
	DeletedAt        *time.Time           `json:"deleted_at,omitempty"`
	DeleteBatchID    string               `json:"delete_batch_id,omitempty"`
	Subtasks         []todoSubtaskPayload `json:"subtasks"`
	CreatedAt        time.Time            `json:"created_at"`
}

type goalPayload struct {
	ParentID           string     `json:"parent_id,omitempty"`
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
	Color              string     `json:"color,omitempty"`
	ProjectID          string     `json:"project_id,omitempty"`
	NoteID             string     `json:"note_id,omitempty"`
	SortOrder          int        `json:"sort_order"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	DeletedAt          *time.Time `json:"deleted_at,omitempty"`
	DeleteBatchID      string     `json:"delete_batch_id,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

type dailyPlanPayload struct {
	PlanDate        string                       `json:"plan_date"`
	PlanTimezone    string                       `json:"plan_timezone,omitempty"`
	Status          string                       `json:"status"`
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
}

// timeBlockPayload 仅保存可跨设备恢复的时间块字段。旧块省略来源版本与批次数量，保持原摘要。
type timeBlockPayload struct {
	TodoID         string     `json:"todo_id,omitempty"`
	SubtaskID      string     `json:"subtask_id,omitempty"`
	ExternalSource string     `json:"external_source,omitempty"`
	ExternalRef    string     `json:"external_ref,omitempty"`
	PlanDate       string     `json:"plan_date"`
	Title          string     `json:"title"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	Locked         bool       `json:"locked,omitempty"`
	ManagedMode    string     `json:"managed_mode,omitempty"`
	Busy           bool       `json:"busy"`
	Status         string     `json:"status,omitempty"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	DeleteBatchID  string     `json:"delete_batch_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`

	ExternalVersion   *time.Time `json:"external_version,omitempty"`
	ExternalBatchSize int        `json:"external_batch_size,omitempty"`
}

type globalSnoozePayload struct {
	EntityType    string    `json:"entity_type"`
	EntityID      string    `json:"entity_id"`
	OccurrenceKey string    `json:"occurrence_key,omitempty"`
	RuleID        string    `json:"rule_id,omitempty"`
	FireAt        time.Time `json:"fire_at"`
	Version       int       `json:"version"`
	Dismissed     bool      `json:"dismissed,omitempty"`
}

func truncTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

func payloadInterval(n int) int {
	if n <= 1 {
		return 0
	}
	return n
}

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}

func fromSchedulePayload(id string, p scheduleEventPayload, updatedAt time.Time) ScheduleEvent {
	return ScheduleEvent{
		ID: id, Title: p.Title, Description: p.Description,
		StartAt: p.StartAt, EndAt: p.EndAt, AllDay: p.AllDay, Location: p.Location,
		RemindMinutes: p.RemindMinutes, Repeat: p.Repeat, RepeatUntil: p.RepeatUntil,
		RepeatInterval: p.RepeatInterval, RepeatDays: p.RepeatDays, ExDates: p.ExDates,
		SeriesID: p.SeriesID, OccurrenceDate: p.OccurrenceDate,
		NoteID: p.NoteID, ProjectID: p.ProjectID, Busy: p.Busy, EventTZ: p.EventTZ,
		Reminders: p.Reminders, DeletedAt: p.DeletedAt, DeleteBatchID: p.DeleteBatchID,
		CreatedAt: p.CreatedAt, UpdatedAt: updatedAt,
	}
}

func toSchedulePayload(e ScheduleEvent) scheduleEventPayload {
	return scheduleEventPayload{
		Title:          e.Title,
		Description:    e.Description,
		StartAt:        e.StartAt.UTC().Truncate(time.Second),
		EndAt:          e.EndAt.UTC().Truncate(time.Second),
		AllDay:         e.AllDay,
		Location:       e.Location,
		RemindMinutes:  e.RemindMinutes,
		Repeat:         e.Repeat,
		RepeatUntil:    truncTimePtr(e.RepeatUntil),
		NoteID:         e.NoteID,
		ProjectID:      e.ProjectID,
		CreatedAt:      e.CreatedAt.UTC().Truncate(time.Second),
		RepeatInterval: payloadInterval(e.RepeatInterval),
		RepeatDays:     e.RepeatDays,
		ExDates:        e.ExDates,
		SeriesID:       e.SeriesID,
		OccurrenceDate: e.OccurrenceDate,
		Busy:           e.Busy,
		EventTZ:        e.EventTZ,
		Reminders:      e.Reminders,
		DeletedAt:      truncTimePtr(e.DeletedAt),
		DeleteBatchID:  e.DeleteBatchID,
	}
}

func toTodoListPayload(l TodoList) todoListPayload {
	return todoListPayload{
		Name:      l.Name,
		Color:     l.Color,
		Icon:      l.Icon,
		SortOrder: l.SortOrder,
		CreatedAt: l.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toScheduleTodoPayload(t ScheduleTodo) scheduleTodoPayload {
	tags := t.Tags
	if tags == nil {
		tags = []string{}
	}
	subs := make([]todoSubtaskPayload, 0, len(t.Subtasks))
	for _, st := range t.Subtasks {
		stStatus := st.Status
		if stStatus == TodoStatusTodo && !st.Done || stStatus == TodoStatusDone && st.Done {
			stStatus = ""
		}
		subs = append(subs, todoSubtaskPayload{
			ID:          st.ID,
			Title:       st.Title,
			Done:        st.Done,
			Status:      stStatus,
			DueAt:       truncTimePtr(st.DueAt),
			PlannedDate: st.PlannedDate,
			EstMinutes:  st.EstMinutes,
			SortOrder:   st.SortOrder,
			CreatedAt:   st.CreatedAt.UTC().Truncate(time.Millisecond),
		})
	}
	status := t.Status
	if (status == TodoStatusTodo && !t.Done) || (status == TodoStatusDone && t.Done) {
		status = ""
	}
	repeatMode := t.RepeatMode
	if repeatMode == "fixed" {
		repeatMode = ""
	}
	invPolicy := t.InvalidDayPolicy
	if invPolicy == "clamp" {
		invPolicy = ""
	}
	return scheduleTodoPayload{
		ListID:           t.ListID,
		Title:            t.Title,
		Description:      t.Description,
		Done:             t.Done,
		DoneAt:           truncTimePtr(t.DoneAt),
		Status:           status,
		PlannedDate:      t.PlannedDate,
		EstMinutes:       t.EstMinutes,
		WaitingUntil:     truncTimePtr(t.WaitingUntil),
		AbandonReason:    t.AbandonReason,
		Priority:         t.Priority,
		Tags:             tags,
		DueAt:            truncTimePtr(t.DueAt),
		AllDay:           t.AllDay,
		RemindMinutes:    t.RemindMinutes,
		Reminders:        t.Reminders,
		Repeat:           t.Repeat,
		RepeatUntil:      truncTimePtr(t.RepeatUntil),
		RepeatMode:       repeatMode,
		InvalidDayPolicy: invPolicy,
		RepeatPaused:     t.RepeatPaused,
		RepeatSeriesID:   t.RepeatSeriesID,
		NoteID:           t.NoteID,
		ProjectID:        t.ProjectID,
		GoalID:           t.GoalID,
		Targets:          normalizePlanTargets(t.Targets),
		SortOrder:        t.SortOrder,
		RepeatDay:        t.RepeatDay,
		RepeatFrom:       t.RepeatFrom,
		RepeatInterval:   payloadInterval(t.RepeatInterval),
		RepeatDays:       t.RepeatDays,
		DeletedAt:        truncTimePtr(t.DeletedAt),
		DeleteBatchID:    t.DeleteBatchID,
		Subtasks:         subs,
		CreatedAt:        t.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromScheduleTodoPayload(id string, p scheduleTodoPayload) ScheduleTodo {
	subs := make([]TodoSubtask, 0, len(p.Subtasks))
	for _, st := range p.Subtasks {
		subs = append(subs, TodoSubtask{
			ID:          st.ID,
			TodoID:      id,
			Title:       st.Title,
			Done:        st.Done,
			Status:      st.Status,
			DueAt:       st.DueAt,
			PlannedDate: st.PlannedDate,
			EstMinutes:  st.EstMinutes,
			SortOrder:   st.SortOrder,
			CreatedAt:   st.CreatedAt,
		})
	}
	status := p.Status
	if status == "" {
		if p.Done {
			status = TodoStatusDone
		} else {
			status = TodoStatusTodo
		}
	}
	return ScheduleTodo{
		ID:               id,
		ListID:           p.ListID,
		Title:            p.Title,
		Description:      p.Description,
		Done:             p.Done || status == TodoStatusDone,
		DoneAt:           p.DoneAt,
		Status:           status,
		PlannedDate:      p.PlannedDate,
		EstMinutes:       p.EstMinutes,
		WaitingUntil:     p.WaitingUntil,
		AbandonReason:    p.AbandonReason,
		Priority:         p.Priority,
		Tags:             p.Tags,
		DueAt:            p.DueAt,
		AllDay:           p.AllDay,
		RemindMinutes:    p.RemindMinutes,
		Reminders:        p.Reminders,
		Repeat:           p.Repeat,
		RepeatUntil:      p.RepeatUntil,
		RepeatMode:       p.RepeatMode,
		InvalidDayPolicy: p.InvalidDayPolicy,
		RepeatPaused:     p.RepeatPaused,
		RepeatSeriesID:   p.RepeatSeriesID,
		NoteID:           p.NoteID,
		ProjectID:        p.ProjectID,
		GoalID:           p.GoalID,
		Targets:          normalizePlanTargets(p.Targets),
		SortOrder:        p.SortOrder,
		RepeatDay:        p.RepeatDay,
		RepeatFrom:       p.RepeatFrom,
		RepeatInterval:   p.RepeatInterval,
		RepeatDays:       p.RepeatDays,
		DeletedAt:        p.DeletedAt,
		DeleteBatchID:    p.DeleteBatchID,
		Subtasks:         subs,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        time.Now().UTC(),
	}
}

func toGoalPayload(g Goal) goalPayload {
	return goalPayload{
		ParentID:           g.ParentID,
		Title:              g.Title,
		Description:        g.Description,
		Horizon:            g.Horizon,
		Status:             g.Status,
		Priority:           g.Priority,
		TargetDate:         truncTimePtr(g.TargetDate),
		ProgressMode:       g.ProgressMode,
		ManualProgress:     g.ManualProgress,
		Weight:             g.Weight,
		DirectWeight:       g.DirectWeight,
		MetricUnit:         g.MetricUnit,
		MetricTarget:       g.MetricTarget,
		MetricCurrent:      g.MetricCurrent,
		AcceptanceCriteria: g.AcceptanceCriteria,
		Color:              g.Color,
		ProjectID:          g.ProjectID,
		NoteID:             g.NoteID,
		SortOrder:          g.SortOrder,
		CompletedAt:        truncTimePtr(g.CompletedAt),
		DeletedAt:          truncTimePtr(g.DeletedAt),
		DeleteBatchID:      g.DeleteBatchID,
		CreatedAt:          g.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromGoalPayload(id string, p goalPayload, updatedAt time.Time) Goal {
	return Goal{
		ID:                 id,
		ParentID:           p.ParentID,
		Title:              p.Title,
		Description:        p.Description,
		Horizon:            p.Horizon,
		Status:             p.Status,
		Priority:           p.Priority,
		TargetDate:         p.TargetDate,
		ProgressMode:       p.ProgressMode,
		ManualProgress:     p.ManualProgress,
		Weight:             p.Weight,
		DirectWeight:       p.DirectWeight,
		MetricUnit:         p.MetricUnit,
		MetricTarget:       p.MetricTarget,
		MetricCurrent:      p.MetricCurrent,
		AcceptanceCriteria: p.AcceptanceCriteria,
		Color:              p.Color,
		ProjectID:          p.ProjectID,
		NoteID:             p.NoteID,
		SortOrder:          p.SortOrder,
		CompletedAt:        p.CompletedAt,
		DeletedAt:          p.DeletedAt,
		DeleteBatchID:      p.DeleteBatchID,
		CreatedAt:          p.CreatedAt,
		UpdatedAt:          updatedAt,
	}
}

func toDailyPlanPayload(p DailyPlan) dailyPlanPayload {
	items := make([]DailyPlanItem, len(p.Items))
	for i, it := range p.Items {
		it.Targets = normalizePlanTargets(it.Targets)
		items[i] = it
	}
	sugg := p.GoalSuggestions
	if sugg == nil {
		sugg = []GoalSuggestion{}
	}
	srcs := p.SourcesUsed
	if srcs == nil {
		srcs = []string{}
	}
	var rv *DailyReviewRecord
	if p.Review != nil {
		cp := *p.Review
		if !cp.UpdatedAt.IsZero() {
			cp.UpdatedAt = cp.UpdatedAt.UTC().Truncate(time.Second)
		}
		rv = &cp
	}
	var baseSnap *domain.PlanBaselineSnapshot
	if p.Baseline != nil {
		cp := *p.Baseline
		cp.ConfirmedAt = cp.ConfirmedAt.UTC().Truncate(time.Second)
		baseSnap = &cp
	}
	return dailyPlanPayload{
		PlanDate:        p.PlanDate,
		PlanTimezone:    p.PlanTimezone,
		Status:          p.Status,
		Summary:         p.Summary,
		FocusNote:       p.FocusNote,
		Items:           items,
		GoalSuggestions: sugg,
		SourcesUsed:     srcs,
		LockedFocusIDs:  p.LockedFocusIDs,
		Baseline:        baseSnap,
		Changes:         p.Changes,
		Review:          rv,
		Model:           p.Model,
		GeneratedAt:     p.GeneratedAt.UTC().Truncate(time.Second),
		CreatedAt:       p.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromDailyPlanPayload(id string, p dailyPlanPayload, updatedAt time.Time) DailyPlan {
	return DailyPlan{
		ID:              id,
		PlanDate:        p.PlanDate,
		PlanTimezone:    p.PlanTimezone,
		Status:          p.Status,
		Summary:         p.Summary,
		FocusNote:       p.FocusNote,
		Items:           p.Items,
		GoalSuggestions: p.GoalSuggestions,
		SourcesUsed:     p.SourcesUsed,
		LockedFocusIDs:  p.LockedFocusIDs,
		Baseline:        p.Baseline,
		Changes:         p.Changes,
		Review:          p.Review,
		Model:           p.Model,
		GeneratedAt:     p.GeneratedAt,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       updatedAt,
	}
}

// toTimeBlockPayload 接收 b（TimeBlock），返回便携投影，无数据库访问或错误。
// 来源版本由仓储按 UTC 读取，保留亚秒精度以区分短时间内的结束和重开。旧块省略该字段，保持原摘要。
func toTimeBlockPayload(b TimeBlock) timeBlockPayload {
	mode := b.ManagedMode
	if mode == "manual" {
		mode = ""
	}
	status := b.Status
	if status == "planned" {
		status = ""
	}
	return timeBlockPayload{
		TodoID:         b.TodoID,
		SubtaskID:      b.SubtaskID,
		ExternalSource: b.ExternalSource,
		ExternalRef:    b.ExternalRef,
		PlanDate:       b.PlanDate,
		Title:          b.Title,
		StartAt:        b.StartAt.UTC().Truncate(time.Second),
		EndAt:          b.EndAt.UTC().Truncate(time.Second),
		Locked:         b.Locked,
		ManagedMode:    mode,
		Busy:           b.Busy,
		Status:         status,
		DeletedAt:      truncTimePtr(b.DeletedAt),
		DeleteBatchID:  b.DeleteBatchID,
		CreatedAt:      b.CreatedAt.UTC().Truncate(time.Second),

		ExternalVersion:   b.ExternalVersion,
		ExternalBatchSize: b.ExternalBatchSize,
	}
}

// fromTimeBlockPayload 接收 id（字符串块标识）、p（timeBlockPayload）及 updatedAt（time.Time，合入版本），
// 返回无副作用的本地时间块，无错误。来源版本独立于块版本，不能以同步或恢复时刻覆盖。
func fromTimeBlockPayload(id string, p timeBlockPayload, updatedAt time.Time) TimeBlock {
	mode := p.ManagedMode
	if mode == "" {
		mode = "manual"
	}
	status := p.Status
	if status == "" {
		status = "planned"
	}
	return TimeBlock{
		ID:             id,
		TodoID:         p.TodoID,
		SubtaskID:      p.SubtaskID,
		ExternalSource: p.ExternalSource,
		ExternalRef:    p.ExternalRef,
		PlanDate:       p.PlanDate,
		Title:          p.Title,
		StartAt:        p.StartAt,
		EndAt:          p.EndAt,
		Locked:         p.Locked,
		ManagedMode:    mode,
		Busy:           p.Busy,
		Status:         status,
		DeletedAt:      p.DeletedAt,
		DeleteBatchID:  p.DeleteBatchID,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      updatedAt,

		ExternalVersion:   p.ExternalVersion,
		ExternalBatchSize: p.ExternalBatchSize,
	}
}

func toGlobalSnoozePayload(g GlobalSnooze) globalSnoozePayload {
	return globalSnoozePayload{
		EntityType:    g.EntityType,
		EntityID:      g.EntityID,
		OccurrenceKey: g.OccurrenceKey,
		RuleID:        g.RuleID,
		FireAt:        g.FireAt.UTC().Truncate(time.Second),
		Version:       g.Version,
		Dismissed:     g.Dismissed,
	}
}

func fromGlobalSnoozePayload(id string, p globalSnoozePayload, updatedAt time.Time) GlobalSnooze {
	return GlobalSnooze{
		ID:            id,
		EntityType:    p.EntityType,
		EntityID:      p.EntityID,
		OccurrenceKey: p.OccurrenceKey,
		RuleID:        p.RuleID,
		FireAt:        p.FireAt,
		Version:       p.Version,
		Dismissed:     p.Dismissed,
		UpdatedAt:     updatedAt,
	}
}

func mergeDailyPlanItems(local, remote []DailyPlanItem, remoteWins bool) []DailyPlanItem {
	base, other := local, remote
	if remoteWins {
		base, other = remote, local
	}
	out := make([]DailyPlanItem, 0, len(base)+len(other))
	byID := map[string]int{}
	for _, it := range base {
		byID[it.ID] = len(out)
		out = append(out, it)
	}
	for _, it := range other {
		if idx, ok := byID[it.ID]; ok {
			if it.Adopted && !out[idx].Adopted {
				out[idx].Adopted = true
				out[idx].Dismissed = false
			} else if !out[idx].Adopted && it.Dismissed {
				out[idx].Dismissed = true
			}
			if it.TodoID != "" && out[idx].TodoID == "" {
				out[idx].TodoID = it.TodoID
			}
			if it.EventID != "" && out[idx].EventID == "" {
				out[idx].EventID = it.EventID
			}
			if len(it.Targets) > 0 && len(out[idx].Targets) == 0 {
				out[idx].Targets = normalizePlanTargets(it.Targets)
			}
			continue
		}
		if it.Adopted {
			it.Dismissed = false
			byID[it.ID] = len(out)
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsTop != out[j].IsTop {
			return out[i].IsTop
		}
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func mergeGoalSuggestions(local, remote []GoalSuggestion, remoteWins bool) []GoalSuggestion {
	rank := func(s string) int {
		switch s {
		case "accepted":
			return 2
		case "dismissed":
			return 1
		default:
			return 0
		}
	}
	base, other := local, remote
	if remoteWins {
		base, other = remote, local
	}
	out := make([]GoalSuggestion, len(base))
	copy(out, base)
	byID := make(map[string]int, len(out))
	for i, s := range out {
		byID[s.ID] = i
	}
	for _, s := range other {
		if idx, ok := byID[s.ID]; ok {
			if rank(s.Status) > rank(out[idx].Status) {
				out[idx].Status = s.Status
			}
		} else if s.Status == "accepted" {
			byID[s.ID] = len(out)
			out = append(out, s)
		}
	}
	return out
}

func (a *SyncAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	events, err := a.st.ListAllScheduleEventsForSync()
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		p := toSchedulePayload(e)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "event", EntityID: e.ID, Hash: h, Payload: raw})
	}

	lists, err := a.st.ListTodoLists()
	if err != nil {
		return nil, err
	}
	for _, l := range lists {
		p := toTodoListPayload(l)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "todo_list", EntityID: l.ID, Hash: h, Payload: raw})
	}

	todos, err := a.st.ListAllScheduleTodos()
	if err != nil {
		return nil, err
	}
	for _, t := range todos {
		p := toScheduleTodoPayload(t)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "todo", EntityID: t.ID, Hash: h, Payload: raw})
	}

	goals, err := a.st.ListAllGoalsForSync()
	if err != nil {
		return nil, err
	}
	for _, g := range goals {
		p := toGoalPayload(g)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "goal", EntityID: g.ID, Hash: h, Payload: raw})
	}

	plans, err := a.st.ListAllDailyPlansForSync()
	if err != nil {
		return nil, err
	}
	for _, pl := range plans {
		p := toDailyPlanPayload(pl)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "daily_plan", EntityID: pl.ID, Hash: h, Payload: raw})
	}

	blocks, err := a.st.ListAllTimeBlocksForSync()
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		p := toTimeBlockPayload(b)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "time_block", EntityID: b.ID, Hash: h, Payload: raw})
	}

	snoozes, err := a.st.ListAllGlobalSnoozesForSync()
	if err != nil {
		return nil, err
	}
	for _, gs := range snoozes {
		p := toGlobalSnoozePayload(gs)
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{EntityType: "global_snooze", EntityID: gs.ID, Hash: h, Payload: raw})
	}

	return out, nil
}

func (a *SyncAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "", "event":
		e, err := a.st.GetScheduleEvent(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toSchedulePayload(*e)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "event", EntityID: e.ID, Hash: h, Payload: raw}, nil

	case "todo_list":
		l, err := a.st.GetTodoList(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toTodoListPayload(*l)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "todo_list", EntityID: l.ID, Hash: h, Payload: raw}, nil

	case "todo":
		t, err := a.st.GetScheduleTodo(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toScheduleTodoPayload(*t)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "todo", EntityID: t.ID, Hash: h, Payload: raw}, nil

	case "goal":
		g, err := a.st.GetGoal(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toGoalPayload(*g)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "goal", EntityID: g.ID, Hash: h, Payload: raw}, nil

	case "daily_plan":
		pl, err := a.st.GetDailyPlan(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toDailyPlanPayload(*pl)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "daily_plan", EntityID: pl.ID, Hash: h, Payload: raw}, nil

	case "time_block":
		b, err := a.st.GetTimeBlock(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toTimeBlockPayload(*b)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "time_block", EntityID: b.ID, Hash: h, Payload: raw}, nil

	case "global_snooze":
		gs, err := a.st.GetGlobalSnooze(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toGlobalSnoozePayload(*gs)
		raw, h := marshalAndHash(p)
		return &syncer.ChangeRecord{EntityType: "global_snooze", EntityID: gs.ID, Hash: h, Payload: raw}, nil

	default:
		return nil, nil
	}
}

type lwwEntitySpec struct {
	EntityType  string
	Rec         syncer.ChangeRecord
	Base        *wbstore.SyncState
	Opts        syncer.ApplyOpts
	LoadLocal   func() (exists bool, hash string, raw json.RawMessage, label string, err error)
	RemoteLabel func() string
	ApplyRemote func() (applied bool, err error)
	DeleteLocal func() error
}

func applyLWW(sp lwwEntitySpec) (syncer.ApplyResult, error) {
	exists, localHash, localRaw, localLabel, err := sp.LoadLocal()
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec:           sp.Rec,
		Base:          sp.Base,
		LocalExists:   exists,
		LocalHash:     localHash,
		LocalDeviceID: sp.Opts.LocalDeviceID,
	})
	pickLabel := func() string {
		if localLabel != "" {
			return localLabel
		}
		if sp.RemoteLabel != nil {
			if rl := sp.RemoteLabel(); rl != "" {
				return rl
			}
		}
		return sp.EntityType + "/" + sp.Rec.EntityID
	}

	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		h := sp.Rec.Hash
		if sp.Rec.Deleted {
			h = "deleted"
		}
		return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
	case syncer.DecisionDeleteLocal:
		if sp.DeleteLocal != nil {
			if err := sp.DeleteLocal(); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: sp.Rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !sp.Rec.Deleted {
				remRaw = sp.Rec.Payload
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module:           SyncModSchedule,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "local",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    remRaw,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		baseHash := sp.Rec.Hash
		if sp.Rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: sp.Rec.HLC, Conflict: conf}, nil
	case syncer.DecisionApplyRemote:
		applied, err := sp.ApplyRemote()
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if !applied {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module:           SyncModSchedule,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "remote",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    sp.Rec.Payload,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: sp.Rec.Hash, NewHLC: sp.Rec.HLC, Conflict: conf, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// ApplyRemote 接收 ctx（context.Context，同步轮次）、rec（syncer.ChangeRecord，远端记录）、
// base（*wbstore.SyncState，可空本机基线）和 opts（syncer.ApplyOpts，设备选项）。
// 返回合入结果或解码、读写错误。远端合入不登记用户出站，由同步引擎处理合并结果。
func (a *SyncAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "", "event":
		var p scheduleEventPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		if res, ok, err := a.mergeEvent(rec, p, base, opts); ok || err != nil {
			return res, err
		}
		return applyLWW(lwwEntitySpec{
			EntityType: "event",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetScheduleEvent(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toSchedulePayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, lp.Title, nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertScheduleEvent(fromSchedulePayload(rec.EntityID, p, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteScheduleEvent(rec.EntityID) },
		})

	case "todo_list":
		var p todoListPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyLWW(lwwEntitySpec{
			EntityType: "todo_list",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetTodoList(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toTodoListPayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, lp.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertTodoList(TodoList{
					ID: rec.EntityID, Name: p.Name, Color: p.Color, Icon: p.Icon,
					SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: syncer.RecordTime(rec),
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteTodoList(rec.EntityID) },
		})

	case "todo":
		var p scheduleTodoPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		localTodo, err := a.st.GetScheduleTodo(rec.EntityID)
		if errors.Is(err, ErrNotFound) {
			localTodo = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localP scheduleTodoPayload
		var localRaw json.RawMessage
		var localHash string
		if localTodo != nil {
			localP = toScheduleTodoPayload(*localTodo)
			localRaw, localHash = marshalAndHash(localP)
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec: rec, Base: base, LocalExists: localTodo != nil, LocalHash: localHash,
			LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
		})
		label := localP.Title
		if label == "" {
			label = p.Title
		}
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			h := rec.Hash
			if rec.Deleted {
				h = "deleted"
			}
			return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal:
			if err := a.st.SyncDeleteScheduleTodo(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModSchedule, EntityType: "todo", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "local", Label: label,
					LocalPayload: localRaw, RemotePayload: nil,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			baseHash := rec.Hash
			if rec.Deleted {
				baseHash = "deleted"
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
		case syncer.DecisionApplyRemote:
			if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(rec.EntityID, p)); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModSchedule, EntityType: "todo", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "remote", Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
			var baseWallMS int64
			if base != nil {
				if bh, ok := syncer.ParseHLC(base.BaseHLC); ok {
					baseWallMS = bh.WallMS
				}
			}
			merged := p
			if !remoteWins {
				merged = localP
			}
			merged.Subtasks = mergeTodoSubtasks(localP.Subtasks, p.Subtasks, remoteWins, baseWallMS)
			if len(merged.Targets) == 0 {
				if remoteWins && len(localP.Targets) > 0 {
					merged.Targets = normalizePlanTargets(localP.Targets)
				} else if !remoteWins && len(p.Targets) > 0 {
					merged.Targets = normalizePlanTargets(p.Targets)
				}
			}
			mergedHash, _ := syncer.CanonicalHash(merged)

			localScalar := localP
			localScalar.Subtasks = nil
			remScalar := p
			remScalar.Subtasks = nil
			lsH, _ := syncer.CanonicalHash(localScalar)
			rsH, _ := syncer.CanonicalHash(remScalar)
			var conf *wbstore.SyncConflict
			if lsH != rsH {
				winner := "local"
				if remoteWins {
					winner = "remote"
				}
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModSchedule, EntityType: "todo", EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}

			if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(rec.EntityID, merged)); err != nil {
				return syncer.ApplyResult{}, err
			}
			needsPush := mergedHash != rec.Hash
			newHash := mergedHash
			if needsPush {
				newHash = rec.Hash
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: needsPush, NewHash: newHash, NewHLC: dec.BestHLC,
				Conflict: conf, NotifyChange: true,
			}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil

	case "goal":
		var p goalPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyLWW(lwwEntitySpec{
			EntityType: "goal",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetGoal(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toGoalPayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, lp.Title, nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertGoal(fromGoalPayload(rec.EntityID, p, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteGoal(rec.EntityID) },
		})

	case "daily_plan":
		var p dailyPlanPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		localPlan, err := a.st.GetDailyPlan(rec.EntityID)
		if errors.Is(err, ErrNotFound) {
			localPlan = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localP dailyPlanPayload
		var localHash string
		if localPlan != nil {
			localP = toDailyPlanPayload(*localPlan)
			_, localHash = marshalAndHash(localP)
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec: rec, Base: base, LocalExists: localPlan != nil, LocalHash: localHash,
			LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
		})
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			h := rec.Hash
			if rec.Deleted {
				h = "deleted"
			}
			return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal:
			if err := a.st.SyncDeleteDailyPlan(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			baseHash := rec.Hash
			if rec.Deleted {
				baseHash = "deleted"
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC}, nil
		case syncer.DecisionApplyRemote:
			if err := a.st.SyncUpsertDailyPlan(fromDailyPlanPayload(rec.EntityID, p, syncer.RecordTime(rec))); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
			merged := p
			if !remoteWins {
				merged = localP
			}
			merged.Items = mergeDailyPlanItems(localP.Items, p.Items, remoteWins)
			merged.GoalSuggestions = mergeGoalSuggestions(localP.GoalSuggestions, p.GoalSuggestions, remoteWins)
			if localP.Status == "active" || p.Status == "active" {
				merged.Status = "active"
			}
			// Q26/Q55: 保留最早确认的初始基线快照，并按 OpID 并集合并日内变更，不丢手写反思。
			if localP.Baseline != nil && p.Baseline != nil {
				if localP.Baseline.ConfirmedAt.Before(p.Baseline.ConfirmedAt) {
					merged.Baseline = localP.Baseline
				} else {
					merged.Baseline = p.Baseline
				}
			} else if localP.Baseline != nil {
				merged.Baseline = localP.Baseline
			} else if p.Baseline != nil {
				merged.Baseline = p.Baseline
			}
			merged.Changes = mergeIntraDayChanges(localP.Changes, p.Changes)
			if merged.Review == nil {
				if localP.Review != nil {
					merged.Review = localP.Review
				} else if p.Review != nil {
					merged.Review = p.Review
				}
			}
			if len(merged.LockedFocusIDs) == 0 {
				if len(localP.LockedFocusIDs) > 0 {
					merged.LockedFocusIDs = localP.LockedFocusIDs
				} else if len(p.LockedFocusIDs) > 0 {
					merged.LockedFocusIDs = p.LockedFocusIDs
				}
			}
			mergedHash, _ := syncer.CanonicalHash(merged)
			if err := a.st.SyncUpsertDailyPlan(fromDailyPlanPayload(rec.EntityID, merged, syncer.RecordTime(rec))); err != nil {
				return syncer.ApplyResult{}, err
			}
			needsPush := mergedHash != rec.Hash
			newHash := mergedHash
			if needsPush {
				newHash = rec.Hash
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: needsPush, NewHash: newHash, NewHLC: dec.BestHLC, NotifyChange: true,
			}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil

	case "time_block":
		return a.applyTimeBlock(ctx, rec, base, opts, false)

	case "global_snooze":
		var p globalSnoozePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyLWW(lwwEntitySpec{
			EntityType: "global_snooze",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetGlobalSnooze(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toGlobalSnoozePayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, lp.EntityType + "/" + lp.EntityID, nil
			},
			RemoteLabel: func() string { return p.EntityType + "/" + p.EntityID },
			ApplyRemote: func() (bool, error) {
				// 仅在远端版本不低于本机版本时应用，防止乱序回退稍后状态。
				if cur, err := a.st.GetGlobalSnooze(rec.EntityID); err == nil && cur != nil && cur.Version > p.Version {
					return false, nil
				}
				err := a.st.SyncUpsertGlobalSnooze(fromGlobalSnoozePayload(rec.EntityID, p, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteGlobalSnooze(rec.EntityID) },
		})

	default:
		return syncer.ApplyResult{Applied: false}, nil
	}
}

func (a *SyncAdapter) mergeEvent(rec syncer.ChangeRecord, p scheduleEventPayload, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, bool, error) {
	if rec.Deleted {
		return syncer.ApplyResult{}, false, nil
	}
	cur, err := a.st.GetScheduleEvent(rec.EntityID)
	if errors.Is(err, ErrNotFound) {
		return syncer.ApplyResult{}, false, nil
	}
	if err != nil {
		return syncer.ApplyResult{}, false, err
	}
	localP := toSchedulePayload(*cur)
	localRaw, localHash := marshalAndHash(localP)
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: true, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	if dec.Kind != syncer.DecisionMerge {
		return syncer.ApplyResult{}, false, nil
	}
	remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
	merged, winner := localP, "local"
	if remoteWins {
		merged, winner = p, "remote"
	}
	if merged.Repeat != RepeatNone {
		merged.ExDates = SortedUniqueStrings(append(append([]string{}, localP.ExDates...), p.ExDates...))
	}
	mergedHash, err := syncer.CanonicalHash(merged)
	if err != nil {
		return syncer.ApplyResult{}, false, err
	}
	lp, rp := localP, p
	lp.ExDates, rp.ExDates = nil, nil
	lh, _ := syncer.CanonicalHash(lp)
	rh, _ := syncer.CanonicalHash(rp)
	var conf *wbstore.SyncConflict
	if lh != rh {
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModSchedule, EntityType: "event", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: localP.Title,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
	}
	if err := a.st.SyncUpsertScheduleEvent(fromSchedulePayload(rec.EntityID, merged, syncer.RecordTime(rec))); err != nil {
		return syncer.ApplyResult{}, false, err
	}
	return syncer.ApplyResult{
		Applied: true, NeedsPush: mergedHash != rec.Hash, NewHash: rec.Hash, NewHLC: dec.BestHLC,
		Conflict: conf, NotifyChange: true,
	}, true, nil
}

// ApplyConflictPayload 接收 ctx（context.Context，请求范围）、entityType、entityID（string，实体键）、
// payload（json.RawMessage，用户选中的内容）、deleted（bool，选择删除）及 opts（syncer.ApplyOpts，设备选项）。
// 成功后按实体登记用户出站，解码或写入失败返回错误，不生成出站。
func (a *SyncAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "", "event":
		if deleted {
			if err := a.st.SyncDeleteScheduleEvent(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "event", entityID, true)
			return nil
		}
		var p scheduleEventPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertScheduleEvent(fromSchedulePayload(entityID, p, time.Now().UTC())); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "event", entityID, false)
		return nil

	case "todo_list":
		if deleted {
			if err := a.st.SyncDeleteTodoList(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "todo_list", entityID, true)
			return nil
		}
		var p todoListPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertTodoList(TodoList{
			ID: entityID, Name: p.Name, Color: p.Color, Icon: p.Icon,
			SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "todo_list", entityID, false)
		return nil

	case "todo":
		if deleted {
			if err := a.st.SyncDeleteScheduleTodo(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "todo", entityID, true)
			return nil
		}
		var p scheduleTodoPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(entityID, p)); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "todo", entityID, false)
		return nil

	case "goal":
		if deleted {
			if err := a.st.SyncDeleteGoal(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "goal", entityID, true)
			return nil
		}
		var p goalPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertGoal(fromGoalPayload(entityID, p, time.Now().UTC())); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "goal", entityID, false)
		return nil

	case "daily_plan":
		if deleted {
			if err := a.st.SyncDeleteDailyPlan(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "daily_plan", entityID, true)
			return nil
		}
		var p dailyPlanPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertDailyPlan(fromDailyPlanPayload(entityID, p, time.Now().UTC())); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "daily_plan", entityID, false)
		return nil

	case "time_block":
		rec := syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Payload: payload, Deleted: deleted}
		if _, err := a.applyTimeBlock(ctx, rec, nil, opts, true); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "time_block", entityID, deleted)
		return nil

	case "global_snooze":
		if deleted {
			if err := a.st.SyncDeleteGlobalSnooze(entityID); err != nil {
				return err
			}
			a.st.recordSync(SyncModSchedule, "global_snooze", entityID, true)
			return nil
		}
		var p globalSnoozePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertGlobalSnooze(fromGlobalSnoozePayload(entityID, p, time.Now().UTC())); err != nil {
			return err
		}
		a.st.recordSync(SyncModSchedule, "global_snooze", entityID, false)
		return nil
	}
	return nil
}

func mergeIntraDayChanges(local, remote []IntraDayChange) []IntraDayChange {
	if len(local) == 0 && len(remote) == 0 {
		return nil
	}
	byOp := make(map[string]IntraDayChange, len(local)+len(remote))
	for _, c := range local {
		if c.OpID != "" {
			byOp[c.OpID] = c
		}
	}
	for _, c := range remote {
		if c.OpID != "" {
			if _, ok := byOp[c.OpID]; !ok {
				byOp[c.OpID] = c
			}
		}
	}
	out := make([]IntraDayChange, 0, len(byOp))
	for _, c := range byOp {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].OpID < out[j].OpID
	})
	return out
}

func mergeTodoSubtasks(local, remote []todoSubtaskPayload, remoteWins bool, baseWallMS int64) []todoSubtaskPayload {
	locMap := make(map[string]todoSubtaskPayload, len(local))
	for _, st := range local {
		locMap[st.ID] = st
	}
	remMap := make(map[string]todoSubtaskPayload, len(remote))
	for _, st := range remote {
		remMap[st.ID] = st
	}
	merged := make([]todoSubtaskPayload, 0, len(locMap)+len(remMap))
	seen := make(map[string]bool, len(locMap)+len(remMap))
	for id, ls := range locMap {
		seen[id] = true
		if rs, ok := remMap[id]; ok {
			chosen := ls
			if remoteWins {
				chosen = rs
			}
			chosen.Done = ls.Done || rs.Done
			merged = append(merged, chosen)
		} else if baseWallMS == 0 || ls.CreatedAt.UTC().UnixMilli() > baseWallMS {
			merged = append(merged, ls)
		}
	}
	for id, rs := range remMap {
		if seen[id] {
			continue
		}
		if baseWallMS == 0 || rs.CreatedAt.UTC().UnixMilli() > baseWallMS {
			merged = append(merged, rs)
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].SortOrder != merged[j].SortOrder {
			return merged[i].SortOrder < merged[j].SortOrder
		}
		if !merged[i].CreatedAt.Equal(merged[j].CreatedAt) {
			return merged[i].CreatedAt.Before(merged[j].CreatedAt)
		}
		return merged[i].ID < merged[j].ID
	})
	return merged
}

// RestorePreview 描述恢复预检结果（新增、替换、保留、删除与校验错误），供预览和选择恢复复用。
type RestorePreview struct {
	TotalRecords int      `json:"total_records"`
	ToInsert     int      `json:"to_insert"`
	ToReplace    int      `json:"to_replace"`
	ToDelete     int      `json:"to_delete"`
	Errors       []string `json:"errors,omitempty"`
}

type stagedRestore struct {
	events      []ScheduleEvent
	lists       []TodoList
	todos       []ScheduleTodo
	goals       []Goal
	plans       []DailyPlan
	blocks      []TimeBlock
	snoozes     []GlobalSnooze
	keepEvents  map[string]bool
	keepLists   map[string]bool
	keepTodos   map[string]bool
	keepGoals   map[string]bool
	keepPlans   map[string]bool
	keepBlocks  map[string]bool
	keepSnoozes map[string]bool
}

// stageRestoreRecords 在写入任何表之前完成全量载荷反序列化、唯一性与结构预检（A1 强保护）。
func stageRestoreRecords(records []syncer.ChangeRecord, now time.Time) (*stagedRestore, []string) {
	st := &stagedRestore{
		keepEvents:  map[string]bool{},
		keepLists:   map[string]bool{},
		keepTodos:   map[string]bool{},
		keepGoals:   map[string]bool{},
		keepPlans:   map[string]bool{},
		keepBlocks:  map[string]bool{},
		keepSnoozes: map[string]bool{},
	}
	var errs []string
	seen := map[string]bool{}
	for idx, rec := range records {
		if rec.Deleted {
			continue
		}
		etype := rec.EntityType
		if etype == "" {
			etype = "event"
		}
		if strings.TrimSpace(rec.EntityID) == "" {
			errs = append(errs, fmt.Sprintf("record[%d](%s): 缺少 entity_id", idx, etype))
			continue
		}
		key := etype + ":" + rec.EntityID
		if seen[key] {
			errs = append(errs, fmt.Sprintf("record[%d](%s): 重复实体键 %s", idx, etype, rec.EntityID))
			continue
		}
		seen[key] = true
		if len(rec.Payload) == 0 {
			errs = append(errs, fmt.Sprintf("record[%d](%s/%s): 空载荷", idx, etype, rec.EntityID))
			continue
		}
		switch etype {
		case "event":
			var p scheduleEventPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("event/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.events = append(st.events, fromSchedulePayload(rec.EntityID, p, now))
			st.keepEvents[rec.EntityID] = true
		case "todo_list":
			var p todoListPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("todo_list/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.lists = append(st.lists, TodoList{
				ID: rec.EntityID, Name: p.Name, Color: p.Color, Icon: p.Icon,
				SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: now,
			})
			st.keepLists[rec.EntityID] = true
		case "todo":
			var p scheduleTodoPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("todo/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.todos = append(st.todos, fromScheduleTodoPayload(rec.EntityID, p))
			st.keepTodos[rec.EntityID] = true
		case "goal":
			var p goalPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("goal/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.goals = append(st.goals, fromGoalPayload(rec.EntityID, p, now))
			st.keepGoals[rec.EntityID] = true
		case "daily_plan":
			var p dailyPlanPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("daily_plan/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.plans = append(st.plans, fromDailyPlanPayload(rec.EntityID, p, now))
			st.keepPlans[rec.EntityID] = true
		case "time_block":
			var p timeBlockPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("time_block/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			// 预检与实际写入共用同一校验，不能等清理本地旧块后才发现快照中的批次来源不完整。
			block := fromTimeBlockPayload(rec.EntityID, p, now)
			if err := block.validateReference(); err != nil {
				errs = append(errs, fmt.Sprintf("time_block/%s 校验失败: %v", rec.EntityID, err))
				continue
			}
			st.blocks = append(st.blocks, block)
			st.keepBlocks[rec.EntityID] = true
		case "global_snooze":
			var p globalSnoozePayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				errs = append(errs, fmt.Sprintf("global_snooze/%s 解析失败: %v", rec.EntityID, err))
				continue
			}
			st.snoozes = append(st.snoozes, fromGlobalSnoozePayload(rec.EntityID, p, now))
			st.keepSnoozes[rec.EntityID] = true
		default:
			errs = append(errs, fmt.Sprintf("record[%d]: 不支持的实体类型 %q", idx, rec.EntityType))
		}
	}
	return st, errs
}

// PreviewRestoreSnapshot 在不修改本地数据库的前提下统计恢复影响范围与校验错误。
func (a *SyncAdapter) PreviewRestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, fullReplace bool) (RestorePreview, error) {
	staged, errs := stageRestoreRecords(records, time.Now().UTC())
	pv := RestorePreview{
		TotalRecords: len(records),
		Errors:       errs,
	}
	if len(errs) > 0 {
		return pv, fmt.Errorf("快照预检失败（%d 项错误）: %s", len(errs), strings.Join(errs, "; "))
	}
	countDiff := func(existing map[string]bool, incoming map[string]bool) {
		for id := range incoming {
			if existing[id] {
				pv.ToReplace++
			} else {
				pv.ToInsert++
			}
		}
		if fullReplace {
			for id := range existing {
				if !incoming[id] {
					pv.ToDelete++
				}
			}
		}
	}
	evMap := map[string]bool{}
	if evs, err := a.st.ListAllScheduleEventsForSync(); err == nil {
		for _, e := range evs {
			evMap[e.ID] = true
		}
	}
	countDiff(evMap, staged.keepEvents)
	listMap := map[string]bool{}
	if lists, err := a.st.ListTodoLists(); err == nil {
		for _, l := range lists {
			listMap[l.ID] = true
		}
	}
	countDiff(listMap, staged.keepLists)
	todoMap := map[string]bool{}
	if todos, err := a.st.ListAllScheduleTodos(); err == nil {
		for _, t := range todos {
			todoMap[t.ID] = true
		}
	}
	countDiff(todoMap, staged.keepTodos)
	goalMap := map[string]bool{}
	if goals, err := a.st.ListAllGoalsForSync(); err == nil {
		for _, g := range goals {
			goalMap[g.ID] = true
		}
	}
	countDiff(goalMap, staged.keepGoals)
	planMap := map[string]bool{}
	if plans, err := a.st.ListAllDailyPlansForSync(); err == nil {
		for _, p := range plans {
			planMap[p.ID] = true
		}
	}
	countDiff(planMap, staged.keepPlans)
	blockMap := map[string]bool{}
	if blocks, err := a.st.ListAllTimeBlocksForSync(); err == nil {
		for _, b := range blocks {
			blockMap[b.ID] = true
		}
	}
	countDiff(blockMap, staged.keepBlocks)
	snoozeMap := map[string]bool{}
	if snoozes, err := a.st.ListAllGlobalSnoozesForSync(); err == nil {
		for _, gs := range snoozes {
			snoozeMap[gs.ID] = true
		}
	}
	countDiff(snoozeMap, staged.keepSnoozes)
	return pv, nil
}

// RestoreSelected 仅恢复所选记录，不清理快照外本地记录，单事务提交。
func (a *SyncAdapter) RestoreSelected(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	return a.restoreSnapshotInternal(ctx, records, opts, false)
}

// RestoreSnapshot 执行全量快照恢复：先全量预检（任意坏记录立即中止、零写入、零删除），
// 再在单 SQLite 事务内先父后子写入并反序清理多余项，任一写入或删除失败自动回滚（A1 修复）。
func (a *SyncAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	return a.restoreSnapshotInternal(ctx, records, opts, true)
}

func (a *SyncAdapter) restoreSnapshotInternal(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts, fullReplace bool) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	staged, errs := stageRestoreRecords(records, time.Now().UTC())
	if len(errs) > 0 {
		res.Skipped = len(errs)
		return res, fmt.Errorf("快照预检失败（已中止，未修改本地数据）: %s", strings.Join(errs, "; "))
	}

	// 读取现有 ID 列表以便全量覆盖模式下在事务内安全清理。
	var existingEvents []ScheduleEvent
	var existingTodos []ScheduleTodo
	var existingLists []TodoList
	var existingGoals []Goal
	var existingPlans []DailyPlan
	var existingBlocks []TimeBlock
	var existingSnoozes []GlobalSnooze
	if fullReplace {
		var err error
		if existingEvents, err = a.st.ListAllScheduleEventsForSync(); err != nil {
			return res, fmt.Errorf("读取现有日程失败: %w", err)
		}
		if existingTodos, err = a.st.ListAllScheduleTodos(); err != nil {
			return res, fmt.Errorf("读取现有待办失败: %w", err)
		}
		if existingLists, err = a.st.ListTodoLists(); err != nil {
			return res, fmt.Errorf("读取现有清单失败: %w", err)
		}
		if existingGoals, err = a.st.ListAllGoalsForSync(); err != nil {
			return res, fmt.Errorf("读取现有目标失败: %w", err)
		}
		if existingPlans, err = a.st.ListAllDailyPlansForSync(); err != nil {
			return res, fmt.Errorf("读取现有每日计划失败: %w", err)
		}
		if existingBlocks, err = a.st.ListAllTimeBlocksForSync(); err != nil {
			return res, fmt.Errorf("读取现有时间块失败: %w", err)
		}
		if existingSnoozes, err = a.st.ListAllGlobalSnoozesForSync(); err != nil {
			return res, fmt.Errorf("读取现有跨端稍后失败: %w", err)
		}
	}

	tx, err := a.st.db().Begin()
	if err != nil {
		return res, fmt.Errorf("开启恢复事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 先父后子写入：清单 -> 目标 -> 事件 -> 待办（含子任务） -> 每日计划 -> 时间块 -> 跨端稍后。
	for _, l := range staged.lists {
		if err := syncUpsertTodoListExec(tx, l); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入清单 %s 失败: %w", l.ID, err)
		}
		res.Restored++
	}
	for _, g := range staged.goals {
		if err := syncUpsertGoalExec(tx, g); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入目标 %s 失败: %w", g.ID, err)
		}
		res.Restored++
	}
	for _, e := range staged.events {
		if err := syncUpsertScheduleEventExec(tx, e); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入日程 %s 失败: %w", e.ID, err)
		}
		res.Restored++
	}
	for _, t := range staged.todos {
		if err := syncUpsertScheduleTodoExec(tx, t); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入待办 %s 失败: %w", t.ID, err)
		}
		res.Restored++
	}
	for _, pl := range staged.plans {
		if err := syncUpsertDailyPlanExec(tx, pl); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入每日计划 %s 失败: %w", pl.ID, err)
		}
		res.Restored++
	}
	for _, b := range staged.blocks {
		if err := syncUpsertTimeBlockExec(tx, b); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入时间块 %s 失败: %w", b.ID, err)
		}
		res.Restored++
	}
	for _, gs := range staged.snoozes {
		if err := syncUpsertGlobalSnoozeExec(tx, gs); err != nil {
			return syncer.RestoreResult{}, fmt.Errorf("写入跨端稍后 %s 失败: %w", gs.ID, err)
		}
		res.Restored++
	}

	// 反序清理快照外实体：跨端稍后 -> 时间块 -> 每日计划 -> 待办 -> 事件 -> 目标 -> 清单。
	if fullReplace {
		for _, gs := range existingSnoozes {
			if !staged.keepSnoozes[gs.ID] {
				if err := syncDeleteGlobalSnoozeExec(tx, gs.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余跨端稍后 %s 失败: %w", gs.ID, err)
				}
			}
		}
		for _, b := range existingBlocks {
			if !staged.keepBlocks[b.ID] {
				if err := syncDeleteTimeBlockExec(tx, b.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余时间块 %s 失败: %w", b.ID, err)
				}
			}
		}
		for _, pl := range existingPlans {
			if !staged.keepPlans[pl.ID] {
				if err := syncDeleteDailyPlanExec(tx, pl.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余每日计划 %s 失败: %w", pl.ID, err)
				}
			}
		}
		for _, t := range existingTodos {
			if !staged.keepTodos[t.ID] {
				if err := syncDeleteScheduleTodoExec(tx, t.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余待办 %s 失败: %w", t.ID, err)
				}
			}
		}
		for _, e := range existingEvents {
			if !staged.keepEvents[e.ID] {
				if err := syncDeleteScheduleEventExec(tx, e.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余日程 %s 失败: %w", e.ID, err)
				}
			}
		}
		for _, g := range existingGoals {
			if !staged.keepGoals[g.ID] {
				if err := syncDeleteGoalExec(tx, g.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余目标 %s 失败: %w", g.ID, err)
				}
			}
		}
		for _, l := range existingLists {
			if !staged.keepLists[l.ID] {
				if err := syncDeleteTodoListExec(tx, l.ID); err != nil {
					return syncer.RestoreResult{}, fmt.Errorf("清理多余清单 %s 失败: %w", l.ID, err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return syncer.RestoreResult{}, fmt.Errorf("提交恢复事务失败: %w", err)
	}
	return res, nil
}
