package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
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
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	AllDay         bool       `json:"all_day"`
	Location       string     `json:"location"`
	RemindMinutes  int        `json:"remind_minutes"`
	Repeat         string     `json:"repeat"`
	RepeatUntil    *time.Time `json:"repeat_until,omitempty"`
	NoteID         string     `json:"note_id,omitempty"`
	ProjectID      string     `json:"project_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	RepeatInterval int        `json:"repeat_interval,omitempty"`
	RepeatDays     []int      `json:"repeat_days,omitempty"`
	ExDates        []string   `json:"exdates,omitempty"`
	SeriesID       string     `json:"series_id,omitempty"`
	OccurrenceDate string     `json:"occurrence_date,omitempty"`
}

type todoListPayload struct {
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	Icon      string    `json:"icon"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

type todoSubtaskPayload struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

type scheduleTodoPayload struct {
	ListID         string               `json:"list_id,omitempty"`
	Title          string               `json:"title"`
	Description    string               `json:"description"`
	Done           bool                 `json:"done"`
	DoneAt         *time.Time           `json:"done_at,omitempty"`
	Priority       int                  `json:"priority"`
	Tags           []string             `json:"tags"`
	DueAt          *time.Time           `json:"due_at,omitempty"`
	AllDay         bool                 `json:"all_day"`
	RemindMinutes  int                  `json:"remind_minutes"`
	Repeat         string               `json:"repeat"`
	RepeatUntil    *time.Time           `json:"repeat_until,omitempty"`
	NoteID         string               `json:"note_id,omitempty"`
	ProjectID      string               `json:"project_id,omitempty"`
	GoalID         string               `json:"goal_id,omitempty"`
	Targets        []PlanTarget         `json:"targets,omitempty"`
	SortOrder      int                  `json:"sort_order"`
	RepeatDay      int                  `json:"repeat_day,omitempty"`
	RepeatFrom     string               `json:"repeat_from,omitempty"`
	RepeatInterval int                  `json:"repeat_interval,omitempty"`
	RepeatDays     []int                `json:"repeat_days,omitempty"`
	Subtasks       []todoSubtaskPayload `json:"subtasks"`
	CreatedAt      time.Time            `json:"created_at"`
}

