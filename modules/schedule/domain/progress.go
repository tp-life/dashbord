package domain

import "math"

// GoalProgressMode 定义目标的四种进度计算方式（Q29）。
const (
	ProgressModeAuto       = "auto"        // 完成率（默认，直属任务 + 有效阶段任务并集去重）
	ProgressModeStageWeight = "stage_weight" // 阶段权重（总权重须为 100%，含直属任务独立组）
	ProgressModeNumeric    = "numeric"     // 数值指标（目标值 > 0，上限 100% 保留原始值）
	ProgressModeManual     = "manual"      // 手动进度（0-100%）
)

// GoalTaskRef 描述参与目标进度的单条任务（只计顶层任务，子任务不重复计入分母）。
type GoalTaskRef struct {
	ID        string
	GoalID    string
	Done      bool
	Abandoned bool
	Deleted   bool
}

// GoalStageInput 描述一个阶段目标及其权重与状态。
type GoalStageInput struct {
	ID       string
	Title    string
	Weight   int // 0..100
	Archived bool
	Deleted  bool
}

// GoalProgressInput 为目标进度计算的纯输入快照。
type GoalProgressInput struct {
	GoalID         string
	Status         string // active | paused | done | archived
	Mode           string // auto | stage_weight | numeric | manual
	ManualProgress int
	DirectWeight   int // 有直属任务且按阶段权重计算时分配给直属任务组的权重
	MetricUnit     string
	MetricTarget   float64
	MetricCurrent  float64
	Stages         []GoalStageInput
	Tasks          []GoalTaskRef // 该目标及所有阶段下关联的任务列表
}

// ProgressGroupBreakdown 给出单组（直属任务或某阶段）的分子、分母与权重贡献。
type ProgressGroupBreakdown struct {
	GroupID      string  `json:"group_id"`
	Label        string  `json:"label"`
	Done         int     `json:"done"`
	Total        int     `json:"total"`
	Weight       int     `json:"weight,omitempty"`
	Contribution float64 `json:"contribution,omitempty"`
}

// GoalProgressResult 统一供目标列表、详情与规划引擎读取（修复 A11）。
type GoalProgressResult struct {
	Percent            int                      `json:"percent"`
	DoneCount          int                      `json:"done_count"`
	TotalCount         int                      `json:"total_count"`
	ExcludedCount      int                      `json:"excluded_count,omitempty"`
	Calculable         bool                     `json:"calculable"`
	Summary            string                   `json:"summary"`
	NeedsConfirmation  bool                     `json:"needs_confirmation,omitempty"` // 满格（100%）但尚未显式确认完成
	WeightInvalid      bool                     `json:"weight_invalid,omitempty"`     // 阶段权重总和不等于 100%
	Groups             []ProgressGroupBreakdown `json:"groups,omitempty"`
}

