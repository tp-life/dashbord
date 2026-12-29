package practice

import (
	"context"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/practice/contract"
)

// 学习只需要完成时间。由本地端口解释秒级时间戳，源码未装配时仍可统计独立练习。
type sourceActivityReply struct {
	DoneAt []int64 `json:"done_at"`
}

var sourceActivity = broker.Cap[struct{}, sourceActivityReply]("codelab.activity.v1")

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
	ID      string                `json:"id"`
	Title   string                `json:"title"`
	StartAt time.Time             `json:"start_at"`
	EndAt   time.Time             `json:"end_at"`
	AllDay  bool                  `json:"all_day"`
	Source  string                `json:"source"`
	Ref     string                `json:"ref,omitempty"`
	Done    bool                  `json:"done,omitempty"`
	Link    *scheduleCalendarLink `json:"link,omitempty"`
}

type scheduleCalendarItems struct {
	Items []scheduleCalendarItem `json:"items"`
}

var extScheduleCalendarItems = broker.Ext[scheduleCalendarRange, scheduleCalendarItems](extScheduleCalendarItemsV1)

// provideContracts publishes practice.due_summary.v1 and puts 今日学习 on the schedule calendar.
func (m *Module) provideContracts(b *broker.Broker) {
	man := m.Manifest()

	_ = contract.DueSummaryV1.Provide(b, m.ID(), man.MustCapability(contract.DueSummaryV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.DueSummaryReq) (contract.DueSummary, error) {
			at := req.At
			if at.IsZero() {
				at = m.now()
			}
			return contractDueSummary(m.PlannerSummary(at)), nil
		})

	_ = contract.ResolveProblemsV1.Provide(b, m.ID(), man.MustCapability(contract.ResolveProblemsV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.ResolveProblemsReq) (contract.ResolveProblemsRes, error) {
			return m.ResolveProblems(req), nil
		})

	_ = extScheduleCalendarItems.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req scheduleCalendarRange) (scheduleCalendarItems, error) {
		items, err := m.CalendarItems(req.From, req.To)
		if err != nil {
			return scheduleCalendarItems{}, err
		}
		out := make([]scheduleCalendarItem, 0, len(items))
		for _, it := range items {
			ci := scheduleCalendarItem{
				ID: it.ID, Title: it.Title, StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				Source: it.Source, Ref: it.Ref, Done: it.Done,
			}
			if it.Link != nil {
				ci.Link = &scheduleCalendarLink{Module: it.Link.Module, Tab: it.Link.Tab, Ref: it.Link.Ref}
			}
			out = append(out, ci)
		}
		return scheduleCalendarItems{Items: out}, nil
	})
}

func contractDueSummary(s PlannerSummary) contract.DueSummary {
	out := contract.DueSummary{CardsDue: s.CardsDue, Problems: make([]contract.ProblemRef, len(s.Problems))}
	for i, p := range s.Problems {
		out.Problems[i] = contract.ProblemRef{Slug: p.Slug, Title: p.Title, Difficulty: p.Difficulty}
	}
	return out
}

// codelabActivity 无参数，返回源码已完成步骤的时间列表。可选服务缺失、拒权或超出三秒时返回空列表，以免阻塞学习入口。
func (m *Module) codelabActivity() []time.Time {
	if m.Broker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := sourceActivity.Invoke(ctx, m.Broker, m.ID(), struct{}{})
	if err != nil {
		return nil
	}
	out := make([]time.Time, len(res.DoneAt))
	for i, ts := range res.DoneAt {
		out[i] = time.Unix(ts, 0)
	}
	return out
}
