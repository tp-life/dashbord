// 从资料创建目标时，选择只在目标草案中暂存。确认后由资料修订持有当前关联，目标首版只保存请求摘要供幂等核对。
package domain

import (
	"errors"
	"reflect"
	"slices"
)

// MaterialAttachment 固定用户选择时的全部资料版本，Node 指向即将创建的独立步骤。编辑标题或顺序不改变归属。
type MaterialAttachment struct {
	Material string   `json:"material"`
	Heads    []string `json:"heads"`
	Node     string   `json:"node"`
}

// AttachmentKey 接收按选择顺序排列的资料引用，返回创建回执使用的稳定摘要，无引用时兼容旧目标。无外部错误。
func AttachmentKey(refs []MaterialAttachment) string {
	if len(refs) == 0 {
		return ""
	}
	fields := []string{"practice-material-goal-v1"}
	for _, ref := range refs {
		fields = append(fields, ref.Material, ref.Node, stableKey(ref.Heads...))
	}
	return stableKey(fields...)
}

// ValidateAttachments 接收用户选择及是否新建的标志，返回重复选择、缺失步骤或不允许关联的错误。编辑旧路线应通过资料页显式更改关联。
func (g Goal) ValidateAttachments(refs []MaterialAttachment, creating bool) error {
	if len(refs) == 0 {
		return nil
	}
	if !creating || len(refs) > len(g.Nodes) {
		return errors.New("只有创建新目标时可以按步骤同时关联资料")
	}
	nodes := map[string]bool{}
	for _, node := range g.Nodes {
		nodes[node.ID] = true
	}
	used := map[string][]string{}
	for _, ref := range refs {
		if !nodes[ref.Node] || used[ref.Material] != nil && !slices.Equal(used[ref.Material], ref.Heads) || len(ref.Material) != 36 || len(ref.Heads) == 0 || len(ref.Heads) > 1024 {
			return errors.New("资料版本不一致或步骤重复、缺失，请重新选择")
		}
		delete(nodes, ref.Node)
		used[ref.Material] = ref.Heads
	}
	return nil
}

// AttachMaterial 接收同一资料的多处步骤引用、当前资料历史、目标、操作号与时间，返回新增关联的修订或过期错误。
// 只追加当前步骤的弱引用，不因生成路线而改动书目、原始位置、个人停点或其他目标的归属。
func AttachMaterial(refs []MaterialAttachment, rows []MaterialRevision, target Projection, id string, at int64) (MaterialRevision, error) {
	var zero MaterialRevision
	if len(refs) == 0 {
		return zero, errors.New("缺少资料步骤关联")
	}
	ref := refs[0]
	states, err := MaterialHistory(rows)
	if err != nil {
		return zero, err
	}
	if len(states) != 1 || states[0].Material != ref.Material || states[0].Status != "active" || !slices.Equal(states[0].Heads, ref.Heads) {
		return zero, errors.New("资料已变化，请重新选择或解除草案中的资料关联后再确认")
	}
	value := states[0].Value
	// 同一份资料拆成多个章节时，每个步骤都需独立关联。全部引用只产生一条修订，不能让首步的提交使后续章节看起来过期。
	value.Links = slices.Clone(value.Links)
	for _, link := range refs {
		if link.Material != ref.Material || !slices.Equal(link.Heads, ref.Heads) {
			return zero, errors.New("请核对同一份资料的全部章节版本")
		}
		value.Links = append(value.Links, MaterialLink{Goal: target.ID, Node: link.Node})
	}
	return NextMaterial(rows, []Projection{target}, MaterialCommand{ID: id, Material: ref.Material, Parents: ref.Heads, Value: value}, at)
}

// IsBatchWithdrawal 接收目标撤销修订，返回是否仅将原目标移入回收站，无外部错误。
// 保留所有人工编辑、验收及记录引用。浏览器会将空集合转为空数组，比较时消除这种表示差异，不改动历史对象。
func (r Revision) IsBatchWithdrawal() bool {
	if !r.UndoBatch || r.Before == nil || r.Before.Status != "active" || r.After.Status != "trashed" || r.Resolves != "" || r.Sequence != 2 {
		return false
	}
	// normalized 接收目标副本，返回统一空集合后的路线。只复制需要修改的切片，避免污染调用者，无错误。
	normalized := func(g Goal) Goal {
		g.Status = "trashed"
		if len(g.Accepted) == 0 {
			g.Accepted = nil
		}
		g.Nodes = slices.Clone(g.Nodes)
		for i := range g.Nodes {
			if len(g.Nodes[i].Requires) == 0 {
				g.Nodes[i].Requires = nil
			}
		}
		return g
	}
	return reflect.DeepEqual(normalized(*r.Before), normalized(r.After))
}

// WithdrawMaterial 接收目标首版、对应资料回执号、该资料全部历史、新操作号与时间，返回反向修订或核对错误。
// 只有当回执仍是唯一当前版本，且相对父版本仅增加了本目标的步骤时，才允许整批撤销。缺失父项或后续编辑均不会被覆盖。
func WithdrawMaterial(first Revision, receipt string, rows []MaterialRevision, id string, at int64) (MaterialRevision, error) {
	var zero MaterialRevision
	changed := errors.New("资料已变化或尚未同步完整，请核对关联后单独处理")
	state, err := MaterialHistory(rows)
	if err != nil {
		return zero, err
	}
	if len(state) != 1 || state[0].Status != "active" || !slices.Equal(state[0].Heads, []string{receipt}) || len(state[0].History) < 2 {
		return zero, changed
	}
	history := state[0].History
	last := history[len(history)-1]
	if last.ID != receipt || last.Citation != nil {
		return zero, changed
	}
	before, err := MaterialHistory(history[:len(history)-1])
	if err != nil {
		return zero, err
	}
	if len(before) != 1 || before[0].Status != "active" || !slices.Equal(before[0].Heads, last.Parents) {
		return zero, changed
	}
	nodes := map[string]bool{}
	for _, n := range first.After.Nodes {
		nodes[n.ID] = true
	}
	// 仅移除批次新增的步骤。即使其他设备留下同号的悬空关联，也须原样保留。
	previous := map[MaterialLink]bool{}
	for _, l := range before[0].Value.Links {
		previous[l] = true
	}
	value := last.Value
	value.Links = nil
	for _, l := range last.Value.Links {
		if previous[l] {
			value.Links = append(value.Links, l)
			continue
		}
		if l.Goal != first.GoalID || !nodes[l.Node] {
			return zero, changed
		}
	}
	if len(value.Links) == len(last.Value.Links) || !SameMaterial(value, before[0].Value) {
		return zero, changed
	}
	return NextMaterial(rows, nil, MaterialCommand{Material: last.Material, ID: id, Parents: []string{receipt}, Value: value}, at)
}
