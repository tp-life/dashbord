// 资料版本回放按修订链而非设备时间合并。标签与关联逐项保留，来源版本、个人停点和删除冲突由用户裁决。
package domain

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strings"
)

// mergeMaterialSet 接收公共基线、累积结果和一条分支的有序集合以及比较函数，返回按元素应用增删的结果，无外部错误。
// 未改动的分支不能恢复另一端明确取消的关联。并发新增的独立步骤都要保留。
func mergeMaterialSet[T comparable](base, current, branch []T, compare func(T, T) int) []T {
	set := map[T]bool{}
	for _, v := range current {
		set[v] = true
	}
	for _, v := range base {
		if _, ok := slices.BinarySearchFunc(branch, v, compare); !ok {
			delete(set, v)
		}
	}
	for _, v := range branch {
		if _, ok := slices.BinarySearchFunc(base, v, compare); !ok {
			set[v] = true
		}
	}
	out := make([]T, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	slices.SortFunc(out, compare)
	return out
}

// commonMaterial 接收完整的修订索引和分支头，返回唯一最近共同祖先及是否找到。多个互不支配的基线不能随意选一个来覆盖内容。
// 逐分支迭代回溯避免长历史递归，访问集合防止合并节点反复计入同一祖先。
func commonMaterial(index map[string]MaterialRevision, heads []string) (MaterialValue, bool) {
	counts := map[string]int{}
	for _, head := range heads {
		stack := []string{head}
		seen := map[string]bool{}
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[id] {
				continue
			}
			seen[id] = true
			counts[id]++
			stack = append(stack, index[id].Parents...)
		}
	}
	older := map[string]bool{}
	for id, count := range counts {
		if count == len(heads) {
			for _, p := range index[id].Parents {
				older[p] = true
			}
		}
	}
	var base MaterialRevision
	for id, count := range counts {
		if count != len(heads) || older[id] {
			continue
		}
		if base.ID != "" {
			return MaterialValue{}, false
		}
		base = index[id]
	}
	return base.Value, base.ID != ""
}

// projectMaterial 接收同一资料按因果顺序排列的修订，返回当前视图或父版本错误。缺项时不开放编辑，待同步补齐后重算。
func projectMaterial(history []MaterialRevision) (MaterialState, error) {
	last := history[len(history)-1]
	state := MaterialState{Material: last.Material, History: history, Value: last.Value, Status: "active"}
	used := map[string]bool{}
	index := map[string]MaterialRevision{}
	for _, r := range history {
		index[r.ID] = r
	}
	for _, r := range history {
		missing := false
		var seq int64
		for _, id := range r.Parents {
			parent, ok := index[id]
			if !ok {
				missing = true
				state.Status = "incomplete"
				continue
			}
			if parent.Seq >= r.Seq {
				return state, errors.New("资料父版本序号无效")
			}
			used[id] = true
			seq = max(seq, parent.Seq)
		}
		if !missing && seq+1 != r.Seq {
			return state, errors.New("资料版本不连续")
		}
	}
	for _, r := range history {
		if !used[r.ID] {
			state.Heads = append(state.Heads, r.ID)
		}
	}
	slices.Sort(state.Heads)
	if state.Status == "incomplete" {
		return state, nil
	}
	state.Citations = projectCitations(history, index)
	if last.Removed {
		state.Status = "removed"
	}
	if len(state.Heads) == 1 {
		return state, nil
	}
	// 删除与编辑并发时不猜测用户意图。只有全部分支都明确移除同一份内容才直接显示为已移除。
	same := true
	for _, id := range state.Heads {
		branch := index[id]
		if branch.Removed != last.Removed {
			state.Status = "conflict"
			return state, nil
		}
		same = same && SameMaterial(branch.Value, last.Value)
	}
	if same {
		return state, nil
	}
	base, ok := commonMaterial(index, state.Heads)
	if !ok || last.Removed {
		state.Status = "conflict"
		return state, nil
	}
	value := base
	conflict := false
	sourceChanged, oldResumeChanged := false, false
	for _, id := range state.Heads {
		v := index[id].Value
		mergeValue(&value.Title, base.Title, v.Title, &conflict)
		mergeValue(&value.Subject, base.Subject, v.Subject, &conflict)
		mergeValue(&value.Source, base.Source, v.Source, &conflict)
		mergeValue(&value.Progress, base.Progress, v.Progress, &conflict)
		value.Outline = mergeOutline(base.Outline, value.Outline, v.Outline, &conflict)
		value.Tags = mergeMaterialSet(base.Tags, value.Tags, v.Tags, strings.Compare)
		value.Links = mergeMaterialSet(base.Links, value.Links, v.Links, CompareMaterialLinks)
		sourceChanged = sourceChanged || v.Source != base.Source
		oldResumeChanged = oldResumeChanged || (v.Source == base.Source && (v.Progress != base.Progress || !v.Outline.same(base.Outline)))
	}
	// 即使不同端改的是不同字段，也不能把旧版停点默认绑定到另一设备刚换的版本。
	if conflict || !value.Outline.validFor(value) || sourceChanged && oldResumeChanged || len(value.Tags) > 32 || len(value.Links) > 500 {
		state.Status = "conflict"
	} else {
		state.Value = value
	}
	return state, nil
}

