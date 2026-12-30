// 概念关系聚合归学习知识域所有。稳定关系号独立于路线步骤，用户声明的关系不会反向改变排课依赖、知识点身份或掌握度。
package domain

import (
	"cmp"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// RelationValue 是某一版本的完整含义。方向为 From 指向 To，范围、出处和说明属于用户自己记录的观点。
type RelationValue struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Kind   string `json:"kind"`
	Scope  string `json:"scope"`
	Source string `json:"source"`
	Note   string `json:"note"`
}

// RelationCommand 使用本次操作号和全部已见分支做乐观并发检查。撤销通过重新提交旧内容生成新版本，既有证据和旧版本不变。
type RelationCommand struct {
	ID      string        `json:"id"`
	Edge    string        `json:"edge"`
	Parents []string      `json:"parents"`
	Value   RelationValue `json:"value"`
	Removed bool          `json:"removed"`
	// 只有完成影响预览后才允许从普通同义关系转为合并状态。目标、证据和其他关系始终保留原始端点。
	Merged bool `json:"merged,omitempty"`
}

// RelationRevision 是不可变事实。序号只验证修订链，记录时间只用于展示，两者都不能裁掉并发分支。
type RelationRevision struct {
	RelationCommand
	// 只在撤销时改派过步骤才保存选择摘要。旧版没有该字段，空值省略以保持原同步记录不变。
	SplitKey string `json:"split_key,omitempty"`
	Seq      int64  `json:"seq"`
	At       int64  `json:"at"`
}

// RelationState 保留全部选项供用户比较。仅 active 状态可进入图谱，缺项、争用、成环和已移除的关系可在管理界面查看。
type RelationState struct {
	Edge    string             `json:"edge"`
	Heads   []string           `json:"heads"`
	History []RelationRevision `json:"history"`
	Status  string             `json:"status"`
	Path    []string           `json:"path,omitempty"`
}

// Validate 无参数，返回修订格式错误。无法确认父版本或端点时先允许乱序入库，后续由同一聚合的完整回放判定可用性。
func (r RelationRevision) Validate() error {
	v := r.Value
	if len(r.ID) != 36 || len(r.Edge) != 36 || r.Seq < 1 || r.Seq > 1<<53-1 || r.At <= 0 || len(r.Parents) > 1024 || !validParents(r.ID, r.Parents) || !slices.IsSorted(r.Parents) {
		return errors.New("知识关系的修订编号、时间或父版本无效")
	}
	if (r.ID == r.Edge) != (len(r.Parents) == 0) || (r.Seq == 1) != (len(r.Parents) == 0) || r.Seq == 1 && r.Removed {
		return errors.New("知识关系必须从同号的新建操作开始")
	}
	if r.Merged && (v.Kind != "synonym" || r.Removed || r.Seq == 1) {
		return errors.New("只有已保存的同义关系可以合并")
	}
	if r.SplitKey != "" {
		if _, err := hex.DecodeString(r.SplitKey); err != nil || len(r.SplitKey) != 64 || v.Kind != "synonym" || r.Seq == 1 || r.Merged || r.Removed {
			return errors.New("知识点拆分的归属回执无效")
		}
	}
	switch v.Kind {
	case "synonym", "category", "prerequisite", "implementation", "comparison", "application", "version", "conflict":
	default:
		return errors.New("请选择支持的概念关系")
	}
	if v.From == "" || v.To == "" || v.From == v.To || len(v.From) > 128 || len(v.To) > 128 || strings.TrimSpace(v.From) != v.From || strings.TrimSpace(v.To) != v.To {
		return errors.New("请指定两个不同的知识点")
	}
	if utf8.RuneCountInString(v.Scope) > 160 || utf8.RuneCountInString(v.Source) > 500 || utf8.RuneCountInString(v.Note) > 2000 {
		return errors.New("适用范围、出处和说明分别最多 160、500、2000 字")
	}
	return nil
}

// Matches 接收同号请求，返回是否可以复用原回执，无外部错误。网络重试时新产生的分支不会令原操作重复提交。
func (r RelationRevision) Matches(c RelationCommand) bool {
	return r.SplitKey == "" && r.ID == c.ID && r.Edge == c.Edge && slices.Equal(r.Parents, c.Parents) && r.Removed == c.Removed && r.Merged == c.Merged && r.Value == c.Value
}

