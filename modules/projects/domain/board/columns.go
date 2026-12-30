// 看板列属于项目，任务只持有稳定列标识及重开依据。旧状态仍用于统计、提醒及旧端读写。
package board

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Column 的顺序由所在切片决定。更名和换位不能改变身份或语义。
type Column struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Semantic string `json:"semantic"`
}

// Layout 的零值表示历史三列。只在显示及选择目标时展开，避免读取旧项目产生同步变更。
type Layout []Column

// Columns 无参数，返回只读的实际列顺序，无异常。历史任务仍能由原三种状态直接定位。
func (l Layout) Columns() Layout {
	if l == nil {
		return Layout{{"todo", "待办", "backlog"}, {"doing", "进行中", "doing"}, {"done", "完成", "done"}}
	}
	return l
}

// Status 无参数，返回兼容的任务状态。未知语义返回空串，由配置校验明确拒绝。
func (c Column) Status() string {
	switch c.Semantic {
	case "backlog", "ready":
		return "todo"
	case "doing", "verify":
		return "doing"
	case "done":
		return "done"
	}
	return ""
}

// Find 接收 id（稳定列标识），返回匹配的定义。未到达或已经删除的列返回零值，不修改原引用。
func (l Layout) Find(id string) Column {
	for _, c := range l.Columns() {
		if c.ID == id {
			return c
		}
	}
	return Column{}
}

// validColumnID 接收 id（持久标识），返回是否可用于定位，无异常。标识只允许简单字符，展示名另行保存。
func validColumnID(id string) bool {
	if len(id) == 0 || len(id) > 100 {
		return false
	}
	for _, v := range id {
		if !(v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v >= '0' && v <= '9' || v == '-' || v == '_') {
			return false
		}
	}
	return true
}

// Validate 无参数，返回列标识、名称、语义或兼容性错误。未完成的两种旧状态允许共用一个工作列，完成列必须独立。
func (l Layout) Validate() error {
	ids, names, statuses := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range l.Columns() {
		if !validColumnID(c.ID) || ids[c.ID] || c.Status() == "" {
			return errors.New("看板列标识重复或语义无效")
		}
		name := strings.TrimSpace(c.Name)
		if name == "" || name != c.Name || names[name] || utf8.RuneCountInString(name) > 40 {
			return errors.New("列名需唯一且为 1 到 40 个字符")
		}
		ids[c.ID], names[name], statuses[c.Status()] = true, true, true
	}
	if (!statuses["todo"] && !statuses["doing"]) || !statuses["done"] {
		return errors.New("至少保留一个工作列和一个完成列")
	}
	return nil
}

// Resolve 接收 id（可缺省的列标识）、status（兼容状态），返回可见列，无异常。
// 先尝试原标识，再按默认语义、最后按同状态第一列回退，避免换位或异步到达改变任务的完成状态。
func (l Layout) Resolve(id, status string) Column {
	if c := l.Find(id); c.ID != "" && (c.Status() == "done") == (status == "done") {
		return c
	}
	// 旧端仍可能写入已合并的状态。没有专用列时只借用另一个工作列展示，保留实际工作流状态。
	var first, work Column
	for _, c := range l.Columns() {
		if work.ID == "" && c.Status() != "done" {
			work = c
		}
		if c.Status() != status {
			continue
		}
		if c.Semantic == "backlog" || c.Semantic == "doing" || c.Semantic == "done" {
			return c
		}
		if first.ID == "" {
			first = c
		}
	}
	if first.ID == "" && status != "done" {
		return work
	}
	return first
}

// Location 随任务工作流整体同步。最后一个未完成列只在进入完成时记录，不能从完成时间反推。
type Location struct {
	ColumnID       string `json:"column_id,omitempty"`
	ReturnID       string `json:"return_column_id,omitempty"`
	ReturnSemantic string `json:"return_semantic,omitempty"`
}

// Validate 无参数，返回无法解析的列或重开依据错误。允许有效标识先于列配置到达，不能因此丢弃任务。
func (p Location) Validate() error {
	if p.ColumnID != "" && !validColumnID(p.ColumnID) {
		return errors.New("任务列标识无效")
	}
	if p.ReturnID == "" && p.ReturnSemantic == "" {
		return nil
	}
	c := Column{Semantic: p.ReturnSemantic}
	if !validColumnID(p.ReturnID) || c.Status() == "" || c.Status() == "done" {
		return errors.New("任务重开依据无效")
	}
	return nil
}

// Reopen 接收 p（上次完成记录），返回原工作列、同语义替代列或默认待办列，无异常。
func (l Layout) Reopen(p Location) Column {
	if c := l.Find(p.ReturnID); c.ID != "" && c.Semantic == p.ReturnSemantic && c.Status() != "done" {
		return c
	}
	for _, c := range l.Columns() {
		if c.Semantic == p.ReturnSemantic && c.Status() != "done" {
			return c
		}
	}
	return l.Resolve("", "todo")
}

// Move 接收 p（当前定位）、from、to（原状态与目标状态）、target（可选目标列），返回更新后的定位或过期目标错误。
// 旧端只改标题时保持原引用。显式移动优先于重开依据，完成列之间重排不能重置原工作列。
func (l Layout) Move(p Location, from, to, target string) (Location, error) {
	if target == "" && from == to {
		return p, nil
	}
	dest := l.Resolve(target, to)
	if dest.ID == "" || target != "" && dest.ID != target {
		return p, errors.New("目标列已变更，请刷新看板")
	}
	if from == "done" && to != "done" && target == "" {
		if back := l.Reopen(p); back.Status() == to {
			dest = back
		}
	}
	if from != "" && from != "done" && to == "done" {
		previous := l.Resolve(p.ColumnID, from)
		p.ReturnID, p.ReturnSemantic = previous.ID, previous.Semantic
	}
	if to != "done" {
		p.ReturnID, p.ReturnSemantic = "", ""
	}
	p.ColumnID = dest.ID
	return p, p.Validate()
}

// Replacement 接收 next（目标列配置）、mapping（被移除列到保留列的映射），返回结构或映射错误。
// 配置操作不具备代替用户完成或重开任务的授权，更换工作列只变更展示位置。
func (l Layout) Replacement(next Layout, mapping map[string]string) error {
	if next == nil {
		return errors.New("缺少目标看板")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	for _, old := range l.Columns() {
		if cur := next.Find(old.ID); cur.ID != "" {
			if cur.Semantic != old.Semantic {
				return errors.New("已有列的语义不可变更")
			}
			continue
		}
		if dest := next.Find(mapping[old.ID]); dest.ID == "" || (dest.Status() == "done") != (old.Status() == "done") {
			return errors.New("删除列时请将工作项移到工作列，完成项移到完成列")
		}
	}
	for id := range mapping {
		if l.Find(id).ID == "" || next.Find(id).ID != "" {
			return errors.New("移除列已变化，请重新预览")
		}
	}
	return nil
}
