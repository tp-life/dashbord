package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes schedule's cross-module calendar & agenda capabilities
// (`schedule.occurrences.v1`, `schedule.next_occurrence.v1`, `schedule.upcoming.v1`) onto CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
		"schedule",
		module.CapabilitySpec{
			ID:              "schedule.occurrences.v1",
			Title:           "查询时间区间日程展开项",
			Description:     "展开指定起止时间内的日程、重复事件与待办（支持笔记日历视图与跨模块联动）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取指定时间区间的日程安排",
		},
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
			req, ok := arg.(broker.ScheduleRangeRequest)
			if !ok {
				return nil, errors.New("invalid ScheduleRangeRequest")
			}
			return m.exportScheduleItems(req.From, req.To)
		},
	)

	_ = b.ProvideWithLocal(
		"schedule",
		module.CapabilitySpec{
			ID:              "schedule.next_occurrence.v1",
			Title:           "查询单个日程的最近一次发生时间",
			Description:     "按事件 ID 查询当前或下一次发生的日程摘要（用于笔记内嵌日程卡片渲染）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取单条日程时间摘要",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return broker.ScheduleEventLookupResult{}, nil
			}
			occ, ok := m.NextOccurrence(id)
			if !ok {
				return broker.ScheduleEventLookupResult{Found: false}, nil
			}
			return broker.ScheduleEventLookupResult{
				Found: true,
				Item: broker.ScheduleItemDTO{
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
				return broker.ScheduleEventLookupResult{}, nil
			}
			occ, found := m.NextOccurrence(strings.TrimSpace(id))
			if !found {
				return broker.ScheduleEventLookupResult{Found: false}, nil
			}
			return broker.ScheduleEventLookupResult{
				Found: true,
				Item: broker.ScheduleItemDTO{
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
		module.CapabilitySpec{
			ID:              "schedule.upcoming.v1",
			Title:           "获取未来 N 天近期日程摘要",
			Description:     "返回未来 1–30 天内未完成的近期日程列表（默认 7 天）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取近期日程安排摘要",
		},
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
}

func (m *Module) exportScheduleItems(from, to time.Time) ([]broker.ScheduleItemDTO, error) {
	occ, err := m.Occurrences(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]broker.ScheduleItemDTO, 0, len(occ))
	for _, o := range occ {
		out = append(out, broker.ScheduleItemDTO{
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
