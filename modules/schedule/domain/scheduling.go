package domain

import (
	"fmt"
	"sort"
	"time"
)

// Interval 表示左闭右开时间区间 [Start, End)。
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Minutes 返回区间长度（分钟，非负）。
func (iv Interval) Minutes() int {
	if !iv.End.After(iv.Start) {
		return 0
	}
	return int(iv.End.Sub(iv.Start).Minutes())
}

// Overlaps 判断两个左闭右开区间是否相交。
func (iv Interval) Overlaps(other Interval) bool {
	return iv.Start.Before(other.End) && other.Start.Before(iv.End)
}

// MergeIntervals 排序并合并重叠或首尾相接的时间区间。
func MergeIntervals(in []Interval) []Interval {
	valid := make([]Interval, 0, len(in))
	for _, iv := range in {
		if iv.End.After(iv.Start) {
			valid = append(valid, iv)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Slice(valid, func(i, j int) bool {
		if !valid[i].Start.Equal(valid[j].Start) {
			return valid[i].Start.Before(valid[j].Start)
		}
		return valid[i].End.Before(valid[j].End)
	})
	out := []Interval{valid[0]}
	for _, iv := range valid[1:] {
		last := &out[len(out)-1]
		if !iv.Start.After(last.End) {
			if iv.End.After(last.End) {
				last.End = iv.End
			}
		} else {
			out = append(out, iv)
		}
	}
	return out
}

// SubtractIntervals 从可用窗口集合中扣除忙碌区间集合，返回有序不重叠空档。
func SubtractIntervals(windows, busy []Interval) []Interval {
	wMerged := MergeIntervals(windows)
	bMerged := MergeIntervals(busy)
	if len(wMerged) == 0 {
		return nil
	}
	if len(bMerged) == 0 {
		return wMerged
	}
	var out []Interval
	for _, w := range wMerged {
		cur := w.Start
		for _, b := range bMerged {
			if !b.End.After(cur) {
				continue
			}
			if !b.Start.Before(w.End) {
				break
			}
			if b.Start.After(cur) {
				out = append(out, Interval{Start: cur, End: b.Start})
			}
			if b.End.After(cur) {
				cur = b.End
			}
			if !cur.Before(w.End) {
				break
			}
		}
		if cur.Before(w.End) {
			out = append(out, Interval{Start: cur, End: w.End})
		}
	}
	return out
}

// UnionMinutes 计算一组区间的并集总分钟数（避免重叠重复计入）。
func UnionMinutes(in []Interval) int {
	total := 0
	for _, iv := range MergeIntervals(in) {
		total += iv.Minutes()
	}
	return total
}

// ClipIntervals 将区间集合裁切到 [boundStart, boundEnd) 内。
func ClipIntervals(in []Interval, boundStart, boundEnd time.Time) []Interval {
	if !boundEnd.After(boundStart) {
		return nil
	}
	var out []Interval
	for _, iv := range in {
		s, e := iv.Start, iv.End
		if s.Before(boundStart) {
			s = boundStart
		}
		if e.After(boundEnd) {
			e = boundEnd
		}
		if e.After(s) {
			out = append(out, Interval{Start: s, End: e})
		}
	}
	return out
}

// SchedulePolicy 定义单日排程约束（Q13–Q15）。
type SchedulePolicy struct {
	UtilizationPct   int // 默认 80（%）
	BufferMinutes    int // 默认 10（连续块间缓冲）
	MaxBlockMinutes  int // 默认 90（单个长任务自动块上限）
	MinBlockMinutes  int // 默认 15（最短自动安排）
	DefaultEstMin    int // 默认 30（未估时任务本次估算）
	DailyBudgetMin   int // 当日任务总预算（分钟）
	SnapMinutes      int // 默认 15（对齐步长）
}

// DefaultSchedulePolicy 返回 V2 规划默认参数。
func DefaultSchedulePolicy(dailyBudgetMin int) SchedulePolicy {
	if dailyBudgetMin < 0 {
		dailyBudgetMin = 0
	}
	return SchedulePolicy{
		UtilizationPct:  80,
		BufferMinutes:   10,
		MaxBlockMinutes: 90,
		MinBlockMinutes: 15,
		DefaultEstMin:   30,
		DailyBudgetMin:  dailyBudgetMin,
		SnapMinutes:     15,
	}
}

// CandidateTask 是待排程的候选任务或子任务。
type CandidateTask struct {
	ID               string
	Title            string
	Priority         int // 0..3
	HasGoal          bool
	EstMinutes       int // 0 表示未知
	AlreadyPlannedMin int
	DueAt            *time.Time
	AllowSplit       bool
	UserOrder        int
	IsFocus          bool
}

// ExistingBlock 表示当日已有时间块（用于冲突检测、重排差异和预算核算）。
type ExistingBlock struct {
	ID          string
	TodoID      string
	Title       string
	Start       time.Time
	End         time.Time
	Locked      bool
	ManagedMode string // manual | suggested | auto
}

// AvailabilitySummary 明确区分实际空档分钟数与自动排程新增额度（Q13 / A10）。
type AvailabilitySummary struct {
	FreeSlots         []Interval `json:"free_slots"`
	TotalFreeMinutes  int        `json:"total_free_minutes"`
	ReservedBlockMin  int        `json:"reserved_block_minutes"`
	AutoQuotaMinutes  int        `json:"auto_quota_minutes"`
	BusyUnionMinutes  int        `json:"busy_union_minutes"`
}

// ComputeAvailability 实现排程过程步骤 1–3：
// 1. 裁切过去时间与日界；
// 2. 合并忙碌区间（固定日程 + 忙碌全天 + 已有块及其缓冲，重叠缓冲只扣一次）；
// 3. 计算双约束额度：min(剩余空档 * 使用率, 每日任务预算 - 本日已保留任务块分钟)，最低 0。
// 固定会议已占空档，绝不从任务预算重复扣减。
func ComputeAvailability(dayStart, dayEnd, now time.Time, windows, fixedBusy []Interval, existingBlocks []ExistingBlock, policy SchedulePolicy) AvailabilitySummary {
	if policy.UtilizationPct <= 0 || policy.UtilizationPct > 100 {
		policy.UtilizationPct = 80
	}
	if policy.BufferMinutes < 0 {
		policy.BufferMinutes = 0
	}

	// 裁切可用窗口：不超过日界，且今天裁掉已过去部分（向上对齐到步长）。
	effStart := dayStart
	if now.After(effStart) {
		effStart = roundUpTime(now, max(policy.SnapMinutes, 1))
	}
	clippedWin := ClipIntervals(windows, effStart, dayEnd)
	if len(clippedWin) == 0 {
		// 即使没有未来可用窗口，仍统计本日全部已保留任务块分钟数。
		reserved := 0
		for _, blk := range existingBlocks {
			reserved += UnionMinutes(ClipIntervals([]Interval{{Start: blk.Start, End: blk.End}}, dayStart, dayEnd))
		}
		return AvailabilitySummary{
			ReservedBlockMin: reserved,
			BusyUnionMinutes: UnionMinutes(ClipIntervals(fixedBusy, dayStart, dayEnd)),
		}
	}

	// 固定忙碌区间（不含缓冲）。
	busyAll := ClipIntervals(fixedBusy, dayStart, dayEnd)
	busyUnion := UnionMinutes(busyAll)

	// 已有任务块（含其前后缓冲；重叠缓冲通过 MergeIntervals 自然只扣一次）。
	var blockIntervals []Interval
	buf := time.Duration(policy.BufferMinutes) * time.Minute
	for _, blk := range existingBlocks {
		clipped := ClipIntervals([]Interval{{Start: blk.Start, End: blk.End}}, dayStart, dayEnd)
		blockIntervals = append(blockIntervals, clipped...)
		for _, c := range clipped {
			busyAll = append(busyAll, Interval{
				Start: maxTime(dayStart, c.Start.Add(-buf)),
				End:   minTime(dayEnd, c.End.Add(buf)),
			})
		}
	}
	reservedMin := UnionMinutes(blockIntervals)

	freeSlots := SubtractIntervals(clippedWin, busyAll)
	totalFree := 0
	for _, s := range freeSlots {
		totalFree += s.Minutes()
	}

	utilCap := (totalFree * policy.UtilizationPct) / 100
	budgetRemain := policy.DailyBudgetMin - reservedMin
	if budgetRemain < 0 {
		budgetRemain = 0
	}
	quota := utilCap
	if budgetRemain < quota {
		quota = budgetRemain
	}
	if quota < 0 {
		quota = 0
	}

	return AvailabilitySummary{
		FreeSlots:        freeSlots,
		TotalFreeMinutes: totalFree,
		ReservedBlockMin: reservedMin,
		AutoQuotaMinutes: quota,
		BusyUnionMinutes: busyUnion,
	}
}

// ProposedBlock 表示排程算法建议写入的一个时间块。
type ProposedBlock struct {
	TaskID string    `json:"task_id"`
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Reason string    `json:"reason"`
}

// UnscheduledTask 说明未能排入或仅部分排入的原因。
type UnscheduledTask struct {
	TaskID           string `json:"task_id"`
	Title            string `json:"title"`
	RemainingMinutes int    `json:"remaining_minutes"`
	Reason           string `json:"reason"`
}

// SchedulePlanResult 汇总一次排程分配结果。
type SchedulePlanResult struct {
	Availability AvailabilitySummary `json:"availability"`
	Proposed     []ProposedBlock     `json:"proposed"`
	Unscheduled  []UnscheduledTask   `json:"unscheduled"`
}

// PlanTasks 实现排程步骤 4–5：按优先级/重点/截止风险/目标排序候选任务，
// 在双约束额度与连续空档内分配整块或合法拆分块，绝不越窗、绝不跨午夜、绝不超额度。
func PlanTasks(dayStart, dayEnd, now time.Time, windows, fixedBusy []Interval, existingBlocks []ExistingBlock, tasks []CandidateTask, policy SchedulePolicy) SchedulePlanResult {
	if policy.MinBlockMinutes <= 0 {
		policy.MinBlockMinutes = 15
	}
	if policy.MaxBlockMinutes < policy.MinBlockMinutes {
		policy.MaxBlockMinutes = 90
	}
	if policy.DefaultEstMin <= 0 {
		policy.DefaultEstMin = 30
	}

	avail := ComputeAvailability(dayStart, dayEnd, now, windows, fixedBusy, existingBlocks, policy)
	res := SchedulePlanResult{Availability: avail}
	if len(tasks) == 0 {
		return res
	}

	// 复制并按确定性规则排序候选任务。
	ordered := append([]CandidateTask(nil), tasks...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].IsFocus != ordered[j].IsFocus {
			return ordered[i].IsFocus
		}
		if ordered[i].Priority != ordered[j].Priority {
			return ordered[i].Priority > ordered[j].Priority
		}
		di, dj := ordered[i].DueAt != nil, ordered[j].DueAt != nil
		if di != dj {
			return di
		}
		if di && dj && !ordered[i].DueAt.Equal(*ordered[j].DueAt) {
			return ordered[i].DueAt.Before(*ordered[j].DueAt)
		}
		if ordered[i].HasGoal != ordered[j].HasGoal {
			return ordered[i].HasGoal
		}
		if ordered[i].UserOrder != ordered[j].UserOrder {
			return ordered[i].UserOrder < ordered[j].UserOrder
		}
		return ordered[i].ID < ordered[j].ID
	})

	// 剩余可用空档拷贝，逐块扣减并预留块间缓冲。
	slots := append([]Interval(nil), avail.FreeSlots...)
	remQuota := avail.AutoQuotaMinutes
	buf := time.Duration(policy.BufferMinutes) * time.Minute

	for _, t := range ordered {
		est := t.EstMinutes
		if est <= 0 {
			est = policy.DefaultEstMin
		}
		need := est - t.AlreadyPlannedMin
		if need <= 0 {
			continue
		}
		if remQuota < policy.MinBlockMinutes {
			res.Unscheduled = append(res.Unscheduled, UnscheduledTask{
				TaskID: t.ID, Title: t.Title, RemainingMinutes: need,
				Reason: "本日自动排程额度已满",
			})
			continue
		}

		// 不允许拆分的任务必须一次性完整放入某单个空档且不超过剩余额度。
		if !t.AllowSplit {
			if need > remQuota {
				res.Unscheduled = append(res.Unscheduled, UnscheduledTask{
					TaskID: t.ID, Title: t.Title, RemainingMinutes: need,
					Reason: fmt.Sprintf("剩余自动排程额度 %d 分钟不足以完整安排 %d 分钟", remQuota, need),
				})
				continue
			}
			placed := false
			for idx := range slots {
				if slots[idx].Minutes() < need {
					continue
				}
				start := slots[idx].Start
				end := start.Add(time.Duration(need) * time.Minute)
				if t.DueAt != nil && end.After(*t.DueAt) {
					continue
				}
				if end.After(dayEnd) {
					continue
				}
				res.Proposed = append(res.Proposed, ProposedBlock{
					TaskID: t.ID, Title: t.Title, Start: start, End: end,
					Reason: "完整放入连续空档",
				})
				slots[idx].Start = minTime(slots[idx].End, end.Add(buf))
				remQuota -= need
				placed = true
				break
			}
			if !placed {
				res.Unscheduled = append(res.Unscheduled, UnscheduledTask{
					TaskID: t.ID, Title: t.Title, RemainingMinutes: need,
					Reason: "今天没有足够的连续空档",
				})
			}
			continue
		}

		// 允许拆分：尽量完整放入，否则按 [MinBlockMinutes, MaxBlockMinutes] 分块填充。
		left := need
		for left >= policy.MinBlockMinutes && remQuota >= policy.MinBlockMinutes {
			want := min(left, min(policy.MaxBlockMinutes, remQuota))
			// 避免留出小于 MinBlockMinutes 的无法排入碎片：若剩余不足最短块则适当缩小当前块。
			if left-want > 0 && left-want < policy.MinBlockMinutes && want-policy.MinBlockMinutes >= policy.MinBlockMinutes {
				want = left - policy.MinBlockMinutes
			}
			placedChunk := false
			for idx := range slots {
				availMin := slots[idx].Minutes()
				if availMin < policy.MinBlockMinutes {
					continue
				}
				chunk := min(want, availMin)
				if chunk < policy.MinBlockMinutes {
					continue
				}
				start := slots[idx].Start
				end := start.Add(time.Duration(chunk) * time.Minute)
				if t.DueAt != nil && end.After(*t.DueAt) {
					continue
				}
				if end.After(dayEnd) {
					continue
				}
				reason := "放入连续空档"
				if chunk < need {
					reason = "按时长上限拆分安排"
				}
				res.Proposed = append(res.Proposed, ProposedBlock{
					TaskID: t.ID, Title: t.Title, Start: start, End: end, Reason: reason,
				})
				slots[idx].Start = minTime(slots[idx].End, end.Add(buf))
				remQuota -= chunk
				left -= chunk
				placedChunk = true
				break
			}
			if !placedChunk {
				break
			}
		}
		if left > 0 {
			res.Unscheduled = append(res.Unscheduled, UnscheduledTask{
				TaskID: t.ID, Title: t.Title, RemainingMinutes: left,
				Reason: "当日剩余空档或额度不足，保留未排量",
			})
		}
	}
	return res
}

