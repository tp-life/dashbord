// 今日页的主操作只使用当前规划日的学习事实。所有建议均可重建，不参与日计划版本，也不单独同步或备份。
package domain

import "time"

// DayAction 仅给出建议类型、最近一次计划日期和当日可排复习的时间估算，不能直接写入会话。
type DayAction struct {
	Kind      string `json:"kind"`
	Previous  string `json:"previous,omitempty"`
	Review    int    `json:"review,omitempty"`
	Remaining int    `json:"remaining,omitempty"`
}

// NextAction 接收首次使用标记、日预算分钟、可执行的到期复习任务和完整学习记录，返回首屏建议，无外部错误。
// 用户先核对跨设备分支，再接续已有任务。未采纳的草案或恢复建议不允许在此修改任何学习事实。
func (a Agenda) NextAction(first bool, budget int, due []Task, events []StudyEvent) DayAction {
	if a.Merged {
		return DayAction{Kind: "compare"}
	}
	for _, s := range a.Sessions {
		if !s.Done && !a.Done[s.Task.ID] {
			return DayAction{Kind: "resume"}
		}
	}
	if first && a.Plan == nil {
		return DayAction{Kind: "start"}
	}
	if a.Plan == nil {
		// 用日历日判断一周的空档，不按 168 小时硬切，避免夏令时误差。跨时区或近日有会话时不推断中断。
		last, zone := "", ""
		for _, e := range events {
			if e.Day.Date > last {
				last, zone = e.Day.Date, e.Day.Zone
			}
		}
		today, _, err := a.Day.Bounds()
		// 已结束的跨日会话可能始于数周前。按最后一个有效区间的实际日历日计算，半开区间的右端点不占下一天。
		if err == nil && a.lastStudyEnd > 0 {
			last = max(last, time.Unix(a.lastStudyEnd-1, 0).In(today.Location()).Format(time.DateOnly))
		}
		if err == nil && zone == a.Day.Zone && last != "" && last <= today.AddDate(0, 0, -7).Format(time.DateOnly) {
			return DayAction{Kind: "return", Previous: last}
		}
	}
	// 锁定任务与已开始的任务已占用时间，不压缩它们。不限时没有超出剩余预算的问题。
	if budget > 0 && len(due) > 0 {
		fixed := []Task{}
		// 以当日任务标识去重。已锁定的其他题即使耗时相同，也不能抵扣实际到期量。
		pending := map[string]int{}
		for _, task := range due {
			pending[task.TaskID(a.Day)] = task.Minutes
		}
		if a.Plan != nil {
			for _, t := range a.Plan.Items {
				if t.Locked || a.Started[t.ID] {
					fixed = append(fixed, t)
					if !a.Done[t.ID] {
						delete(pending, t.ID)
					}
				}
			}
		}
		review := 0
		for _, minutes := range pending {
			review += minutes
		}
		remaining := max(0, budget-a.Cost(fixed))
		if review > remaining {
			return DayAction{Kind: "review", Review: review, Remaining: remaining}
		}
	}
	if a.Plan != nil && len(a.Plan.Items) > 0 {
		for _, task := range a.Plan.Items {
			if !a.Done[task.ID] {
				return DayAction{Kind: "begin"}
			}
		}
		return DayAction{Kind: "summary"}
	}
	return DayAction{Kind: "choose"}
}
