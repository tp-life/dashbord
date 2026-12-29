package market

import (
	"context"
	"time"

	"github.com/tp-life/workbench/broker"
)

const extScheduleCalendarItemsV1 = "schedule.calendar_items.v1"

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
	Source        string                `json:"source"`
	Ref           string                `json:"ref,omitempty"`
	Link          *scheduleCalendarLink `json:"link,omitempty"`
}

type scheduleCalendarItems struct {
	Items []scheduleCalendarItem `json:"items"`
}

var extScheduleCalendarItems = broker.Ext[scheduleCalendarRange, scheduleCalendarItems](extScheduleCalendarItemsV1)

// contributeCalendar puts the watchlist's corporate events (A-share ex-dividend, earnings …) on the
// schedule calendar. They never remind.
func (m *Module) contributeCalendar(b *broker.Broker) {
	cal := m.CalendarSource() // one instance: it de-duplicates background refreshes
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
				RemindMinutes: -1,
				Source:        "market", Ref: it.Ref,
				Link: &scheduleCalendarLink{Module: m.ID(), Ref: it.Ref},
			})
		}
		return scheduleCalendarItems{Items: out}, nil
	})
}