// ConflictDiffItem 描述临时事件冲突引起的单块处理建议（例 C / Q16）。
type ConflictDiffItem struct {
	BlockID  string     `json:"block_id"`
	TaskID   string     `json:"task_id"`
	Title    string     `json:"title"`
	Action   string     `json:"action"` // keep_locked | move | unscheduled
	OldStart time.Time  `json:"old_start"`
	OldEnd   time.Time  `json:"old_end"`
	NewStart *time.Time `json:"new_start,omitempty"`
	NewEnd   *time.Time `json:"new_end,omitempty"`
	Reason   string     `json:"reason"`
}

// ResolveConflictDiff 针对临时插入的固定会议（newMeeting），检测受影响的现有时间块：
// 锁定块一律保持原位（keep_locked）并提示用户手动处理；未锁定块尝试在当日其余空档中重排（move），无空档则标为 unscheduled。
func ResolveConflictDiff(dayStart, dayEnd, now time.Time, windows, fixedBusy []Interval, newMeeting Interval, existingBlocks []ExistingBlock, policy SchedulePolicy) []ConflictDiffItem {
	var affected []ExistingBlock
	var unaffected []ExistingBlock
	for _, blk := range existingBlocks {
		if (Interval{Start: blk.Start, End: blk.End}).Overlaps(newMeeting) {
			affected = append(affected, blk)
		} else {
			unaffected = append(unaffected, blk)
		}
	}
	if len(affected) == 0 {
		return nil
	}

	// 新忙碌集包含原固定忙碌 + 新会议；保持块包含未受影响块 + 所有受影响的锁定块。
	allBusy := append(append([]Interval(nil), fixedBusy...), newMeeting)
	keepBlocks := append([]ExistingBlock(nil), unaffected...)
	var toMove []ExistingBlock
	var diffs []ConflictDiffItem
	for _, blk := range affected {
		if blk.Locked {
			keepBlocks = append(keepBlocks, blk)
			diffs = append(diffs, ConflictDiffItem{
				BlockID: blk.ID, TaskID: blk.TodoID, Title: blk.Title,
				Action: "keep_locked", OldStart: blk.Start, OldEnd: blk.End,
				Reason: "已锁定时间块保持原位，请手动调整冲突",
			})
		} else {
			toMove = append(toMove, blk)
		}
	}

	// 为未锁定受影响块计算当日可用空档（临时移出待移动块，避免自我占位）。
	avail := ComputeAvailability(dayStart, dayEnd, now, windows, allBusy, keepBlocks, policy)
	slots := append([]Interval(nil), avail.FreeSlots...)
	buf := time.Duration(policy.BufferMinutes) * time.Minute

	for _, blk := range toMove {
		need := int(blk.End.Sub(blk.Start).Minutes())
		if need <= 0 {
			need = max(policy.MinBlockMinutes, 15)
		}
		moved := false
		for idx := range slots {
			if slots[idx].Minutes() < need {
				continue
			}
			ns := slots[idx].Start
			ne := ns.Add(time.Duration(need) * time.Minute)
			if ne.After(dayEnd) {
				continue
			}
			diffs = append(diffs, ConflictDiffItem{
				BlockID: blk.ID, TaskID: blk.TodoID, Title: blk.Title,
				Action: "move", OldStart: blk.Start, OldEnd: blk.End,
				NewStart: &ns, NewEnd: &ne,
				Reason: "与新增固定日程冲突，建议移至可用空档",
			})
			slots[idx].Start = minTime(slots[idx].End, ne.Add(buf))
			moved = true
			break
		}
		if !moved {
			diffs = append(diffs, ConflictDiffItem{
				BlockID: blk.ID, TaskID: blk.TodoID, Title: blk.Title,
				Action: "unscheduled", OldStart: blk.Start, OldEnd: blk.End,
				Reason: "冲突且当日无替代连续空档，建议改日或手动安排",
			})
		}
	}
	return diffs
}

func roundUpTime(t time.Time, snapMinutes int) time.Time {
	if snapMinutes <= 1 {
		return t.Truncate(time.Minute)
	}
	t = t.Truncate(time.Minute)
	rem := (snapMinutes - (t.Minute() % snapMinutes)) % snapMinutes
	if rem == 0 {
		return t
	}
	return t.Add(time.Duration(rem) * time.Minute)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
