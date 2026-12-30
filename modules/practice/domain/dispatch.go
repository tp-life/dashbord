// 计划调度授权属于单个规划日。切换日期、恢复旧版和合并离线分支都不能隐式扩大权限。
package domain

import (
	"cmp"
	"errors"
	"slices"
)

// Allocation 定义一个目标的优先级、相对权重和自动调整授权。零权重禁止新增推荐，不改变目标本身。
type Allocation struct {
	Priority int  `json:"priority"`
	Weight   int  `json:"weight"`
	Auto     bool `json:"auto"`
}

// Dispatch 为用户确认的当日规则。自动模式也只能处理用户单独选中的目标，任何模式都不能授权日历写入。
type Dispatch struct {
	Mode  string                `json:"mode"`
	Goals map[string]Allocation `json:"goals,omitempty"`
}

// Validate 无参数，返回不支持的权限、比例或缺失授权错误。旧计划省略整个字段，按半自动处理。
func (d Dispatch) Validate() error {
	if !slices.Contains([]string{"manual", "assist", "auto"}, d.Mode) || len(d.Goals) > 500 {
		return errors.New("请选择有效的调度方式")
	}
	allowed := false
	for id, q := range d.Goals {
		if id == "" || len(id) > 128 || q.Priority < 0 || q.Priority > 2 || q.Weight < 0 || q.Weight > 1440 {
			return errors.New("请检查目标优先级及分配权重")
		}
		if q.Auto && q.Weight > 0 {
			allowed = true
		}
	}
	if d.Mode == "auto" && !allowed {
		return errors.New("全自动模式至少要授权一个正权重目标")
	}
	return nil
}

// Rules 无参数，返回当前规划日的调度规则。缺失配置使用半自动；并发分支在用户重新核对之前不会触发自动写入。
func (a Agenda) Rules() Dispatch {
	if a.Plan != nil && a.Plan.Dispatch != nil {
		return *a.Plan.Dispatch
	}
	return Dispatch{Mode: "assist"}
}

// allocation 接收当前目标投影，返回当天生效的配额。未覆盖的目标以原每日分钟数作为相对权重，不自动获取授权。
func (d Dispatch) allocation(g Projection) Allocation {
	if q, ok := d.Goals[g.ID]; ok {
		return q
	}
	return Allocation{Weight: g.Goal.Minutes, Priority: 1}
}

// afterOrder 接收活动目标和当日授权，返回已确认列表的重新排序。手填、锁定、已开始任务保持原下标，任何来源变化都不能增删任务。
func (a Agenda) afterOrder(goals []Projection, d Dispatch) []Task {
	tasks := slices.Clone(a.Plan.Items)
	index := map[string]Projection{}
	for _, g := range goals {
		index[g.ID] = g
	}
	var slots []int
	var movable []Task
	allocated := map[string]int{}
	for i, t := range tasks {
		if t.Locked || a.Started[t.ID] || t.Kind == "manual" {
			allocated[t.Goal] += t.Minutes
			continue
		}
		slots = append(slots, i)
		movable = append(movable, t)
	}
	// rank 接收任务，依次优先复习、路线与普通练习，暂停或失效的目标留在末尾由用户核对。
	rank := func(t Task) int {
		if t.Kind == "review" || t.Kind == "cards" {
			return 0
		}
		if t.Goal == "" {
			return 2
		}
		if g := index[t.Goal]; g.Goal.Status != "active" || d.allocation(g).Weight == 0 {
			return 3
		}
		return 1
	}
	// less 接收两个候选，返回优先级比较。每次分配后更新份额，相同条件沿用用户手动确认的先后次序。
	less := func(l, r Task) int {
		if n := cmp.Compare(rank(l), rank(r)); n != 0 {
			return n
		}
		if rank(l) != 1 {
			return 0
		}
		lg, rg := index[l.Goal], index[r.Goal]
		lq, rq := d.allocation(lg), d.allocation(rg)
		return cmp.Or(cmp.Compare(rq.Priority, lq.Priority), cmp.Compare(cmp.Or(lg.Goal.Deadline, "9999-12-31"), cmp.Or(rg.Goal.Deadline, "9999-12-31")), cmp.Compare(allocated[l.Goal]*rq.Weight, allocated[r.Goal]*lq.Weight))
	}
	for _, slot := range slots {
		t := slices.MinFunc(movable, less)
		tasks[slot] = t
		allocated[t.Goal] += t.Minutes
		i := slices.Index(movable, t)
		movable = slices.Delete(movable, i, i+1)
	}
	return tasks
}

// AfterCompletion 接收当前目标，返回完成任务后允许自动写入的修订；没有变化、超支、未授权或存在待确认冲突时返回空。
// 调度仅使用学习事实和已确认路线，不读取每日题缓存、AI 输出或日历。授权范围外的内容保持原样。
func (a Agenda) AfterCompletion(goals []Projection) *Plan {
	d := a.Rules()
	if a.Plan == nil || a.Merged || d.Mode == "manual" || d.Validate() != nil {
		return nil
	}
	p := *a.Plan
	p.Parent = a.Version
	p.AllowOver = false
	p.Reason = "完成任务后，优先安排复习和临近截止的步骤"
	p.Items = a.afterOrder(goals, d)
	if d.Mode == "auto" {
		// 仅释放已授权的可变位置。用临时锁预留其余任务，不向正式计划写入临时标记。
		reserved := map[string]Task{}
		frozen := *a.Plan
		frozen.Items = nil
		var eligible []Projection
		eligibleIDs := map[string]bool{}
		for _, g := range goals {
			if q := d.allocation(g); q.Auto && q.Weight > 0 && g.Goal.Status == "active" && len(g.Conflicts) == 0 {
				eligible = append(eligible, g)
				eligibleIDs[g.ID] = true
			}
		}
		if len(eligible) == 0 {
			return nil
		}
		for _, t := range a.Plan.Items {
			// 暂停、归档或尚未同步到本机的目标即使曾获授权，也不能在补充其他目标时丢失已采纳任务。
			if eligibleIDs[t.Goal] && (t.Kind == "route" || t.Kind == "recall") && !t.Locked && !a.Started[t.ID] {
				continue
			}
			reserved[t.ID] = t
			t.Locked = true
			frozen.Items = append(frozen.Items, t)
		}
		base := a
		base.Plan = &frozen
		suggestion := base.Suggest(p.Budget, eligible, nil)
		pending := suggestion.Plan.Items[len(frozen.Items):]
		p.Items = []Task{}
		for _, t := range a.Plan.Items {
			if fixed, ok := reserved[t.ID]; ok {
				p.Items = append(p.Items, fixed)
			} else if len(pending) > 0 {
				p.Items = append(p.Items, pending[0])
				pending = pending[1:]
			}
		}
		p.Items = append(p.Items, pending...)
		p.Reason = "完成任务后，在已授权目标和今日预算内更新路线"
	}
	if slices.Equal(a.Plan.Items, p.Items) || a.Confirm(p) != nil || a.CheckRoutes(p.Items, goals) != nil {
		return nil
	}
	return &p
}
