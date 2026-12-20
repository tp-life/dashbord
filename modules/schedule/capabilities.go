package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// ScheduleItemDTO is the portable cross-module DTO returned by `schedule.occurrences.v1` and `schedule.upcoming.v1`.
type ScheduleItemDTO struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	AllDay bool      `json:"all_day"`
	Source string    `json:"source,omitempty"`
}

// ScheduleRangeRequest is the optional typed zero-copy input for CallLocal("schedule.occurrences.v1").
type ScheduleRangeRequest struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// ScheduleEventLookupResult is returned by `schedule.next_occurrence.v1`.
type ScheduleEventLookupResult struct {
	Found bool            `json:"found"`
	Item  ScheduleItemDTO `json:"item"`
}

// TodoCreateLocalArg is the optional typed zero-copy input for CallLocal("schedule.create_todo.v1").
type TodoCreateLocalArg struct {
	Todo ScheduleTodo
}

func scheduleCapabilitySpecs() []module.CapabilitySpec {
	return []module.CapabilitySpec{
		{
			ID:              "schedule.occurrences.v1",
			Title:           "查询时间区间日程展开项",
			Description:     "展开指定起止时间内的日程、重复事件与待办（支持笔记日历视图与跨模块联动）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取指定时间区间的日程安排",
		},
		{
			ID:              "schedule.next_occurrence.v1",
			Title:           "查询单个日程的最近一次发生时间",
			Description:     "按事件 ID 查询当前或下一次发生的日程摘要（用于笔记内嵌日程卡片渲染）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取单条日程时间摘要",
		},
		{
			ID:              "schedule.upcoming.v1",
			Title:           "获取未来 N 天近期日程摘要",
			Description:     "返回未来 1–30 天内未完成的近期日程列表（默认 7 天）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取近期日程安排摘要",
		},
		{
			ID:              "schedule.create_event.v1",
			Title:           "创建日程事件",
			Description:     "新增单次或重复日程事件，自动执行过去日期防误写校验并通知日历与到点提醒刷新",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "新建日历日程事件",
		},
		{
			ID:              "schedule.list_todos.v1",
			Title:           "查询 GTD 待办列表与智能视图统计",
			Description:     "按智能视图（inbox / today / upcoming / overdue / all）、清单、项目、标签或关键词查询待办与统计计数",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取 GTD 待办列表与智能视图计数",
		},
		{
			ID:              "schedule.create_todo.v1",
			Title:           "创建 GTD 待办事项",
			Description:     "写入待办事项（支持截止日期、优先级、清单、项目关联、重复周期与提醒），自动触发待办与日历刷新",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "新建 GTD 待办事项",
		},
		{
			ID:              "schedule.toggle_todo.v1",
			Title:           "切换待办完成状态",
			Description:     "完成或重新打开指定待办事项，自动处理重复待办下一周期的推进与回收",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "勾选完成或重新打开待办事项",
		},
	}
}

// RegisterCapabilities publishes all 7 `schedule.*.v1` capabilities and declares optional upstream consumers on Broker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	specs := scheduleCapabilitySpecs()
	for _, consumed := range m.Manifest().Consumes {
		b.DeclareConsumer(m.ID(), consumed.ID)
	}

	_ = b.ProvideWithLocal(
		"schedule",
		specs[0],
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				From string `json:"from"`
				To   string `json:"to"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			from, err1 := time.Parse(time.RFC3339, strings.TrimSpace(in.From))
			to, err2 := time.Parse(time.RFC3339, strings.TrimSpace(in.To))
			if err1 != nil || err2 != nil || !to.After(from) {
				return nil, errors.New("from/to 需为合法 RFC3339 时间且 to > from")
			}
			return m.exportScheduleItems(from, to)
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(ScheduleRangeRequest)
			if !ok {
				return nil, errors.New("invalid ScheduleRangeRequest")
			}
			return m.exportScheduleItems(req.From, req.To)
		},
	)

	_ = b.ProvideWithLocal(
		"schedule",
		specs[1],
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return ScheduleEventLookupResult{}, nil
			}
			occ, ok := m.NextOccurrence(id)
			if !ok {
				return ScheduleEventLookupResult{Found: false}, nil
			}
			return ScheduleEventLookupResult{
				Found: true,
				Item: ScheduleItemDTO{
					ID:     occ.ID,
					Title:  occ.Title,
					Start:  occ.Start,
					End:    occ.End,
					AllDay: occ.AllDay,
					Source: occ.Source,
				},
			}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			id, ok := arg.(string)
			if !ok || strings.TrimSpace(id) == "" {
				return ScheduleEventLookupResult{}, nil
			}
			occ, found := m.NextOccurrence(strings.TrimSpace(id))
			if !found {
				return ScheduleEventLookupResult{Found: false}, nil
			}
			return ScheduleEventLookupResult{
				Found: true,
				Item: ScheduleItemDTO{
					ID:     occ.ID,
					Title:  occ.Title,
					Start:  occ.Start,
					End:    occ.End,
					AllDay: occ.AllDay,
					Source: occ.Source,
				},
			}, nil
		},
	)

	_ = b.Provide(
		"schedule",
		specs[2],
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
		specs[3],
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
		specs[4],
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

	_ = b.ProvideWithLocal(
		"schedule",
		specs[5],
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			in := ScheduleTodo{
				AllDay:        true,
				RemindMinutes: NoReminder,
				Repeat:        RepeatNone,
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			t, err := m.st.CreateScheduleTodo(in)
			if err != nil {
				return nil, err
			}
			m.todosChanged("新建待办：" + t.Title)
			return m.enrichTodo(*t, m.now()), nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(TodoCreateLocalArg)
			if !ok {
				return nil, errors.New("invalid TodoCreateLocalArg")
			}
			t, err := m.st.CreateScheduleTodo(req.Todo)
			if err != nil {
				return nil, err
			}
			m.todosChanged("新建待办：" + t.Title)
			return t, nil
		},
	)

	_ = b.Provide(
		"schedule",
		specs[6],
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

func (m *Module) exportScheduleItems(from, to time.Time) ([]ScheduleItemDTO, error) {
	occ, err := m.Occurrences(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]ScheduleItemDTO, 0, len(occ))
	for _, o := range occ {
		out = append(out, ScheduleItemDTO{
			ID:     o.ID,
			Title:  o.Title,
			Start:  o.Start,
			End:    o.End,
			AllDay: o.AllDay,
			Source: o.Source,
		})
	}
	return out, nil
}