// ComputeGoalProgress 按四种模式统一计算目标进度：
// - 自动完成率：直属任务与有效阶段任务的稳定标识并集去重，排除已放弃与回收站条目；
// - 阶段权重：直属任务存在时作为独立组参与权重分配，校验总权重为 100%；
// - 数值指标：目标值须 > 0，显示百分比封顶 100%，不从日历推算投入；
// - 手动进度：0–100%；任一模式达到 100% 且状态非 done 时标记 NeedsConfirmation=true。
func ComputeGoalProgress(in GoalProgressInput) GoalProgressResult {
	activeStages := map[string]GoalStageInput{}
	for _, st := range in.Stages {
		if !st.Archived && !st.Deleted {
			activeStages[st.ID] = st
		}
	}

	// 归集直属任务与各有效阶段任务，按任务 ID 去重，排除已放弃/回收站。
	seenGlobal := map[string]bool{}
	directTasks := []GoalTaskRef{}
	stageTasks := map[string][]GoalTaskRef{}
	excluded := 0

	for _, t := range in.Tasks {
		if t.Abandoned || t.Deleted {
			excluded++
			continue
		}
		if t.GoalID != in.GoalID {
			if _, ok := activeStages[t.GoalID]; !ok {
				continue
			}
		}
		if seenGlobal[t.ID] {
			continue
		}
		seenGlobal[t.ID] = true
		if t.GoalID == in.GoalID {
			directTasks = append(directTasks, t)
		} else {
			stageTasks[t.GoalID] = append(stageTasks[t.GoalID], t)
		}
	}

	totalAll := len(directTasks)
	doneAll := countDone(directTasks)
	for _, st := range in.Stages {
		if st.Archived || st.Deleted {
			continue
		}
		ts := stageTasks[st.ID]
		totalAll += len(ts)
		doneAll += countDone(ts)
	}

	res := GoalProgressResult{
		DoneCount:     doneAll,
		TotalCount:    totalAll,
		ExcludedCount: excluded,
	}

	mode := in.Mode
	if mode == "" {
		mode = ProgressModeAuto
	}

	switch mode {
	case ProgressModeManual:
		p := clampInt(in.ManualProgress, 0, 100)
		res.Percent = p
		res.Calculable = true
		res.Summary = "手动进度"
	case ProgressModeNumeric:
		if in.MetricTarget <= 0 {
			res.Calculable = false
			res.Summary = "目标数值未设置"
		} else {
			ratio := in.MetricCurrent / in.MetricTarget
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			res.Percent = int(math.Round(ratio * 100))
			res.Calculable = true
			res.Summary = "按数值指标计算"
		}
	case ProgressModeStageWeight:
		var groups []ProgressGroupBreakdown
		weightSum := 0
		if len(directTasks) > 0 || in.DirectWeight > 0 {
			dDone := countDone(directTasks)
			dTot := len(directTasks)
			contrib := 0.0
			if dTot > 0 {
				contrib = float64(in.DirectWeight) * float64(dDone) / float64(dTot)
			}
			groups = append(groups, ProgressGroupBreakdown{
				GroupID:      in.GoalID,
				Label:        "直属任务",
				Done:         dDone,
				Total:        dTot,
				Weight:       in.DirectWeight,
				Contribution: contrib,
			})
			weightSum += in.DirectWeight
		}
		for _, st := range in.Stages {
			if st.Archived || st.Deleted {
				continue
			}
			ts := stageTasks[st.ID]
			sDone := countDone(ts)
			sTot := len(ts)
			contrib := 0.0
			if sTot > 0 {
				contrib = float64(st.Weight) * float64(sDone) / float64(sTot)
			}
			groups = append(groups, ProgressGroupBreakdown{
				GroupID:      st.ID,
				Label:        st.Title,
				Done:         sDone,
				Total:        sTot,
				Weight:       st.Weight,
				Contribution: contrib,
			})
			weightSum += st.Weight
		}
		res.Groups = groups
		if len(groups) == 0 {
			res.Calculable = false
			res.Summary = "尚无可计算项"
		} else {
			res.WeightInvalid = weightSum != 100
			sumContrib := 0.0
			for _, g := range groups {
				sumContrib += g.Contribution
			}
			res.Percent = clampInt(int(math.Round(sumContrib)), 0, 100)
			res.Calculable = !res.WeightInvalid
			if res.WeightInvalid {
				res.Summary = "阶段权重合计不为 100%，请重新分配"
			} else {
				res.Summary = "按阶段权重汇总"
			}
		}
	default: // ProgressModeAuto (完成率)
		if totalAll == 0 {
			res.Calculable = false
			res.Summary = "尚无可计算项"
		} else {
			res.Percent = clampInt(int(math.Round(float64(doneAll)*100/float64(totalAll))), 0, 100)
			res.Calculable = true
			res.Summary = "按有效任务完成率汇总"
		}
	}

	if in.Status == "done" {
		res.Percent = 100
		res.Calculable = true
		res.NeedsConfirmation = false
	} else if res.Calculable && res.Percent >= 100 {
		// Q29: 满格只提示验收，不得自动标记目标完成。
		res.NeedsConfirmation = true
	}
	return res
}

func countDone(list []GoalTaskRef) int {
	n := 0
	for _, t := range list {
		if t.Done {
			n++
		}
	}
	return n
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
