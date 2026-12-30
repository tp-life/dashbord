// 日内推荐只消费学习模块自己的目标投影、复习候选和已采纳计划。不依赖日程、网络或模型。
package domain

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// Proposal 将可立即执行的任务与暂缓理由分开。只有用户采纳后才写入计划修订。
type Proposal struct {
	Plan     Plan           `json:"plan"`
	Deferred []DeferredTask `json:"deferred"`
	Cost     int            `json:"cost"`
}

// DeferredTask 区分预算可以手动放宽的任务与尚未满足前置条件的任务，前端不解析提示文案。
type DeferredTask struct {
	Task
	CanAdd bool `json:"can_add"`
}

// option 仅供本次排序使用。较小的优先级先选，长期目标按预计投入比例竞争同一优先级的空位。
type option struct {
	task                    Task
	precedence              int
	priority, weight, order int
	deadline                string
}

// availablePrerequisites 接收目标投影，返回已完成或明确免排的步骤集合，供推荐与采纳共用。
// 新建集合避免污染 FinishedNodes。恢复某一步骤后所有未确认安排立即重新检查依赖，已锁定的原任务保留。
func (a Agenda) availablePrerequisites(goals []Projection) map[[2]string]bool {
	available := map[[2]string]bool{}
	for k, v := range a.FinishedNodes {
		available[k] = v
	}
	for _, g := range goals {
		for _, n := range g.Goal.Nodes {
			if n.SkipReason != "" {
				available[[2]string{g.ID, n.ID}] = true
			}
		}
	}
	return available
}

// Suggest 接收分钟预算、已按目标分组的投影和题卡候选，返回可采纳方案。零表示不限时，不修改当前安排或复习到期日。
func (a Agenda) Suggest(budget int, goals []Projection, practice []Task) Proposal {
	available := a.availablePrerequisites(goals)
	rules := a.Rules()
	result := Proposal{Plan: Plan{Dispatch: &rules, Parent: a.Version, Budget: budget, Items: []Task{}, Reason: "按可用时间重新安排"}, Deferred: []DeferredTask{}}
	selected := map[string]bool{}
	allocated := map[string]int{}
	// 固定任务先占用时间。未锁定的手填项没有自动候选来源，保留到用户明确移除。
	if a.Plan != nil {
		for _, t := range a.Plan.Items {
			if t.Locked || a.Started[t.ID] || t.Kind == "manual" {
				selected[t.ID] = true
				result.Plan.Items = append(result.Plan.Items, t)
				allocated[t.Goal] += t.Minutes
			}
		}
	}
	cost := a.Cost(result.Plan.Items)
	var choices []option
	for i, t := range practice {
		t.ID = t.TaskID(a.Day)
		rank := 4
		if t.Kind == "review" || t.Kind == "cards" {
			rank = 0
		}
		choices = append(choices, option{task: t, priority: rank, order: i, weight: 1})
	}
	// 昨日尚未结束的路线会话经续学入口继续，避免从同一节点再生成一份独立任务。
	continuing := map[[2]string]bool{}
	for _, s := range a.Sessions {
		if s.Day != a.Day && !s.Done && s.Task.Kind == "route" {
			continuing[[2]string{s.Task.Goal, s.Task.Ref}] = true
		}
	}
	date, _ := time.Parse(time.DateOnly, a.Day.Date)
	urgent := date.AddDate(0, 0, 3).Format(time.DateOnly)
	for _, g := range goals {
		if g.ID == "" || g.Goal.Status != "active" {
			continue
		}
		quota := rules.allocation(g)
		for i, node := range g.Goal.OrderedNodes() {
			if available[[2]string{g.ID, node.ID}] || continuing[[2]string{g.ID, node.ID}] {
				continue
			}
			task := Task{Kind: "route", Ref: node.ID, Goal: g.ID, Title: node.Title, Source: node.Source, Minutes: node.Minutes, Reason: g.Goal.Title + " · 下一步"}
			task.ID = task.TaskID(a.Day)
			// 分支还未核对时，不能把其中一版的新任务默认为用户选择；原已锁定或已开始的任务保留在上方固定区。
			if len(g.Conflicts) > 0 {
				if !selected[task.ID] {
					task.Reason = g.Goal.Title + " · 请先核对目标的并发修订"
					result.Deferred = append(result.Deferred, DeferredTask{Task: task})
				}
				continue
			}
			if quota.Weight == 0 {
				task.Reason = g.Goal.Title + " · 今日分配权重为零"
				result.Deferred = append(result.Deferred, DeferredTask{Task: task})
				continue
			}
			blocked := false
			for _, id := range node.Requires {
				if !available[[2]string{g.ID, id}] {
					blocked = true
					break
				}
			}
			if blocked {
				task.Reason = g.Goal.Title + " · 先完成前置步骤"
				result.Deferred = append(result.Deferred, DeferredTask{Task: task})
				continue
			}
			rank, deadline := 2, g.Goal.Deadline
			if deadline == "" {
				deadline = "9999-12-31"
			} else if deadline <= urgent {
				rank = 1
				task.Reason = g.Goal.Title + " · 截止 " + deadline
			}
			choices = append(choices, option{task, quota.Priority, rank, quota.Weight, i, deadline})
			// 回忆和路线步骤使用不同身份，短时回忆不会解锁尚未实际完成的前置步骤。
			if task.Minutes > 5 {
				task.Kind = "recall"
				task.ID = task.TaskID(a.Day)
				task.Minutes = 5
				task.Title = "闭卷回忆 · " + node.Title
				task.Reason = g.Goal.Title + " · 写下已知内容和一个疑问"
				choices = append(choices, option{task, quota.Priority, 3, quota.Weight, i, deadline})
			}
		}
	}
	// 每选入一项后再比较预计份额，避免一次排序让第一个目标独占空位。交叉相乘免除浮点舍入差异。
	less := func(l, r option) int {
		if n := cmp.Compare(l.priority, r.priority); n != 0 {
			return n
		}
		lg, rg := l.task.Goal, r.task.Goal
		return cmp.Or(cmp.Compare(r.precedence, l.precedence), cmp.Compare(allocated[lg]*r.weight, allocated[rg]*l.weight), cmp.Compare(l.deadline, r.deadline), cmp.Compare(a.Allocated[lg], a.Allocated[rg]), cmp.Compare(l.order, r.order), cmp.Compare(l.task.ID, r.task.ID))
	}
	// 先去除已选或放不下的任务。最多重算 128 次，避免大量历史节点在预算耗尽后继续两两比较。
	for len(choices) > 0 {
		viable := choices[:0]
		for _, candidate := range choices {
			t := candidate.task
			if selected[t.ID] {
				continue
			}
			if t.Kind == "recall" {
				node := t
				node.Kind = "route"
				if selected[node.TaskID(a.Day)] {
					continue
				}
			}
			if budget > 0 && cost+t.Minutes > budget || len(result.Plan.Items) >= 128 {
				t.Reason += " · 本轮剩余时间或名额不足"
				result.Deferred = append(result.Deferred, DeferredTask{Task: t, CanAdd: len(result.Plan.Items) < 128})
				continue
			}
			viable = append(viable, candidate)
		}
		if len(viable) == 0 {
			break
		}
		choices = viable
		t := slices.MinFunc(choices, less).task
		selected[t.ID] = true
		allocated[t.Goal] += t.Minutes
		cost += t.Minutes
		result.Plan.Items = append(result.Plan.Items, t)
	}
	result.Cost = cost
	return result
}

