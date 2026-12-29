// 项目对日程的贡献。项目本机目录和名称查询由独立的只读端口处理。
package projects

import (
	"context"
	"time"

	"github.com/tp-life/workbench/broker"
)

const (
	extScheduleCalendarItemsV1    = "schedule.calendar_items.v1"
	extScheduleCalendarRemindedV1 = "schedule.calendar_reminded.v1"
)

type scheduleCalendarRange struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type scheduleCalendarLink struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

type scheduleCalendarItem struct {
	ID            string                `json:"id"`
	Title         string                `json:"title"`
	Description   string                `json:"description,omitempty"`
	StartAt       time.Time             `json:"start_at"`
	EndAt         time.Time             `json:"end_at"`
	AllDay        bool                  `json:"all_day"`
	RemindMinutes int                   `json:"remind_minutes"`
	RemindedAt    *time.Time            `json:"reminded_at,omitempty"`
	ProjectID     string                `json:"project_id,omitempty"`
	ProjectName   string                `json:"project_name,omitempty"`
	Source        string                `json:"source"`
	Ref           string                `json:"ref,omitempty"`
	Done          bool                  `json:"done,omitempty"`
	Link          *scheduleCalendarLink `json:"link,omitempty"`
}

type scheduleCalendarItems struct {
	Items []scheduleCalendarItem `json:"items"`
}

type scheduleCalendarReminded struct {
	Owner      string    `json:"owner"`
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	Ref        string    `json:"ref,omitempty"`
	Occurrence time.Time `json:"occurrence"`
}

type scheduleCalendarRemindedRes struct{}

var (
	extScheduleCalendarItems    = broker.Ext[scheduleCalendarRange, scheduleCalendarItems](extScheduleCalendarItemsV1)
	extScheduleCalendarReminded = broker.Ext[scheduleCalendarReminded, scheduleCalendarRemindedRes](extScheduleCalendarRemindedV1)
)

// contributeCalendar puts dated tasks and milestones on the schedule calendar and records their
// reminders when schedule sends them.
func (m *Module) contributeCalendar(b *broker.Broker) {
	cal := m.CalendarSource()
	_ = extScheduleCalendarItems.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req scheduleCalendarRange) (scheduleCalendarItems, error) {
		items, err := cal.CalendarItems(req.From, req.To)
		if err != nil {
			return scheduleCalendarItems{}, err
		}
		out := make([]scheduleCalendarItem, 0, len(items))
		for _, it := range items {
			out = append(out, scheduleCalendarItem{
				ID: it.ID, Title: it.Title, Description: it.Description,
				StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: it.RemindMinutes, RemindedAt: it.RemindedAt,
				ProjectID: it.ProjectID, ProjectName: it.ProjectName,
				Source: it.Source, Ref: it.Ref, Done: it.Done,
				Link: &scheduleCalendarLink{Module: m.ID(), Tab: it.Tab, Ref: it.LinkRef},
			})
		}
		return scheduleCalendarItems{Items: out}, nil
	})
	_ = extScheduleCalendarReminded.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req scheduleCalendarReminded) (scheduleCalendarRemindedRes, error) {
		if req.Owner != m.ID() {
			return scheduleCalendarRemindedRes{}, nil
		}
		return scheduleCalendarRemindedRes{}, cal.SetItemReminded(req.Source, req.Ref, req.Occurrence)
	})
}