// RelationHistory 接收全体修订，按稳定关系号及因果顺序输出状态。版本倒置或同号异文返回错误。跨关系父项视为缺失。
// 暂缺父项时保留已有修订，既不激活缺失依据的分支，也不允许用户在不完整的历史上继续改写。
func RelationHistory(rows []RelationRevision) ([]RelationState, error) {
	byID := map[string]RelationRevision{}
	groups := map[string][]RelationRevision{}
	keys := []string{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return nil, err
		}
		if old, ok := byID[r.ID]; ok {
			if !old.Matches(r.RelationCommand) || old.At != r.At || old.Seq != r.Seq {
				return nil, errors.New("同一知识关系操作存在不同内容")
			}
			continue
		}
		if len(groups[r.Edge]) == 0 {
			keys = append(keys, r.Edge)
		}
		groups[r.Edge] = append(groups[r.Edge], r)
		byID[r.ID] = r
	}
	slices.Sort(keys)
	out := make([]RelationState, 0, len(keys))
	for _, key := range keys {
		state := RelationState{Edge: key, History: groups[key], Status: "active"}
		used := map[string]bool{}
		// 对比两条修订的逻辑序号，再以操作号稳定排序。返回比较结果，不依赖同步到达顺序，不会报错。
		slices.SortFunc(state.History, func(a, b RelationRevision) int { return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.ID, b.ID)) })
		for _, r := range state.History {
			var maxSeq int64
			missing := false
			for _, id := range r.Parents {
				parent, ok := byID[id]
				// 其他关系的操作号不能补全当前父链。隔离错误引用，避免一条坏消息阻断整张图的读取。
				// 完整快照会拒绝任何缺项，增量合入期间则允许其他关系继续使用。
				if !ok || parent.Edge != key {
					state.Status = "incomplete"
					missing = true
					continue
				}
				if parent.Seq >= r.Seq {
					return nil, errors.New("知识关系父版本的序号必须早于子版本")
				}
				maxSeq = max(maxSeq, parent.Seq)
				used[id] = true
			}
			if !missing && r.Seq != maxSeq+1 {
				return nil, errors.New("知识关系版本不连续")
			}
		}
		last := state.History[len(state.History)-1]
		for _, r := range state.History {
			if used[r.ID] {
				continue
			}
			state.Heads = append(state.Heads, r.ID)
			// 离线两端提交相同内容可以作为一个结果展示；不同内容需要用户核对，尤其不能让一次删除静默覆盖另一端的新观点。
			if state.Status != "incomplete" && (r.Value != last.Value || r.Removed != last.Removed || r.Merged != last.Merged) {
				state.Status = "conflict"
			}
		}
		slices.Sort(state.Heads)
		if state.Status == "active" && last.Removed {
			state.Status = "removed"
		}
		out = append(out, state)
	}
	return out, nil
}

// NextRelation 接收当前修订、编辑意图与服务端时间戳，返回已通过版本检查的修订或错误。删除须引用用户实际看到的版本，禁止借删除写入新内容。
func NextRelation(rows []RelationRevision, c RelationCommand, at int64) (RelationRevision, error) {
	r := RelationRevision{RelationCommand: c, Seq: 1, At: at}
	states, err := RelationHistory(rows)
	if err != nil {
		return r, err
	}
	for _, state := range states {
		if state.Edge != c.Edge {
			continue
		}
		if state.Status == "incomplete" || !slices.Equal(c.Parents, state.Heads) {
			return r, errors.New("知识关系已在别处修改，请载入最新版本再核对")
		}
		r.Seq = state.History[len(state.History)-1].Seq + 1
		if c.Removed {
			seen := false
			for _, item := range state.History {
				if slices.Contains(state.Heads, item.ID) && item.Value == c.Value {
					seen = true
					break
				}
			}
			if !seen {
				return r, errors.New("要移除的关系内容与当前版本不同")
			}
		}
	}
	return r, r.Validate()
}
