// 外部任务只贡献约束。日程领域根据当日容量决定可选窗口，确认时用最新窗口验证用户调整后的整批安排。
package domain

import (
	"errors"
	"slices"
	"time"
)

// ReferenceDay 是一次规划的可用范围。剩余工作量与今日容量分离，容量不足的分钟仍由来源任务持有。
type ReferenceDay struct {
	Free      []Interval `json:"free"`
	Suggested []Interval `json:"suggested"`
	Remaining int        `json:"remaining"`
	Capacity  int        `json:"capacity"`
	Buffer    int        `json:"buffer"`
	MaxBlock  int        `json:"max_block"`
	MinBlock  int        `json:"min_block"`
}

// PlanReference 接收 start、end、now、earliest、due（当日边界、当前时刻和可选约束）、windows、busy（窗口与固定占用）、
// blocks（已有时间块）、policy（当日策略）、need（未排分钟）与 automatic（是否主动请求自动建议），返回可用时段与建议，无错误。
// 先扣除已有占用和缓冲，再裁剪任务边界。手动安排遵守预算，自动安排还要满足使用率和分块策略。
func PlanReference(start, end, now, earliest, due time.Time, windows, busy []Interval, blocks []ExistingBlock, policy SchedulePolicy, need int, automatic bool) ReferenceDay {
	from, to := start, end
	if earliest.After(from) {
		from = earliest
	}
	if now.After(from) {
		from = now
	}
	if !due.IsZero() && due.Before(to) {
		to = due
	}
	allowed := ClipIntervals(windows, from, to)
	avail := ComputeAvailability(start, end, now, allowed, busy, blocks, policy)
	result := ReferenceDay{Free: []Interval{}, Suggested: []Interval{}, Remaining: max(0, need), Buffer: max(0, policy.BufferMinutes), MinBlock: 1, MaxBlock: 1440}
	// 秒级的最早时刻向上取整，不让分钟输入落在过去或刚好侵占一个固定事件的尾部。
	for _, v := range avail.FreeSlots {
		if v.Start.Before(from) {
			v.Start = from
		}
		v.Start = v.Start.Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
		v.End = v.End.Truncate(time.Minute)
		if v.End.After(v.Start) {
			result.Free = append(result.Free, v)
		}
	}
	result.Capacity = max(0, min(result.Remaining, policy.DailyBudgetMin-avail.ReservedBlockMin, UnionMinutes(result.Free)))
	if !automatic {
		return result
	}
	result.Capacity = min(result.Capacity, avail.AutoQuotaMinutes)
	result.MinBlock = max(1, policy.MinBlockMinutes)
	result.MaxBlock = max(result.MinBlock, policy.MaxBlockMinutes)
	// 在精确空档内沿用日程拆分算法，预算已扣除已有块。再套一次使用率会重复扣减。
	policy.UtilizationPct = 100
	policy.DailyBudgetMin = result.Capacity
	policy.MinBlockMinutes, policy.MaxBlockMinutes = result.MinBlock, result.MaxBlock
	if result.Capacity > 0 {
		plan := PlanTasks(start, end, start, result.Free, nil, nil, []CandidateTask{{ID: "ref", EstMinutes: result.Remaining, AllowSplit: true}}, policy)
		// 两个空档可能只隔一场很短的会议。拆分器在同一空档内预留间隔，跨空档还需检查上一块的尾部。
		var next time.Time
		for _, block := range plan.Proposed {
			slot := Interval{Start: block.Start, End: block.End}
			if slot.Start.Before(next) {
				slot.Start = next
			}
			if slot.Minutes() < result.MinBlock {
				continue
			}
			result.Suggested = append(result.Suggested, slot)
			next = slot.End.Add(time.Duration(result.Buffer) * time.Minute)
		}
	}
	return result
}

// Confirm 接收 selected（调整后的时间段数组），返回按时间排序的副本或容量、边界和重叠错误。
// 只允许整分钟时段，逐项检查窗口包含关系和相邻缓冲。任一项冲突整批退回，不部分抢占。
func (d ReferenceDay) Confirm(selected []Interval) ([]Interval, error) {
	if len(selected) == 0 || len(selected) > 1440 {
		return nil, errors.New("请至少选择一个有效时间块")
	}
	ordered := slices.Clone(selected)
	// 比较 a、b（待确认区间）的开始时间，返回排序值，无异常。
	slices.SortFunc(ordered, func(a, b Interval) int { return a.Start.Compare(b.Start) })
	left := d.Capacity
	for i, v := range ordered {
		n := v.Minutes()
		if n < d.MinBlock || n > d.MaxBlock || n > left || !v.Start.Truncate(time.Minute).Equal(v.Start) || !v.End.Truncate(time.Minute).Equal(v.End) {
			return nil, errors.New("请核对时间块长度和今日剩余容量")
		}
		if i > 0 && v.Start.Before(ordered[i-1].End.Add(time.Duration(d.Buffer)*time.Minute)) {
			return nil, errors.New("时间块重叠或未保留足够间隔")
		}
		ok := false
		for _, free := range d.Free {
			if !v.Start.Before(free.Start) && !v.End.After(free.End) {
				ok = true
				break
			}
		}
		if !ok {
			return nil, errors.New("所选时间已不可用，请重新预览")
		}
		left -= n
	}
	return ordered, nil
}
