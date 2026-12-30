// 任务依赖是项目计划内部的有向弱引用。依赖判定只接受调用者可读的任务快照，不读取数据库或其他业务模块。
package board

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/projects/domain/relation"
)

// DependencyEdit 是本次编辑的完整目标。越过理由不作为可复用的许可，只有推进时才可能产生历史。
type DependencyEdit struct {
	IDs     []string `json:"task_ids"`
	Blocked bool     `json:"blocked"`
	Waiting bool     `json:"waiting"`
	Reason  string   `json:"override_reason,omitempty"`
}

// Constraints 保存独立的阻塞、等待开关和每个前置任务的版本。越过记录只追加，不会自动解除阻塞。
type Constraints struct {
	Requires relation.Links `json:"dependencies,omitempty"`
	Blocked  bool           `json:"blocked,omitempty"`
	Waiting  bool           `json:"waiting,omitempty"`
	History  Overrides      `json:"dependency_overrides,omitempty"`
}

// Gate 是当前读取范围内的推进依据。不可读、缺失与循环使用相同的未知状态，不披露不可见目标的信息。
type Gate struct {
	Unknown bool     `json:"unknown,omitempty"`
	Pending []string `json:"pending,omitempty"`
	Blocked bool     `json:"blocked,omitempty"`
	Waiting bool     `json:"waiting,omitempty"`
}

// Clear 无参数，返回是否没有未满足条件，无异常。历史人工越过记录不能授权下一次推进或自动排程。
func (g Gate) Clear() bool { return !g.Unknown && !g.Blocked && !g.Waiting && len(g.Pending) == 0 }

// Override 记录本次人工推进时的条件和目标语义。只保留稳定标识，不复制前置任务标题。
type Override struct {
	Gate
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	From   string    `json:"from,omitempty"`
	To     string    `json:"to"`
}

// Overrides 的键由写入方生成。两台设备离线各自推进时，正文冲突的决议不能覆盖另一端的记录。
type Overrides map[string]Override

// Merge 接收 other（另一端历史），返回按标识合并的独立副本。相同标识内容不同属于数据异常，拒绝静默覆盖。
func (history Overrides) Merge(other Overrides) (Overrides, error) {
	out := make(Overrides, len(history)+len(other))
	maps.Copy(out, history)
	for id, v := range other {
		if old, ok := out[id]; ok && (!old.At.Equal(v.At) || old.Reason != v.Reason || old.From != v.From || old.To != v.To || old.Blocked != v.Blocked || old.Waiting != v.Waiting || old.Unknown != v.Unknown || !slices.Equal(old.Pending, v.Pending)) {
			return nil, errors.New("任务越过记录存在标识冲突")
		}
		out[id] = v
	}
	return out, nil
}

// Validate 接收 self（当前任务 ID），返回无效版本、自依赖、伪造或不完整的历史错误。跨任务成环由可见图另行判断。
func (c Constraints) Validate(self string) error {
	if err := c.Requires.Validate(); err != nil {
		return err
	}
	if c.Requires[self]%2 == 1 {
		return errors.New("任务不能依赖自身")
	}
	for id, v := range c.History {
		if !validColumnID(id) || v.At.IsZero() || v.Unknown || v.Clear() || strings.TrimSpace(v.Reason) == "" || utf8.RuneCountInString(v.Reason) > 500 ||
			(Column{Semantic: v.To}).Status() == "" || v.From != "" && (Column{Semantic: v.From}).Status() == "" {
			return errors.New("任务越过记录无效")
		}
		for i, target := range v.Pending {
			if target == "" || len(target) > 256 || target == self || i > 0 && target <= v.Pending[i-1] {
				return errors.New("任务越过记录中的前置标识无效")
			}
		}
	}
	return nil
}

// Edit 接收 input（可省略的完整编辑命令），返回更新后的约束与格式错误。旧表单不能清空关联或提供伪造的历史。
func (c Constraints) Edit(input *DependencyEdit) (Constraints, error) {
	if input == nil {
		return c, nil
	}
	next, _, err := c.Requires.Select(input.IDs)
	if err != nil {
		return c, err
	}
	c.Requires, c.Blocked, c.Waiting = next, input.Blocked, input.Waiting
	return c, nil
}

// Same 接收 other（另一份规范化约束），返回用户选择是否相同。忽略已解除的历史项和只读审计信息，无异常。
func (c Constraints) Same(other Constraints) bool {
	if c.Blocked != other.Blocked || c.Waiting != other.Waiting {
		return false
	}
	return c.Requires.SameSelection(other.Requires)
}

// Node 只投影判定需要的完成状态和关联。图中的键是全局稳定任务标识，与项目内显示编号无关。
type Node struct {
	Done     bool
	Requires relation.Links
}

