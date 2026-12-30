// 导入保护点只引用该批新增的不可变首版。撤销改变可选题库，不删除旧事件，也不会让已开始的训练失去答案。
package domain

import (
	"errors"
	"slices"
)

// PackEntry 为导入前后对照行。只有首版仍是题库当前版本且无其他活动批次依赖时，撤销才会将它移出选题区。
type PackEntry struct {
	ID      string `json:"id"`
	Prompt  string `json:"prompt"`
	Revised bool   `json:"revised"`
	Shared  bool   `json:"shared"`
}

// PackHistory 是导入保护点的可见版本，Head 用于并发校验，Items 不携带答案和解析。
type PackHistory struct {
	ID     string      `json:"id"`
	Head   string      `json:"head"`
	Hidden bool        `json:"hidden"`
	Items  []PackEntry `json:"items"`
}

// validatePack 无参数，返回保护点及导入首版的结构错误。批次只能引用本次追加项，外部命令不能传入清单。
func (e DrillEvent) validatePack() error {
	if e.Imported && (e.Action != "exercise" || e.Base != "" || e.Variation != nil) {
		return errors.New("只有独立题目首版能标记为导入")
	}
	if e.Action != "pack" {
		if len(e.PackItems) > 0 {
			return errors.New("仅导入保护点可保存新增清单")
		}
		return nil
	}
	if e.Base != "" || len(e.PackItems) == 0 || len(e.PackItems) > 50 {
		return errors.New("导入保护点应引用一至五十道新增题目")
	}
	seen := map[string]bool{}
	for _, id := range e.PackItems {
		if len(id) != 36 || id == e.ID || seen[id] {
			return errors.New("导入清单中题号无效或重复")
		}
		seen[id] = true
	}
	return nil
}

// projectPacks 接收按逻辑序号和操作号排列的事件 rows，返回应隐藏的首版集合及关联错误。乱序同步缺项时标记未完成，禁止恢复残缺快照。
func (b *DrillBoard) projectPacks(rows []DrillEvent) (map[string]bool, error) {
	roots := map[string]string{}
	positions := map[string]int{}
	active := map[string]int{}
	linked := map[string]bool{}
	for _, e := range rows {
		if _, ok := b.Events[e.ID]; !ok {
			continue
		}
		switch e.Action {
		case "pack":
			roots[e.ID] = e.ID
			positions[e.ID] = len(b.Packs)
			history := PackHistory{ID: e.ID, Head: e.ID}
			for _, id := range e.PackItems {
				q, ok := b.Events[id]
				if !ok {
					b.Incomplete = true
					continue
				}
				if !q.Imported || q.Exercise == nil {
					return nil, errors.New("导入保护点只能引用导入的独立题目")
				}
				linked[id] = true
				history.Items = append(history.Items, PackEntry{ID: id, Prompt: q.Exercise.Prompt, Revised: !b.heads[id]})
			}
			b.Packs = append(b.Packs, history)
		case "pack_hide", "pack_restore":
			root, ok := roots[e.Base]
			if !ok || e.Action == "pack_hide" && b.Events[e.Base].Action == "pack_hide" || e.Action == "pack_restore" && b.Events[e.Base].Action != "pack_hide" {
				return nil, errors.New("导入撤销与恢复必须交替引用同一保护点")
			}
			// 同一父项只能产生同方向的修改。离线两端同时撤销时不叠加次数，已明确恢复的更深一层操作优先，同深度由固定顺序选代表。
			roots[e.ID] = root
			h := &b.Packs[positions[root]]
			h.Head, h.Hidden = e.ID, e.Action == "pack_hide"
		}
	}
	for _, h := range b.Packs {
		if h.Hidden {
			continue
		}
		for _, item := range h.Items {
			active[item.ID]++
		}
	}
	hidden := map[string]bool{}
	for i := range b.Packs {
		h := &b.Packs[i]
		for j := range h.Items {
			item := &h.Items[j]
			item.Shared = active[item.ID] > 1 || h.Hidden && active[item.ID] > 0
			if active[item.ID] == 0 && !item.Revised {
				hidden[item.ID] = true
			}
		}
	}
	// 同步先到的导入题没有保护点时不开放选题，避免将随后到达的撤销误认为新题。
	for id, e := range b.Events {
		if e.Imported && !linked[id] {
			b.Incomplete = true
			hidden[id] = true
		}
	}
	return hidden, nil
}

// checkPackChange 接收待提交的操作 cmd，返回版本失效、缺项或试图直接建立保护点的错误。重复操作的幂等匹配由上层先完成。
func (b DrillBoard) checkPackChange(cmd DrillCommand) error {
	if cmd.Action == "pack" {
		return errors.New("保护点只能通过批量导入建立")
	}
	if cmd.Action == "pack_hide" || cmd.Action == "pack_restore" {
		if b.Incomplete || !slices.ContainsFunc(b.Packs, func(h PackHistory) bool { return h.Head == cmd.Base }) {
			return errors.New("导入记录已变化或不完整，请刷新后核对")
		}
	}
	return nil
}
