package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/schedule/contract"
)

// RegisterCapabilities 接收 b（*broker.Broker），按清单登记日程能力和可选消费项。无返回值，未装配总线时跳过。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	_ = b.Provide(m.ID(), man.MustCapability(previewBatch), m.previewBatchRefs)
	_ = b.Provide(m.ID(), man.MustCapability(planBatch), m.confirmBatchRefs)
	_ = b.Provide(m.ID(), man.MustCapability(pendingRefs), m.pendingReferenceBlocks)
	_ = b.Provide(m.ID(), man.MustCapability(releaseRefs), m.releaseReferenceBlocks)
	_ = b.Provide(m.ID(), man.MustCapability(previewRefV1), m.previewReference)
	_ = b.Provide(m.ID(), man.MustCapability(planRefV1), m.confirmReference)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(referenceLookupV1), nil, m.lookupReferences)
	for _, consumed := range man.Consumes {
		b.DeclareConsumer(m.ID(), consumed.ID)
	}
	for _, ep := range calendarPointSpecs() {
		_ = b.RegisterExtensionPoint(m.ID(), ep)
	}

	_ = contract.OccurrencesV1.Provide(b, contract.ModuleID, man.MustCapability(contract.OccurrencesV1.ID), func(_ context.Context, _ broker.Caller, req contract.OccurrencesReq) ([]contract.Occurrence, error) {
		if req.From.IsZero() || req.To.IsZero() || !req.To.After(req.From) {
			return nil, errors.New("from/to 需为合法 RFC3339 时间且 to > from")
		}
		return m.exportScheduleItems(req.From, req.To)
	})

	_ = contract.NextOccurrenceV1.Provide(b, contract.ModuleID, man.MustCapability(contract.NextOccurrenceV1.ID), func(_ context.Context, _ broker.Caller, req contract.NextOccurrenceReq) (contract.NextOccurrence, error) {
		id := strings.TrimSpace(req.ID)
		if id == "" {
			return contract.NextOccurrence{}, nil
		}
		occ, ok := m.NextOccurrence(id)
		if !ok {
			return contract.NextOccurrence{}, nil
		}
		return contract.NextOccurrence{Found: true, Item: contractOccurrence(occ)}, nil
	})

	_ = b.Provide(
		"schedule",
		man.MustCapability("schedule.upcoming.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				Days int `json:"days"`
			}
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &in)
			}
			days := in.Days
			if days <= 0 {
				days = 7
			}
			if days > 30 {
				days = 30
			}
			from := m.startOfDay(m.now())
			items, err := m.exportScheduleItems(from, from.AddDate(0, 0, days))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
	)

	_ = b.Provide(
		"schedule",
		man.MustCapability("schedule.create_event.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in ScheduleEvent
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if !in.StartAt.IsZero() && m.pastDay(in.StartAt) {
				return nil, errPastDay
			}
			e, err := m.st.CreateScheduleEvent(in)
			if err != nil {
				return nil, err
			}
			m.changed("新建日程：" + e.Title)
			return e, nil
		},
	)

	_ = b.Provide(
		"schedule",
		man.MustCapability("schedule.list_todos.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				View          string `json:"view,omitempty"`
				ListID        string `json:"list_id,omitempty"`
				ProjectID     string `json:"project_id,omitempty"`
				GoalID        string `json:"goal_id,omitempty"`
				Tag           string `json:"tag,omitempty"`
				Query         string `json:"q,omitempty"`
				IncludeDone   bool   `json:"include_done,omitempty"`
				Priority      *int   `json:"priority,omitempty"`
				IncludeCounts bool   `json:"include_counts,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
			}
			now := m.now()
			list, err := m.st.ListScheduleTodos(TodoFilter{
				View:        strings.TrimSpace(in.View),
				ListID:      strings.TrimSpace(in.ListID),
				ProjectID:   strings.TrimSpace(in.ProjectID),
				GoalID:      strings.TrimSpace(in.GoalID),
				Tag:         strings.TrimSpace(in.Tag),
				Q:           strings.TrimSpace(in.Query),
				IncludeDone: in.IncludeDone,
				Priority:    in.Priority,
				Now:         now,
				Loc:         m.Loc,
			})
			if err != nil {
				return nil, err
			}
			names := m.projectNameMap()
			out := make([]TodoItem, 0, len(list))
			for _, t := range list {
				out = append(out, TodoItem{
					ScheduleTodo: t,
					ProjectName:  names[t.ProjectID],
					Overdue:      IsTodoOverdue(&t, now, m.Loc),
				})
			}
			res := map[string]any{"todos": out}
			if in.IncludeCounts {
				if counts, cerr := m.st.TodoSmartCounts(now, m.Loc); cerr == nil {
					res["counts"] = counts
				}
			}
			return res, nil
		},
	)

	_ = contract.CreateTodoV1.Provide(b, contract.ModuleID, man.MustCapability(contract.CreateTodoV1.ID), func(_ context.Context, _ broker.Caller, req contract.CreateTodoReq) (contract.Todo, error) {
		t, err := m.st.CreateScheduleTodo(todoFromCreateReq(req))
		if err != nil {
			return contract.Todo{}, err
		}
		m.todosChanged("新建待办：" + t.Title)
		return contractTodo(m.enrichTodo(*t, m.now())), nil
	})

	_ = b.Provide(
		"schedule",
		man.MustCapability("schedule.toggle_todo.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID   string `json:"id"`
				Done *bool  `json:"done,omitempty"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return nil, errors.New("缺少待办 id")
			}
			var target bool
			if in.Done != nil {
				target = *in.Done
			} else {
				cur, err := m.st.GetScheduleTodo(id)
				if err != nil {
					return nil, err
				}
				target = !cur.Done
			}
			now := m.now()
			var generated *ScheduleTodo
			if !target {
				generated, _ = m.st.NextTodoOf(id)
			}
			completed, next, err := m.st.ToggleScheduleTodo(id, target, now, m.Loc)
			if err != nil {
				return nil, err
			}
			verb := "完成待办："
			if !completed.Done {
				verb = "重新打开待办："
			}
			m.todosChanged(verb + completed.Title)
			resp := map[string]any{
				"completed": m.enrichTodo(*completed, now),
			}
			if generated != nil {
				_, gerr := m.st.GetScheduleTodo(generated.ID)
				resp["next_kept"] = gerr == nil
			}
			if next != nil {
				resp["next"] = m.enrichTodo(*next, now)
			}
			return resp, nil
		},
	)
}

func (m *Module) exportScheduleItems(from, to time.Time) ([]contract.Occurrence, error) {
	occ, err := m.Occurrences(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]contract.Occurrence, 0, len(occ))
	for _, o := range occ {
		out = append(out, contractOccurrence(o))
	}
	return out, nil
}

func contractOccurrence(o Occurrence) contract.Occurrence {
	return contract.Occurrence{ID: o.ID, Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay, Source: o.Source}
}
