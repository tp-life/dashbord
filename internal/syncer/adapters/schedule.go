package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// ScheduleAdapter syncs schedule_events, todo_lists, and schedule_todos (with embedded subtasks)
// using HLC LWW and weak cross-module IDs (note_id / project_id / list_id).
type ScheduleAdapter struct {
	st *store.Store
}

func NewScheduleAdapter(st *store.Store) *ScheduleAdapter {
	return &ScheduleAdapter{st: st}
}

func (a *ScheduleAdapter) Module() string { return store.SyncModSchedule }

type scheduleEventPayload struct {
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	StartAt       time.Time  `json:"start_at"`
	EndAt         time.Time  `json:"end_at"`
	AllDay        bool       `json:"all_day"`
	Location      string     `json:"location"`
	RemindMinutes int        `json:"remind_minutes"`
	Repeat        string     `json:"repeat"`
	RepeatUntil   *time.Time `json:"repeat_until,omitempty"`
	NoteID        string     `json:"note_id,omitempty"`
	ProjectID     string     `json:"project_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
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
	ListID        string               `json:"list_id,omitempty"`
	Title         string               `json:"title"`
	Description   string               `json:"description"`
	Done          bool                 `json:"done"`
	DoneAt        *time.Time           `json:"done_at,omitempty"`
	Priority      int                  `json:"priority"`
	Tags          []string             `json:"tags"`
	DueAt         *time.Time           `json:"due_at,omitempty"`
	AllDay        bool                 `json:"all_day"`
	RemindMinutes int                  `json:"remind_minutes"`
	Repeat        string               `json:"repeat"`
	RepeatUntil   *time.Time           `json:"repeat_until,omitempty"`
	NoteID        string               `json:"note_id,omitempty"`
	ProjectID     string               `json:"project_id,omitempty"`
	SortOrder     int                  `json:"sort_order"`
	Subtasks      []todoSubtaskPayload `json:"subtasks"`
	CreatedAt     time.Time            `json:"created_at"`
}

func truncTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

func toSchedulePayload(e store.ScheduleEvent) scheduleEventPayload {
	return scheduleEventPayload{
		Title:         e.Title,
		Description:   e.Description,
		StartAt:       e.StartAt.UTC().Truncate(time.Second),
		EndAt:         e.EndAt.UTC().Truncate(time.Second),
		AllDay:        e.AllDay,
		Location:      e.Location,
		RemindMinutes: e.RemindMinutes,
		Repeat:        e.Repeat,
		RepeatUntil:   truncTimePtr(e.RepeatUntil),
		NoteID:        e.NoteID,
		ProjectID:     e.ProjectID,
		CreatedAt:     e.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toTodoListPayload(l store.TodoList) todoListPayload {
	return todoListPayload{
		Name:      l.Name,
		Color:     l.Color,
		Icon:      l.Icon,
		SortOrder: l.SortOrder,
		CreatedAt: l.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toScheduleTodoPayload(t store.ScheduleTodo) scheduleTodoPayload {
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
		ListID:        t.ListID,
		Title:         t.Title,
		Description:   t.Description,
		Done:          t.Done,
		DoneAt:        truncTimePtr(t.DoneAt),
		Priority:      t.Priority,
		Tags:          tags,
		DueAt:         truncTimePtr(t.DueAt),
		AllDay:        t.AllDay,
		RemindMinutes: t.RemindMinutes,
		Repeat:        t.Repeat,
		RepeatUntil:   truncTimePtr(t.RepeatUntil),
		NoteID:        t.NoteID,
		ProjectID:     t.ProjectID,
		SortOrder:     t.SortOrder,
		Subtasks:      subs,
		CreatedAt:     t.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromScheduleTodoPayload(id string, p scheduleTodoPayload) store.ScheduleTodo {
	subs := make([]store.TodoSubtask, 0, len(p.Subtasks))
	for _, st := range p.Subtasks {
		subs = append(subs, store.TodoSubtask{
			ID:        st.ID,
			TodoID:    id,
			Title:     st.Title,
			Done:      st.Done,
			SortOrder: st.SortOrder,
			CreatedAt: st.CreatedAt,
		})
	}
	return store.ScheduleTodo{
		ID:            id,
		ListID:        p.ListID,
		Title:         p.Title,
		Description:   p.Description,
		Done:          p.Done,
		DoneAt:        p.DoneAt,
		Priority:      p.Priority,
		Tags:          p.Tags,
		DueAt:         p.DueAt,
		AllDay:        p.AllDay,
		RemindMinutes: p.RemindMinutes,
		Repeat:        p.Repeat,
		RepeatUntil:   p.RepeatUntil,
		NoteID:        p.NoteID,
		ProjectID:     p.ProjectID,
		SortOrder:     p.SortOrder,
		Subtasks:      subs,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     time.Now().UTC(),
	}
}

func (a *ScheduleAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	events, err := a.st.ListScheduleEvents()
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		p := toSchedulePayload(e)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "event",
			EntityID:   e.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	lists, err := a.st.ListTodoLists()
	if err != nil {
		return nil, err
	}
	for _, l := range lists {
		p := toTodoListPayload(l)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "todo_list",
			EntityID:   l.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	todos, err := a.st.ListAllScheduleTodos()
	if err != nil {
		return nil, err
	}
	for _, t := range todos {
		p := toScheduleTodoPayload(t)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "todo",
			EntityID:   t.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	return out, nil
}

func (a *ScheduleAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "", "event":
		e, err := a.st.GetScheduleEvent(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toSchedulePayload(*e)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "event", EntityID: e.ID, Hash: h, Payload: raw}, nil

	case "todo_list":
		l, err := a.st.GetTodoList(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toTodoListPayload(*l)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "todo_list", EntityID: l.ID, Hash: h, Payload: raw}, nil

	case "todo":
		t, err := a.st.GetScheduleTodo(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toScheduleTodoPayload(*t)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		return &syncer.ChangeRecord{EntityType: "todo", EntityID: t.ID, Hash: h, Payload: raw}, nil

	default:
		return nil, nil
	}
}

func (a *ScheduleAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)

	if rec.Deleted {
		if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var err error
		switch rec.EntityType {
		case "", "event":
			err = a.st.SyncDeleteScheduleEvent(rec.EntityID)
		case "todo_list":
			err = a.st.SyncDeleteTodoList(rec.EntityID)
		case "todo":
			err = a.st.SyncDeleteScheduleTodo(rec.EntityID)
		default:
			return syncer.ApplyResult{Applied: false}, nil
		}
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}
	if rec.EntityType != "todo" && localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}

	switch rec.EntityType {
	case "", "event":
		var p scheduleEventPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		ev := store.ScheduleEvent{
			ID:            rec.EntityID,
			Title:         p.Title,
			Description:   p.Description,
			StartAt:       p.StartAt,
			EndAt:         p.EndAt,
			AllDay:        p.AllDay,
			Location:      p.Location,
			RemindMinutes: p.RemindMinutes,
			Repeat:        p.Repeat,
			RepeatUntil:   p.RepeatUntil,
			NoteID:        p.NoteID,
			ProjectID:     p.ProjectID,
			CreatedAt:     p.CreatedAt,
			UpdatedAt:     time.Now().UTC(),
		}
		if err := a.st.SyncUpsertScheduleEvent(ev); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "todo_list":
		var p todoListPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		l := store.TodoList{
			ID:        rec.EntityID,
			Name:      p.Name,
			Color:     p.Color,
			Icon:      p.Icon,
			SortOrder: p.SortOrder,
			CreatedAt: p.CreatedAt,
			UpdatedAt: time.Now().UTC(),
		}
		if err := a.st.SyncUpsertTodoList(l); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "todo":
		var p scheduleTodoPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		remoteWins := localHLC == "" || syncer.CompareHLC(rec.HLC, localHLC) >= 0

		// Concurrent offline edit on an existing todo: merge subtasks by ID so checking/adding
		// different subtasks on two devices never clobbers each other!
		if base != nil && base.LocalDirty {
			localTodo, err := a.st.GetScheduleTodo(rec.EntityID)
			if err == nil && localTodo != nil {
				localP := toScheduleTodoPayload(*localTodo)
				localHash, _ := syncer.CanonicalHash(localP)

				var baseWallMS int64
				if bh, ok := syncer.ParseHLC(base.BaseHLC); ok {
					baseWallMS = bh.WallMS
				}

				merged := p
				if !remoteWins {
					merged = localP
				}
				merged.Subtasks = mergeTodoSubtasks(localP.Subtasks, p.Subtasks, remoteWins, baseWallMS)
				mergedHash, _ := syncer.CanonicalHash(merged)

				if !remoteWins && mergedHash == localHash {
					return syncer.ApplyResult{Applied: false}, nil
				}
				if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(rec.EntityID, merged)); err != nil {
					return syncer.ApplyResult{}, err
				}
				newHash := mergedHash
				if mergedHash != rec.Hash {
					// Keep base hash at rec.Hash so Push step propagates the combined merge to other devices.
					newHash = rec.Hash
				}
				bestHLC := rec.HLC
				if base.BaseHLC != "" && syncer.CompareHLC(base.BaseHLC, bestHLC) > 0 {
					bestHLC = base.BaseHLC
				}
				return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: bestHLC, NotifyChange: true}, nil
			}
		}

		if !remoteWins {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if err := a.st.SyncUpsertScheduleTodo(fromScheduleTodoPayload(rec.EntityID, p)); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	default:
		return syncer.ApplyResult{Applied: false}, nil
	}
}

// mergeTodoSubtasks merges subtask slices commutatively by subtask ID.
// - Present in both: title/sort_order follow the HLC winner; done preserves concurrent check-offs (local.Done || remote.Done).
// - Present only on one side: kept if created after baseWallMS (newly added offline); otherwise treated as deleted on the absent side.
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

func (a *ScheduleAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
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
			if err := a.st.SyncUpsertScheduleEvent(store.ScheduleEvent{
				ID: rec.EntityID, Title: p.Title, Description: p.Description,
				StartAt: p.StartAt, EndAt: p.EndAt, AllDay: p.AllDay, Location: p.Location,
				RemindMinutes: p.RemindMinutes, Repeat: p.Repeat, RepeatUntil: p.RepeatUntil,
				NoteID: p.NoteID, ProjectID: p.ProjectID, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
			}); err != nil {
				res.Skipped++
				continue
			}
			res.Restored++

		case "todo_list":
			var p todoListPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertTodoList(store.TodoList{
				ID: rec.EntityID, Name: p.Name, Color: p.Color, Icon: p.Icon,
				SortOrder: p.SortOrder, CreatedAt: p.CreatedAt, UpdatedAt: time.Now().UTC(),
			}); err != nil {
				res.Skipped++
				continue
			}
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
			res.Restored++
		}
	}
	return res, nil
}
