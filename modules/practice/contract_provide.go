package practice

import (
	"context"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	codelabcontract "dashbord/modules/codelab/contract"
	"dashbord/modules/practice/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// provideContracts publishes practice.due_summary.v1 and puts 今日学习 on the schedule calendar.
func (m *Module) provideContracts(b *broker.Broker) {
	_ = contract.DueSummaryV1.Provide(b, m.ID(), module.CapabilitySpec{
		Title:           "今日待学习与待复习摘要",
		Description:     "供今日规划读取当天未完成的题目、到期复习的题目（最多 5 道）与剩余待复习卡片数",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取今日待学习与待复习摘要",
	}, func(_ context.Context, _ broker.Caller, req contract.DueSummaryReq) (contract.DueSummary, error) {
		at := req.At
		if at.IsZero() {
			at = m.now()
		}
		return contractDueSummary(m.PlannerSummary(at)), nil
	})

	_ = contract.ResolveProblemsV1.Provide(b, m.ID(), module.CapabilitySpec{
		Title:           "解析题目引用",
		Description:     "按 slug 批量查询题目信息，或从待办与今日规划文本中识别提及的一道或多道题目及今日完成状态",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "解析学习题目引用",
	}, func(_ context.Context, _ broker.Caller, req contract.ResolveProblemsReq) (contract.ResolveProblemsRes, error) {
		return m.ResolveProblems(req), nil
	})

	_ = schedulecontract.CalendarItemsV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarRange) (schedulecontract.CalendarItems, error) {
		items, err := m.CalendarItems(req.From, req.To)
		if err != nil {
			return schedulecontract.CalendarItems{}, err
		}
		out := make([]schedulecontract.CalendarItem, 0, len(items))
		for _, it := range items {
			ci := schedulecontract.CalendarItem{
				ID: it.ID, Title: it.Title, StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				Source: it.Source, Ref: it.Ref, Done: it.Done,
			}
			if it.Link != nil {
				ci.Link = &schedulecontract.Link{Module: it.Link.Module, Tab: it.Link.Tab, Ref: it.Link.Ref}
			}
			out = append(out, ci)
		}
		return schedulecontract.CalendarItems{Items: out}, nil
	})
}

func contractDueSummary(s PlannerSummary) contract.DueSummary {
	out := contract.DueSummary{CardsDue: s.CardsDue, Problems: make([]contract.ProblemRef, len(s.Problems))}
	for i, p := range s.Problems {
		out.Problems[i] = contract.ProblemRef{Slug: p.Slug, Title: p.Title, Difficulty: p.Difficulty}
	}
	return out
}

// codelabActivity returns the completion times of codelab route steps (codelab.activity.v1), so
// source-reading days count towards the streak; none when codelab is unavailable.
func (m *Module) codelabActivity() []time.Time {
	if m.Broker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := codelabcontract.ActivityV1.Invoke(ctx, m.Broker, m.ID(), codelabcontract.ActivityReq{})
	if err != nil {
		return nil
	}
	out := make([]time.Time, len(res.DoneAt))
	for i, ts := range res.DoneAt {
		out[i] = time.Unix(ts, 0)
	}
	return out
}
