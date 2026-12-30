// 计划恢复和草案合并只产生待核对安排。历史修订与任务成绩保持不可变，确认后沿用普通计划修订的同步与备份路径。
package domain

import (
	"errors"
	"slices"
	"time"
)

// PlanComparison 指定用户正在查看的规划日和版本，历史修订编号与本地草案只能选择其一。
type PlanComparison struct {
	Day      Day    `json:"day"`
	Version  string `json:"version"`
	Revision string `json:"revision,omitempty"`
	Draft    *Plan  `json:"draft,omitempty"`
}

// PlanReview 是临时结果。分开说明拒绝带回的任务和必须保留的进度，页面不可把预览当作保存回执。
type PlanReview struct {
	Plan      Plan           `json:"plan"`
	Cost      int            `json:"cost"`
	Kept      []PlanDecision `json:"kept"`
	Excluded  []PlanDecision `json:"excluded"`
	Uncertain bool           `json:"uncertain"`
}

// PlanDecision 只展示任务标题与本次处理理由，不重复下发历史笔记和来源正文。
type PlanDecision struct {
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// planIndex 接收一版任务快照，返回按规划日任务号索引的副本。上游校验已排除重复标识，无外部错误。
func planIndex(items []Task) map[string]Task {
	index := make(map[string]Task, len(items))
	for _, item := range items {
		index[item.ID] = item
	}
	return index
}

// planBase 接收草案记录的父版本摘要，返回该版本当时已采纳的任务和预算，以及是否查到。
// 迟到的分支可能改变整条前缀，此时不能按相邻版本猜测删除意图。空摘要表示草案开始时尚未采纳任何计划。
func (a Agenda) planBase(parent string) (Plan, bool) {
	if parent == "" {
		return Plan{}, true
	}
	var version string
	var plan Plan
	for _, e := range a.History {
		if version != "" && e.Plan.Parent != version {
			plan = mergeConcurrent(plan, *e.Plan)
		} else {
			plan = *e.Plan
		}
		version = stableKey(version, e.ID)
		if version == parent {
			return plan, true
		}
	}
	return Plan{}, false
}

// ReviewPlan 接收恢复或合并请求、当前目标和服务端时间，返回只读预览或需要重新读取的原因。
// 请求版本与工作日都必须仍然有效，避免在跨日、旅行切换或核对期间收到新计划时把旧选择带进另一天。
func (a Agenda) ReviewPlan(q PlanComparison, goals []Projection, now time.Time) (PlanReview, error) {
	result := PlanReview{Kept: []PlanDecision{}, Excluded: []PlanDecision{}}
	start, end, err := q.Day.Bounds()
	if err != nil || q.Day != a.Day || now.Before(start) || !now.Before(end) || a.Plan == nil || a.Version != q.Version {
		return result, errors.New("规划日或计划已有变化，请刷新后重新核对")
	}
	if (q.Draft == nil) == (q.Revision == "") {
		return result, errors.New("请选择一份要核对的历史安排或草案")
	}
	var target, base Plan
	merging := q.Draft != nil
	if merging {
		target = *q.Draft
		// 尚未提交的自由任务只有来源号，沿用正式采纳的编号与校验规则。草案中的过期调度授权一律忽略。
		target.Items = slices.Clone(target.Items)
		target.Dispatch = nil
		draft := StudyEvent{ID: "comparison", Day: a.Day, Seq: 1, Plan: &target}
		draft.normalize(0)
		if err := draft.Validate(); err != nil {
			return result, err
		}
		var found bool
		base, found = a.planBase(target.Parent)
		result.Uncertain = !found
	} else {
		for _, e := range a.History {
			if e.ID == q.Revision {
				target = *e.Plan
				break
			}
		}
		if target.Items == nil {
			return result, errors.New("找不到该日的历史修订，请刷新后重选")
		}
	}
	// 历史恢复只替换当天安排。合并时若两端都修改预算，以当前值为准，用户仍可在草案里明确修改。
	result.Plan = Plan{Parent: a.Version, Dispatch: a.Plan.Dispatch, Budget: target.Budget, Items: []Task{}, Reason: "恢复先前安排，保留锁定和已开始的任务"}
	if merging {
		result.Plan.Reason = "核对其他设备的安排后合并本机草案"
		if result.Uncertain || a.Plan.Budget != base.Budget {
			result.Plan.Budget = a.Plan.Budget
		}
	}
	current, prior, wanted := planIndex(a.Plan.Items), planIndex(base.Items), planIndex(target.Items)
	validate := a.routeValidator(goals)
	// 固定任务始终采用当前内容，以当前相对顺序穿插进草案。两端同时改同一任务时只保留当前版本，不悄悄覆盖。
	retained := map[string]Task{}
	for _, t := range a.Plan.Items {
		old, had := prior[t.ID]
		proposed, has := wanted[t.ID]
		reason := ""
		switch {
		case a.Done[t.ID]:
			reason = "已完成，保留成绩与用时"
		case a.Started[t.ID]:
			reason = "已经开始，保留停点"
		case t.Locked:
			reason = "当前已锁定"
		case merging && result.Uncertain:
			reason = "原基线不完整，保留当前安排"
		case merging && !had:
			reason = "其他设备新增"
		case merging && old != t:
			reason = "其他设备已调整"
		}
		if reason != "" {
			retained[t.ID] = t
			if !has || proposed != t || a.Started[t.ID] || t.Locked {
				result.Kept = append(result.Kept, PlanDecision{t.Title, reason})
			}
		}
	}
	for i, t := range target.Items {
		if _, ok := retained[t.ID]; ok {
			continue
		}
		_, live := current[t.ID]
		_, existed := prior[t.ID]
		// 迟到分支可能让原摘要不再对应任何历史前缀。此时只自动带回明确在本机新增的手填项，
		// 已有标识的缺失任务可能刚被其他设备删除，需用户重新选择，不根据旧快照猜测。
		if merging && !live && result.Uncertain && q.Draft.Items[i].ID != "" {
			result.Excluded = append(result.Excluded, PlanDecision{t.Title, "无法确认是否已移出，请重新选择"})
			continue
		}
		if merging && !live && existed {
			result.Excluded = append(result.Excluded, PlanDecision{t.Title, "其他设备已移出，本次不重新添加"})
			continue
		}
		if err := validate(t); err != nil {
			result.Excluded = append(result.Excluded, PlanDecision{t.Title, err.Error()})
			if live {
				retained[t.ID] = current[t.ID]
			}
			continue
		}
		result.Plan.Items = append(result.Plan.Items, t)
	}
	// 本机只添加或移除任务时，保留其他设备调整后的共有任务顺序。主动恢复历史时则沿用目标版本的可移动顺序。
	if merging && !result.Uncertain {
		mergeTaskOrder(result.Plan.Items, base.Items, a.Plan.Items)
	}
	result.Plan.Items = insertRetained(result.Plan.Items, a.Plan.Items, retained)
	if len(result.Plan.Items) > 128 {
		return result, errors.New("合并后超过 128 项，请先精简计划")
	}
	result.Cost = a.Cost(result.Plan.Items)
	return result, nil
}

// mergeTaskOrder 接收可移动结果、原计划和现计划，无返回值。只在本地未重排共同任务时原位套用远端顺序，保留新任务的插入位置。
func mergeTaskOrder(items, base, current []Task) {
	original, latest := planIndex(base), planIndex(current)
	positions := []int{}
	shared := map[string]Task{}
	for i, t := range items {
		if original[t.ID].ID != "" && latest[t.ID].ID != "" {
			shared[t.ID] = t
			positions = append(positions, i)
		}
	}
	i := 0
	for _, t := range base {
		if _, ok := shared[t.ID]; ok {
			if items[positions[i]].ID != t.ID {
				return
			}
			i++
		}
	}
	i = 0
	for _, t := range current {
		if v, ok := shared[t.ID]; ok {
			items[positions[i]] = v
			i++
		}
	}
}

// insertRetained 接收可移动项、当前顺序和需保留的任务，返回补齐后的完整列表。固定项依次插入原位置，前方任务变少时向前收拢，无错误。
func insertRetained(items, current []Task, retained map[string]Task) []Task {
	for i, t := range current {
		if fixed, ok := retained[t.ID]; ok {
			items = slices.Insert(items, min(i, len(items)), fixed)
		}
	}
	return items
}