// Graph 的缺失节点一律视为未知。调用者只提供有权读取的范围，不在此处推测缺失原因。
type Graph map[string]Node

// Unknown 无参数，返回受缺失或循环影响的全部节点集合，无异常。
func (graph Graph) Unknown() map[string]bool {
	return graph.UnusablePrerequisites("")
}

// UnusablePrerequisites 接收 self（string，编辑中的任务标识，新建和普通核对时为空），返回不能作为前置的可见节点集合，无错误。
// 自前置任务向后逐层移除已证明可判定的节点。剩余节点要么依赖不可见任务，要么位于环上或依赖环。
// 每条有效边只处理一次，避免长链递归和多个后继反复查询同一祖先。
func (graph Graph) UnusablePrerequisites(self string) map[string]bool {
	unresolved := make(map[string]bool, len(graph))
	counts := map[string]int{}
	followers := map[string][]string{}
	var ready []string
	for id, node := range graph {
		unresolved[id] = true
		// 任何能沿前置链回到当前任务的候选，一旦选中就会闭环。将当前任务留在未决集合，
		// 让所有依赖它的后继保持未决，无需逐个试加边，也不受当前任务尚未保存的出边影响。
		if self != "" && id == self {
			continue
		}
		for target, revision := range node.Requires {
			if revision%2 == 0 {
				continue
			}
			counts[id]++
			followers[target] = append(followers[target], id)
		}
		if counts[id] == 0 {
			ready = append(ready, id)
		}
	}
	for i := 0; i < len(ready); i++ {
		id := ready[i]
		delete(unresolved, id)
		for _, next := range followers[id] {
			counts[next]--
			if counts[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	return unresolved
}

// Evaluate 接收 c（任务约束）与 unknown（当前图无法判定的节点），返回确定顺序的直接阻塞清单，无异常。
// 已完成的前置通常不阻塞，但其前置链存在环或不可见引用时仍需保守处理。
func (graph Graph) Evaluate(c Constraints, unknown map[string]bool) Gate {
	result := Gate{Blocked: c.Blocked, Waiting: c.Waiting}
	for id, revision := range c.Requires {
		if revision%2 == 0 {
			continue
		}
		target, ok := graph[id]
		if !ok || unknown[id] {
			result.Unknown = true
			continue
		}
		if !target.Done {
			result.Pending = append(result.Pending, id)
		}
	}
	slices.Sort(result.Pending)
	return result
}

// ErrBlocked 提示调用方转到任务详情核对前置条件，不能自动重发。
var ErrBlocked = errors.New("任务受阻，请先处理前置事项或填写本次越过原因")

// ErrUnresolved 用于不可见或成环的依赖，任何理由都不能代替对关系的有效性校验。
var ErrUnresolved = errors.New("前置任务不可用或依赖成环，请核对任务关系")

// CheckAdded 接收 previous、next（变更前后的约束）与 unknown（已替换当前任务出边后的不可判定集合）。
// 返回新边不可用或成环错误。历史悬空边允许保留和解除，避免任务陷入无法编辑的状态。
func (graph Graph) CheckAdded(previous, next Constraints, unknown map[string]bool) error {
	for id, revision := range next.Requires {
		if revision%2 == 0 || previous.Requires[id]%2 == 1 {
			continue
		}
		if _, ok := graph[id]; !ok || unknown[id] {
			return ErrUnresolved
		}
	}
	return nil
}

// Advances 接收 from、to（原列与目标列）和 old、next（兼容状态），返回是否正在推进工作，无异常。
// 重开、后退和原列排序不需要越过。新建普通待办不算推进，在进行中或完成列直接创建需要复核。
func Advances(from, to Column, old, next string) bool {
	if old == "done" {
		return false
	}
	if next == "done" || old != "doing" && next == "doing" {
		return true
	}
	if old == "" || from.ID == to.ID {
		return false
	}
	rank := map[string]int{"backlog": 0, "ready": 1, "doing": 2, "verify": 3, "done": 4}
	return rank[to.Semantic] > rank[from.Semantic]
}

// Advance 接收 gate（事务内判定）、reason（用户原因）、from、to（原列、目标列）、id（新记录标识）和 at（提交时刻）。
// 返回已追加记录的约束或拒绝原因。未阻塞时不保存多余说明；未知状态不能绕过。写入使用独立历史副本。
func (c Constraints) Advance(gate Gate, reason string, from, to Column, id string, at time.Time) (Constraints, error) {
	if gate.Unknown {
		return c, ErrUnresolved
	}
	if gate.Clear() {
		return c, nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 {
		return c, ErrBlocked
	}
	entry := Override{Gate: gate, At: at.UTC(), From: from.Semantic, To: to.Semantic, Reason: reason}
	history, err := c.History.Merge(Overrides{id: entry})
	if err != nil {
		return c, err
	}
	c.History = history
	return c, nil
}
