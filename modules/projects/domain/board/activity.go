// 计划变化只描述一次本机操作的可观察结果。这里不接收标题、原因、说明或其他可能在日后失去访问权限的正文。
package board

import "strings"

// TaskState 是比较前后状态需要的最小值对象。未提供旧状态表示新建，不能从新建时间追溯旧记录。
type TaskState struct {
	Status, EndReason, Iteration string
	Blocked, Waiting             bool
}

// PlanChange 将一次操作中的多项变化合成一个事件。Risk 只统计未关闭且显式标记阻塞或等待的任务进出次数。
type PlanChange struct {
	Summary string
	Risk    int
}

// taskStage 接收 s（已通过状态校验的任务投影），返回固定阶段名称。取消不计成交付，未知值不解释为完成。
func taskStage(s TaskState) string {
	switch s.Status {
	case "todo":
		return "待办"
	case "doing":
		return "进行中"
	case "done":
		if s.EndReason == Cancelled {
			return "已取消"
		}
		return "已完成"
	}
	return "状态未知"
}

// openRisk 接收 s（任务状态），返回是否仍需跟进显式风险，无异常。结束后不再属于开放风险，但不推断原因已经消除。
func openRisk(s TaskState) bool {
	return s.Status != "done" && (s.Blocked || s.Waiting)
}

// TaskChange 接收 before（原任务，可空）、after（新状态）、dueChanged（到期设置变化）和 columnChanged（实际跨列）。
// 返回单次变更摘要和风险变化，无错误。只编辑标题、提醒或排序不生成计划事件，阻塞与等待同时存在也只计一项风险。
func TaskChange(before *TaskState, after TaskState, dueChanged, columnChanged bool) PlanChange {
	var parts []string
	var prior TaskState
	if before == nil {
		parts = append(parts, "新建任务 · "+taskStage(after))
	} else {
		prior = *before
		if taskStage(prior) != taskStage(after) {
			parts = append(parts, taskStage(prior)+" → "+taskStage(after))
		} else if columnChanged {
			parts = append(parts, "调整看板列")
		}
		if dueChanged {
			parts = append(parts, "调整到期设置")
		}
		if prior.Iteration != after.Iteration {
			switch {
			case prior.Iteration == "":
				parts = append(parts, "加入迭代")
			case after.Iteration == "":
				parts = append(parts, "移出迭代")
			default:
				parts = append(parts, "变更所属迭代")
			}
		}
	}
	if prior.Blocked != after.Blocked {
		if after.Blocked {
			parts = append(parts, "标记阻塞")
		} else {
			parts = append(parts, "解除阻塞")
		}
	}
	if prior.Waiting != after.Waiting {
		if after.Waiting {
			parts = append(parts, "标记等待")
		} else {
			parts = append(parts, "结束等待")
		}
	}
	change := PlanChange{Summary: strings.Join(parts, " · ")}
	if openRisk(prior) != openRisk(after) {
		if openRisk(after) {
			change.Risk = 1
		} else {
			change.Risk = -1
		}
	}
	return change
}

// MilestoneChange 接收 created（新建）、before 和 after（前后完成状态）、dueChanged（目标日期变化）。
// 返回固定摘要，无错误。单独的权重或说明修改不构成验收，重开与首次完成必须分开表述。
func MilestoneChange(created, before, after, dueChanged bool) PlanChange {
	var parts []string
	if created {
		parts = append(parts, "新建里程碑")
	}
	if created && after || !created && before != after {
		if after {
			parts = append(parts, "标记完成")
		} else {
			parts = append(parts, "重新打开")
		}
	}
	if !created && dueChanged {
		parts = append(parts, "调整目标日期")
	}
	return PlanChange{Summary: strings.Join(parts, " · ")}
}

// CarryChange 接收 next（是否结转至后续迭代），返回关闭决议中单个未完成任务的去向，无错误。
// 批量结转不会改变任务状态，不能据此记录一次完成、重开或风险解除。
func CarryChange(next bool) PlanChange {
	if next {
		return PlanChange{Summary: "迭代关闭 · 结转后续迭代"}
	}
	return PlanChange{Summary: "迭代关闭 · 退回待规划"}
}

// ScheduleChange 接收 direct（是否手动目标）、clear（是否清除范围），返回甘特图确认动作，无错误。
// 联动项只记录已确认的顺延，不能把模拟结果和未批准的建议当作计划事实。
func ScheduleChange(direct, clear bool) PlanChange {
	if clear {
		return PlanChange{Summary: "清除计划范围"}
	}
	if !direct {
		return PlanChange{Summary: "依赖调整 · 顺延计划范围"}
	}
	return PlanChange{Summary: "调整计划范围"}
}

// RecycleChange 接收 restored（是否恢复），返回本机生命周期操作摘要，无错误。
// 回收只是隐藏对象，不计入完成、阻塞或等待的进出次数。
func RecycleChange(restored bool) PlanChange {
	if restored {
		return PlanChange{Summary: "从回收站恢复"}
	}
	return PlanChange{Summary: "移入回收站"}
}