type goalPayload struct {
	ParentID       string     `json:"parent_id,omitempty"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Horizon        string     `json:"horizon"`
	Status         string     `json:"status"`
	Priority       int        `json:"priority"`
	TargetDate     *time.Time `json:"target_date,omitempty"`
	ProgressMode   string     `json:"progress_mode"`
	ManualProgress int        `json:"manual_progress"`
	Color          string     `json:"color,omitempty"`
	ProjectID      string     `json:"project_id,omitempty"`
	NoteID         string     `json:"note_id,omitempty"`
	SortOrder      int        `json:"sort_order"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type dailyPlanPayload struct {
	PlanDate        string           `json:"plan_date"`
	Status          string           `json:"status"`
	Summary         string           `json:"summary"`
	FocusNote       string           `json:"focus_note"`
	Items           []DailyPlanItem  `json:"items"`
	GoalSuggestions []GoalSuggestion `json:"goal_suggestions"`
	SourcesUsed     []string         `json:"sources_used"`
	Model           string           `json:"model"`
	GeneratedAt     time.Time        `json:"generated_at"`
	CreatedAt       time.Time        `json:"created_at"`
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
		NoteID: p.NoteID, ProjectID: p.ProjectID, CreatedAt: p.CreatedAt, UpdatedAt: updatedAt,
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
		subs = append(subs, todoSubtaskPayload{
			ID:        st.ID,
			Title:     st.Title,
			Done:      st.Done,
			SortOrder: st.SortOrder,
			CreatedAt: st.CreatedAt.UTC().Truncate(time.Millisecond),
		})
	}
	return scheduleTodoPayload{
		ListID:         t.ListID,
		Title:          t.Title,
		Description:    t.Description,
		Done:           t.Done,
		DoneAt:         truncTimePtr(t.DoneAt),
		Priority:       t.Priority,
		Tags:           tags,
		DueAt:          truncTimePtr(t.DueAt),
		AllDay:         t.AllDay,
		RemindMinutes:  t.RemindMinutes,
		Repeat:         t.Repeat,
		RepeatUntil:    truncTimePtr(t.RepeatUntil),
		NoteID:         t.NoteID,
		ProjectID:      t.ProjectID,
		GoalID:         t.GoalID,
		Targets:        normalizePlanTargets(t.Targets),
		SortOrder:      t.SortOrder,
		RepeatDay:      t.RepeatDay,
		RepeatFrom:     t.RepeatFrom,
		RepeatInterval: payloadInterval(t.RepeatInterval),
		RepeatDays:     t.RepeatDays,
		Subtasks:       subs,
		CreatedAt:      t.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromScheduleTodoPayload(id string, p scheduleTodoPayload) ScheduleTodo {
	subs := make([]TodoSubtask, 0, len(p.Subtasks))
	for _, st := range p.Subtasks {
		subs = append(subs, TodoSubtask{
			ID:        st.ID,
			TodoID:    id,
			Title:     st.Title,
			Done:      st.Done,
			SortOrder: st.SortOrder,
			CreatedAt: st.CreatedAt,
		})
	}
	return ScheduleTodo{
		ID:             id,
		ListID:         p.ListID,
		Title:          p.Title,
		Description:    p.Description,
		Done:           p.Done,
		DoneAt:         p.DoneAt,
		Priority:       p.Priority,
		Tags:           p.Tags,
		DueAt:          p.DueAt,
		AllDay:         p.AllDay,
		RemindMinutes:  p.RemindMinutes,
		Repeat:         p.Repeat,
		RepeatUntil:    p.RepeatUntil,
		NoteID:         p.NoteID,
		ProjectID:      p.ProjectID,
		GoalID:         p.GoalID,
		Targets:        normalizePlanTargets(p.Targets),
		SortOrder:      p.SortOrder,
		RepeatDay:      p.RepeatDay,
		RepeatFrom:     p.RepeatFrom,
		RepeatInterval: p.RepeatInterval,
		RepeatDays:     p.RepeatDays,
		Subtasks:       subs,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      time.Now().UTC(),
	}
}

func toGoalPayload(g Goal) goalPayload {
	return goalPayload{
		ParentID:       g.ParentID,
		Title:          g.Title,
		Description:    g.Description,
		Horizon:        g.Horizon,
		Status:         g.Status,
		Priority:       g.Priority,
		TargetDate:     truncTimePtr(g.TargetDate),
		ProgressMode:   g.ProgressMode,
		ManualProgress: g.ManualProgress,
		Color:          g.Color,
		ProjectID:      g.ProjectID,
		NoteID:         g.NoteID,
		SortOrder:      g.SortOrder,
		CompletedAt:    truncTimePtr(g.CompletedAt),
		CreatedAt:      g.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromGoalPayload(id string, p goalPayload, updatedAt time.Time) Goal {
	return Goal{
		ID:             id,
		ParentID:       p.ParentID,
		Title:          p.Title,
		Description:    p.Description,
		Horizon:        p.Horizon,
		Status:         p.Status,
		Priority:       p.Priority,
		TargetDate:     p.TargetDate,
		ProgressMode:   p.ProgressMode,
		ManualProgress: p.ManualProgress,
		Color:          p.Color,
		ProjectID:      p.ProjectID,
		NoteID:         p.NoteID,
		SortOrder:      p.SortOrder,
		CompletedAt:    p.CompletedAt,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      updatedAt,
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
	return dailyPlanPayload{
		PlanDate:        p.PlanDate,
		Status:          p.Status,
		Summary:         p.Summary,
		FocusNote:       p.FocusNote,
		Items:           items,
		GoalSuggestions: sugg,
		SourcesUsed:     srcs,
		Model:           p.Model,
		GeneratedAt:     p.GeneratedAt.UTC().Truncate(time.Second),
		CreatedAt:       p.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromDailyPlanPayload(id string, p dailyPlanPayload, updatedAt time.Time) DailyPlan {
	return DailyPlan{
		ID:              id,
		PlanDate:        p.PlanDate,
		Status:          p.Status,
		Summary:         p.Summary,
		FocusNote:       p.FocusNote,
		Items:           p.Items,
		GoalSuggestions: p.GoalSuggestions,
		SourcesUsed:     p.SourcesUsed,
		Model:           p.Model,
		GeneratedAt:     p.GeneratedAt,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       updatedAt,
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

	events, err := a.st.ListScheduleEvents()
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

func (a *SyncAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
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

// ApplyConflictPayload applies a chosen snapshot from the Conflict Center and emits sync change.
func (a *SyncAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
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
	}
	return nil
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

func (a *SyncAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepEvents := map[string]bool{}
	keepLists := map[string]bool{}
	keepTodos := map[string]bool{}
	keepGoals := map[string]bool{}
	keepPlans := map[string]bool{}

	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "", "event":
			var p scheduleEventPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertScheduleEvent(fromSchedulePayload(rec.EntityID, p, time.Now().UTC())); err != nil {
				res.Skipped++
				continue
			}
			keepEvents[rec.EntityID] = true
			res.Restored++

		case "todo_list":
			var p todoListPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertTodoList(TodoList{
				ID: rec.EntityID, Name: p.Name, Color: p.Color, Icon: p.Icon,
				SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
			}); err != nil {
				res.Skipped++
				continue
			}
			keepLists[rec.EntityID] = true
			res.Restored++

		case "todo":
			var p scheduleTodoPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(rec.EntityID, p)); err != nil {
				res.Skipped++
				continue
			}
			keepTodos[rec.EntityID] = true
			res.Restored++

		case "goal":
			var p goalPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertGoal(fromGoalPayload(rec.EntityID, p, time.Now().UTC())); err != nil {
				res.Skipped++
				continue
			}
			keepGoals[rec.EntityID] = true
			res.Restored++

		case "daily_plan":
			var p dailyPlanPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertDailyPlan(fromDailyPlanPayload(rec.EntityID, p, time.Now().UTC())); err != nil {
				res.Skipped++
				continue
			}
			keepPlans[rec.EntityID] = true
			res.Restored++
		}
	}

	if evs, err := a.st.ListScheduleEvents(); err == nil {
		for _, e := range evs {
			if !keepEvents[e.ID] {
				_ = a.st.SyncDeleteScheduleEvent(e.ID)
			}
		}
	}
	if todos, err := a.st.ListAllScheduleTodos(); err == nil {
		for _, t := range todos {
			if !keepTodos[t.ID] {
				_ = a.st.SyncDeleteScheduleTodo(t.ID)
			}
		}
	}
	if lists, err := a.st.ListTodoLists(); err == nil {
		for _, l := range lists {
			if !keepLists[l.ID] {
				_ = a.st.SyncDeleteTodoList(l.ID)
			}
		}
	}
	if goals, err := a.st.ListAllGoalsForSync(); err == nil {
		for _, g := range goals {
			if !keepGoals[g.ID] {
				_ = a.st.SyncDeleteGoal(g.ID)
			}
		}
	}
	if plans, err := a.st.ListAllDailyPlansForSync(); err == nil {
		for _, pl := range plans {
			if !keepPlans[pl.ID] {
				_ = a.st.SyncDeleteDailyPlan(pl.ID)
			}
		}
	}
	return res, nil
}