// MaterialHistory 接收无序操作，返回按资料编号稳定排列的视图或校验错误。重复投递同一修订只计算一次，同号异文不得覆盖。
func MaterialHistory(rows []MaterialRevision) ([]MaterialState, error) {
	grouped := map[string][]MaterialRevision{}
	index := map[string]MaterialRevision{}
	keys := []string{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return nil, err
		}
		if old, ok := index[r.ID]; ok {
			if old.MatchRef != r.MatchRef || !reflect.DeepEqual(old.Match, r.Match) || old.UndoImport != r.UndoImport || old.ImportKey != r.ImportKey || old.At != r.At || old.Seq != r.Seq || !old.Matches(r.MaterialCommand) {
				return nil, errors.New("同一资料操作包含不同内容")
			}
			continue
		}
		index[r.ID] = r
		if len(grouped[r.Material]) == 0 {
			keys = append(keys, r.Material)
		}
		grouped[r.Material] = append(grouped[r.Material], r)
	}
	slices.Sort(keys)
	out := make([]MaterialState, 0, len(keys))
	for _, key := range keys {
		history := grouped[key]
		// 接收两个修订，先比序号再比操作号，返回稳定排序结果。设备时钟不参与裁决，无外部错误。
		slices.SortFunc(history, func(a, b MaterialRevision) int { return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.ID, b.ID)) })
		state, err := projectMaterial(history)
		if err != nil {
			return nil, err
		}
		out = append(out, state)
	}
	return out, nil
}

// NextMaterial 接收单份资料的既有修订、可用目标、用户请求和当前秒数，返回待追加版本或校验错误。
// 仅在新增关联时核对目标，不阻止对悬空资料补写个人停点。移除必须保留全部原内容，以便后续恢复。
func NextMaterial(rows []MaterialRevision, goals []Projection, c MaterialCommand, at int64) (MaterialRevision, error) {
	c = c.normalized()
	next := MaterialRevision{MaterialCommand: c, Seq: 1, At: at}
	known := map[MaterialLink]bool{}
	states, err := MaterialHistory(rows)
	if err != nil {
		return next, err
	}
	if len(states) > 0 {
		s := states[0]
		if len(states) != 1 || s.Material != c.Material || s.Status == "incomplete" || !slices.Equal(c.Parents, s.Heads) {
			return next, errors.New("资料已变化，请重新核对最新版本")
		}
		// 版本、链接或原件绑定变化后，不允许原样沿用同一文件的目录。调整学习区间可保留范围内的章节。
		// 冲突解决时允许本人选回某条分支的完整快照，避免用另一条分支的来源错误拦截。
		if s.Status != "conflict" && s.Value.Outline != nil && c.Value.Outline != nil && s.Value.Outline.Version == c.Value.Outline.Version {
			old, updated := s.Value.Source, c.Value.Source
			if old.Format != updated.Format || old.URL != updated.URL || old.Edition != updated.Edition ||
				old.Path != updated.Path || old.Mark != updated.Mark || old.Stamp != updated.Stamp {
				return next, errors.New("来源已变化，请先清除课程目录并重新核对原件")
			}
		}
		if err = s.validateCitation(c); err != nil {
			return next, err
		}
		if c.Citation == nil && c.Removed && (s.Status != "active" || !SameMaterial(s.Value, c.Value)) {
			return next, errors.New("请核对资料内容后再移除")
		}
		next.Seq = s.History[len(s.History)-1].Seq + 1
		for _, l := range s.Value.Links {
			known[l] = true
		}
		if s.Status == "conflict" {
			for _, r := range s.History {
				if slices.Contains(s.Heads, r.ID) {
					for _, l := range r.Value.Links {
						known[l] = true
					}
				}
			}
		}
	}
	if err = next.Validate(); err != nil {
		return next, err
	}
	for _, p := range goals {
		if p.Goal.Status == "trashed" {
			continue
		}
		known[MaterialLink{Goal: p.ID}] = true
		for _, n := range p.Goal.Nodes {
			known[MaterialLink{Goal: p.ID, Node: n.ID}] = true
		}
	}
	for _, link := range c.Value.Links {
		if !known[link] {
			return next, errors.New("新关联的目标或步骤已失效，请重新选择")
		}
	}
	return next, nil
}
