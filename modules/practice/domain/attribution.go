// 算法评估和专项训练共用同一套归因规则。更正只改变分类，不额外创建失败、复测或成绩。
// 归因历史随原有 attempt 和 drill_cause 实体同步及备份，分类索引和并发分支列表在读取时重建。
package domain

import (
	"errors"
	"slices"
)

// causeKinds 是可确认的八类错因。用户选择顺序确定主因，同组内次因不能出现两次。
var causeKinds = []string{"概念", "遗忘", "思路", "边界", "实现", "性能", "粗心", "表达"}

// Attribution 包含当前所有尚未被取代的修订和相应分类的并集。并发分支全部呈现，只有用户再次确认才会收拢。
type Attribution struct {
	Heads []string `json:"heads"`
	Kinds []string `json:"kinds"`
}

// validKinds 接收主因 kind 与次因列表 more，返回分类是否合法，无异常。空主因只能表达清空全部归因。
func validKinds(kind string, more []string) bool {
	if kind == "" {
		return len(more) == 0
	}
	if len(more) >= len(causeKinds) || !slices.Contains(causeKinds, kind) {
		return false
	}
	for i, k := range more {
		if k == kind || !slices.Contains(causeKinds, k) || slices.Contains(more[:i], k) {
			return false
		}
	}
	return true
}

// validParents 接收当前操作号 id 与引用列表 parents，返回是否无重复、无自引用且格式有效。跨事件归属由重放核对。
func validParents(id string, parents []string) bool {
	seen := map[string]bool{}
	for _, parent := range parents {
		if len(parent) != 36 || parent == id || seen[parent] {
			return false
		}
		seen[parent] = true
	}
	return true
}

// primary 无参数，返回兼容单选展示的首个分类，空集合代表待分析，无错误。
func (a Attribution) primary() string {
	if len(a.Kinds) == 0 {
		return ""
	}
	return a.Kinds[0]
}

// projectCauses 接收按逻辑顺序排列的修订 rows，返回当前版本集合与有序分类，无存储调用。
// 先记录被后续修订明确替换的父项，再逆序遍历剩余分支。并发清空和新增都保留在历史里，不能用到达顺序覆盖。
func projectCauses(rows []Cause) Attribution {
	out := Attribution{Heads: []string{}, Kinds: []string{}}
	replaced := map[string]bool{}
	legacyBefore := 0
	for _, row := range rows {
		for _, p := range row.Parents {
			replaced[p] = true
		}
		// 旧算法作答只有序号。旧端保存第 N 次修订时取代了它看到的低序号记录，同序离线修订仍须保留。
		if len(row.Parents) == 0 && row.Seq > 1 {
			legacyBefore = max(legacyBefore, row.Seq)
		}
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if replaced[row.ID] || row.Seq < legacyBefore {
			continue
		}
		out.Heads = append(out.Heads, row.ID)
		for _, kind := range append([]string{row.Kind}, row.More...) {
			if kind != "" && !slices.Contains(out.Kinds, kind) {
				out.Kinds = append(out.Kinds, kind)
			}
		}
	}
	return out
}

// CurrentCauses 无参数，返回算法作答当前可见分类和全部版本。旧作答没有评估，按无归因处理，无错误。
func (a *Assessment) CurrentCauses() Attribution {
	if a == nil {
		return projectCauses(nil)
	}
	return projectCauses(a.Causes)
}

// sameCause 接收两份不可变修订，返回字段和引用是否完全一致。重复同步只折叠相同内容，编号相同但内容不同交给校验拒绝。
func sameCause(a, b Cause) bool {
	return a.ID == b.ID && a.Seq == b.Seq && a.Kind == b.Kind && slices.Equal(a.More, b.More) && slices.Equal(a.Parents, b.Parents)
}

// ReviseCauses 接收唯一操作号 id、主因 kind、次因 more 和页面看到的版本 heads，返回新评估或格式、陈旧版本错误。
// nil 版本只供原单选接口兼容，显式空数组要求从未归因。幂等重试优先匹配已提交事件，不能借重试覆盖后来的更正。
func (a *Assessment) ReviseCauses(id, kind string, more, heads []string) (*Assessment, error) {
	var v Assessment
	if a != nil {
		v = *a
	}
	seq := 1
	for _, c := range v.Causes {
		if c.ID == id {
			if c.Kind != kind || !slices.Equal(c.More, more) || heads != nil && !slices.Equal(c.Parents, heads) {
				return nil, errors.New("操作号已用于其他归因")
			}
			return a, nil
		}
		seq = c.Seq + 1
	}
	current := a.CurrentCauses()
	if heads != nil && !slices.Equal(current.Heads, heads) || heads == nil && (len(current.Heads) > 1 || len(current.Kinds) > 1 || len(more) > 0) {
		return nil, errors.New("错因已更新，请刷新并核对所有分类")
	}
	v.Causes = append(slices.Clone(v.Causes), Cause{ID: id, Seq: seq, Kind: kind, More: slices.Clone(more), Parents: current.Heads})
	return &v, v.Validate()
}

// causeGroups 无参数，返回作答所属的全部专项索引。兼容旧单分类投影，未分类作答保留在空分类下，不丢弃失败。
func (s *Submission) causeGroups() []string {
	if len(s.Attribution.Kinds) == 0 {
		return []string{s.Cause}
	}
	return s.Attribution.Kinds
}

// causeVersions 无参数，返回本次归因的全部末端版本。首答尚无归因时绑定到作答本身，无错误。
func (s *Submission) causeVersions() []string {
	if len(s.Attribution.Heads) > 0 {
		return s.Attribution.Heads
	}
	return []string{s.CauseHead}
}