// CheckRoutes 接收将要采纳的任务和提交时的目标投影，返回失效引用或依赖错误。原有任务保留历史来源，不能借撤销新增失效节点。
func (a Agenda) CheckRoutes(tasks []Task, goals []Projection) error {
	check := a.routeValidator(goals)
	for _, t := range tasks {
		if err := check(t); err != nil {
			return err
		}
	}
	return nil
}

// routeValidator 接收同一次查询的目标集合，返回逐项校验函数。整单采纳和撤销预览共用索引，避免每核对一个历史步骤就扫描整库路线。
// 已存在的任务继续允许原样保留。新引用必须指向当前有效且无分支冲突的路线。
func (a Agenda) routeValidator(goals []Projection) func(Task) error {
	available := a.availablePrerequisites(goals)
	existing := map[string]Task{}
	if a.Plan != nil {
		for _, t := range a.Plan.Items {
			existing[t.ID] = t
		}
	}
	active := map[[2]string]Node{}
	for _, g := range goals {
		if g.Goal.Status != "active" || len(g.Conflicts) > 0 {
			continue
		}
		for _, n := range g.Goal.Nodes {
			active[[2]string{g.ID, n.ID}] = n
		}
	}
	// 输入任务快照 t，仅返回该任务的失效原因。预览可逐项说明，正式采纳仍须整单通过。
	return func(t Task) error {
		if t.Kind != "route" && t.Kind != "recall" {
			return nil
		}
		prev := existing[t.ID]
		prev.Locked = t.Locked
		if prev == t {
			return nil
		}
		key := [2]string{t.Goal, t.Ref}
		n, ok := active[key]
		if !ok || available[key] || n.Source != t.Source {
			return errors.New("路线或资料已更新，请重新生成今日建议")
		}
		if t.Kind == "route" && (t.Title != n.Title || t.Minutes != n.Minutes) || t.Kind == "recall" && (t.Title != "闭卷回忆 · "+n.Title || t.Minutes != 5) {
			return errors.New("步骤已更新，请重新核对任务")
		}
		for _, id := range n.Requires {
			if !available[[2]string{t.Goal, id}] {
				return errors.New("请先完成路线前置步骤")
			}
		}
		return nil
	}
}

// InitialBudget 接收所有目标的有效投影，返回尚无历史计划时建议的分钟数。用户明确设定的预算优先于此默认值。
// 只有一个进行中目标时直接采用该目标投入，多个目标的时间可能重合，不能盲目相加扩大当天预算。
func InitialBudget(goals []Projection) int {
	const fallback = 45
	minutes := 0
	for _, g := range goals {
		if g.ID == "" || g.Goal.Status != "active" {
			continue
		}
		if minutes != 0 || len(g.Conflicts) > 0 || g.Goal.Minutes < 1 || g.Goal.Minutes > 1440 {
			return fallback
		}
		minutes = g.Goal.Minutes
	}
	if minutes == 0 {
		return fallback
	}
	return minutes
}

// ProblemTasks 无参数，返回已采纳的算法题与复习题快照，保持用户排序，无外部读取或错误。
// 工作台和今日页只消费题号与当时标题，笔记、手填任务、目标资料和来源说明不能进入推荐列表。
// 同一题可能在两台设备分别被安排为新题和复习，按稳定题号只展示第一次出现的位置。
func (p Plan) ProblemTasks() []Task {
	// 已采纳但只有卡片或路线时必须返回空切片。空指针专用于当天从未采纳计划。
	out := []Task{}
	seen := map[string]bool{}
	for _, t := range p.Items {
		if (t.Kind != "problem" && t.Kind != "review") || t.Ref == "" || seen[t.Ref] {
			continue
		}
		seen[t.Ref] = true
		out = append(out, Task{Kind: t.Kind, Ref: t.Ref, Title: t.Title})
	}
	return out
}
