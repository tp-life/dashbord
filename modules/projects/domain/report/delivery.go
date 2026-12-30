// 月报与迭代报告按当前可见的计划对照交付。计划区间、截止约束和迭代的关闭决定互不替代。
package report

import "time"

// DeliveryState 是任务相对单个目标的结果。未完成的任务可能尚未到期，不能据此判定延期。
type DeliveryState string

const (
	OnTime      DeliveryState = "按期交付"
	Late        DeliveryState = "超期交付"
	Outstanding DeliveryState = "仍未完成"
	Withdrawn   DeliveryState = "非交付关闭"
	UnknownDate DeliveryState = "缺少交付时间"
)

// Comparison 是一个目标对应的当前结果。定时截止保留绝对时刻，全天截止与计划结束只比较报告时区的自然日。
type Comparison struct {
	Task      Task
	Target    string
	State     DeliveryState
	Completed string
}

// DeliveryGroup 单独汇总一个口径，分类互斥。各组间可能存在同一任务，不能将组内交付数相加作为总交付。
type DeliveryGroup struct {
	Rows   []Comparison
	Counts map[DeliveryState]int
}

// Deliveries 将当前计划结束日、截止时间分别与实际完成时间比较。Outside 只表示期间交付未落在本期计划集合。
type Deliveries struct {
	Planned, Due DeliveryGroup
	Outside      []Task
}

// compare 接收 task（已保存任务）、day（目标自然日）、instant（定时截止，可为空）和 loc（报告时区）。
// 返回相对目标的交付情况，无异常。无完成时间或取消关闭均不能推断为按时交付。精确到时刻的目标允许恰好在截止时交付。
func compare(task Task, day string, instant *time.Time, loc *time.Location) Comparison {
	row := Comparison{Task: task, Target: day, State: Outstanding}
	if instant != nil {
		row.Target = instant.In(loc).Format(time.RFC3339Nano)
	}
	if task.Status != "done" {
		return row
	}
	if task.EndReason != "" {
		row.State = Withdrawn
		return row
	}
	if task.Done == nil || task.Done.IsZero() {
		row.State = UnknownDate
		return row
	}
	done := task.Done.In(loc)
	row.State = OnTime
	row.Completed = done.Format(time.DateOnly)
	late := row.Completed > day
	if instant != nil {
		row.Completed = done.Format(time.RFC3339Nano)
		late = done.After(*instant)
	}
	if late {
		row.State = Late
	}
	return row
}

// add 接收 row（已判定的单项结果），同步维护明细与分类计数，无返回值或错误。每个目标集合已经按任务去重。
func (g *DeliveryGroup) add(row Comparison) {
	if g.Counts == nil {
		g.Counts = make(map[DeliveryState]int)
	}
	g.Counts[row.State]++
	g.Rows = append(g.Rows, row)
}

// Compare 接收 tasks（同一快照的可见任务），按稳定标识去重，返回期间计划及到期对照，无异常。
// 目标在本期的任务可能提前或跨期完成，按目标归组。交付在本期但计划结束不在本期的任务另列，不能据此声称中途加项。
func (w Window) Compare(tasks []Task) Deliveries {
	var result Deliveries
	seen := make(map[string]bool, len(tasks))
	first, after := w.From.Format(time.DateOnly), w.To.Format(time.DateOnly)
	loc := w.From.Location()
	for _, task := range tasks {
		if task.ID == "" || seen[task.ID] || !task.Created.Before(w.To) {
			continue
		}
		seen[task.ID] = true
		if task.PlanEnd >= first && task.PlanEnd < after {
			result.Planned.add(compare(task, task.PlanEnd, nil, loc))
		} else if w.delivered(task) {
			result.Outside = append(result.Outside, task)
		}
		if task.Due != nil && !task.Due.Before(w.From) && task.Due.Before(w.To) {
			instant := task.Due
			if task.AllDay {
				instant = nil
			}
			result.Due.add(compare(task, task.Due.In(loc).Format(time.DateOnly), instant, loc))
		}
	}
	return result
}

// delivered 接收 task（任务快照），返回是否构成报告期间的交付，无异常。报告正文与计划对照共用同一左闭右开口径。
func (w Window) delivered(task Task) bool {
	return task.Status == "done" && task.EndReason == "" && task.Done != nil && !task.Done.IsZero() && !task.Done.Before(w.From) && task.Done.Before(w.To)
}
