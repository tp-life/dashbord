package market

import (
	"context"

	"github.com/tp-life/workbench/broker"

	schedulecontract "dashbord/modules/schedule/contract"
)

// contributeCalendar puts the watchlist's corporate events (A-share ex-dividend, earnings …) on the
// schedule calendar. They never remind.
func (m *Module) contributeCalendar(b *broker.Broker) {
	cal := m.CalendarSource() // one instance: it de-duplicates background refreshes
	_ = schedulecontract.CalendarItemsV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarRange) (schedulecontract.CalendarItems, error) {
		items, err := cal.CalendarItems(req.From, req.To)
		if err != nil {
			return schedulecontract.CalendarItems{}, err
		}
		out := make([]schedulecontract.CalendarItem, 0, len(items))
		for _, it := range items {
			out = append(out, schedulecontract.CalendarItem{
				ID: it.ID, Title: it.Title, Description: it.Description,
				StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: schedulecontract.NoReminder,
				Source:        "market", Ref: it.Ref,
				Link: &schedulecontract.Link{Module: m.ID(), Ref: it.Ref},
			})
		}
		return schedulecontract.CalendarItems{Items: out}, nil
	})
}
