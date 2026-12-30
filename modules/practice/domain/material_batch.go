// 资料导入的保护点只保存不可变修订号。每个原有版本由资料历史持有，未确认内容及导入文件不进入备份。
package domain

import (
	"encoding/hex"
	"errors"
	"slices"
)

// MaterialBatch 保存首次落库的操作集合。使用有序集合生成批次号，设备独立导入相同内容即使顺序不同仍只产生一个保护点。
type MaterialBatch struct {
	ID         string   `json:"id"`
	Operations []string `json:"operations"`
}

// NewMaterialBatch 接收一组已验证的资料操作，返回增量保护点，不复制原文或当前书目，无外部错误。
func NewMaterialBatch(rows []MaterialRevision) MaterialBatch {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	return MaterialBatch{ID: packageID("batch", stableKey(ids...)), Operations: ids}
}

// Validate 无参数，返回畸形或伪造批次标识错误。到达顺序与操作独立，完整性在恢复或用户撤销前另行核对。
func (b MaterialBatch) Validate() error {
	if len(b.Operations) < 1 || len(b.Operations) > 200 || b.ID != packageID("batch", stableKey(b.Operations...)) {
		return errors.New("资料保护点无效")
	}
	for i, id := range b.Operations {
		if len(id) != 36 || i > 0 && id <= b.Operations[i-1] {
			return errors.New("资料保护点操作无效")
		}
	}
	return nil
}

// validImport 无参数，返回是否为合法的资料导入修订。首版仅允许无关联的新书目，合并修订须绑定实际父版本，无外部错误。
func (r MaterialRevision) validImport() bool {
	if r.UndoImport {
		return r.ImportKey == "" && r.At == ImportedAt && r.Citation == nil && len(r.Parents) == 1 && r.ID == packageID("undo", r.Parents[0])
	}
	if r.ImportKey == "" {
		return true
	}
	if _, err := hex.DecodeString(r.ImportKey); err != nil || len(r.ImportKey) != 64 || r.At != ImportedAt || r.Citation != nil || r.Removed {
		return false
	}
	if r.Seq == 1 {
		return r.ID == packageID("create", r.ImportKey) && r.ImportKey == PackEntryKey(PublicMaterial{Title: r.Value.Title, Subject: r.Value.Subject, Tags: r.Value.Tags, Source: r.Value.Source}) && len(r.Value.Links) == 0 && r.Value.Outline == nil && r.Value.Progress == (MaterialProgress{State: "new"})
	}
	return r.ID == packageID("merge", r.ImportKey, r.Material, stableKey(r.Parents...))
}

// MaterialProtection 以资料修订为唯一事实，按需重建撤销预览。Undo 仅供事务内应用，不向客户端下发待写的历史值。
type MaterialProtection struct {
	// 页面按修订号关联最新资料，后续改名、移除或恢复都不会串到同名副本，不保存额外的批次成员表。
	Operations []string           `json:"operations"`
	ID         string             `json:"id"`
	Titles     []string           `json:"titles"`
	Created    int                `json:"created"`
	Merged     int                `json:"merged"`
	Reason     string             `json:"reason,omitempty"`
	Undone     bool               `json:"undone"`
	Incomplete bool               `json:"incomplete"`
	Undo       []MaterialRevision `json:"-"`
}

// reverseImport 接收导入修订与当前投影，返回保护点对应的反向修订或冲突错误。只移除全新资料，合并只能恢复学科和标签。
// 汇合分支的早期资料可能有多个父版本，必须重新回放到原始合并点，不能任意取其中一个旧版本。
func reverseImport(r MaterialRevision, s MaterialState) (MaterialRevision, error) {
	var zero MaterialRevision
	changed := ExchangeIssue("资料已修改或有并发分支，请在资料历史中逐项处理")
	if s.Status != "active" || !slices.Equal(s.Heads, []string{r.ID}) {
		return zero, changed
	}
	cmd := MaterialCommand{ID: packageID("undo", r.ID), Material: r.Material, Parents: s.Heads, Value: s.Value, Removed: r.Seq == 1}
	if r.Seq != 1 {
		before, err := MaterialHistory(s.History[:len(s.History)-1])
		if err != nil || len(before) != 1 || !slices.Equal(before[0].Heads, r.Parents) || before[0].Status != "active" {
			return zero, changed
		}
		cmd.Value.Tags = before[0].Value.Tags
		cmd.Value.Subject = before[0].Value.Subject
		if !SameMaterial(cmd.Value, before[0].Value) {
			return zero, changed
		}
	}
	next, err := NextMaterial(s.History, nil, cmd, ImportedAt)
	next.UndoImport = true
	return next, err
}

// MaterialProtections 接收全部增量保护点与当前资料，返回批次状态以及是否存在缺项。网络乱序时允许查看记录，拒绝部分撤销和残缺归档。
// 多端离线导入重叠子集时同一内容只创建一次。共享的修订不能由某一个批次单独移除，需由用户在资料历史中明确处理。
func MaterialProtections(batches []MaterialBatch, states []MaterialState) ([]MaterialProtection, bool) {
	operations := map[string]MaterialRevision{}
	live := map[string]MaterialState{}
	owners := map[string]int{}
	for _, s := range states {
		live[s.Material] = s
		for _, r := range s.History {
			operations[r.ID] = r
		}
	}
	for _, b := range batches {
		for _, op := range b.Operations {
			owners[op]++
		}
	}
	incomplete := false
	for _, r := range operations {
		if r.ImportKey != "" && owners[r.ID] == 0 || r.UndoImport && (len(r.Parents) != 1 || operations[r.Parents[0]].ImportKey == "") {
			incomplete = true
		}
	}
	result := []MaterialProtection{}
	for _, b := range batches {
		p := MaterialProtection{ID: b.ID, Operations: b.Operations, Titles: []string{}}
		undone := 0
		shared := false
		for _, op := range b.Operations {
			r, ok := operations[op]
			if !ok || r.ImportKey == "" || live[r.Material].Status == "incomplete" {
				p.Incomplete = true
				continue
			}
			p.Titles = append(p.Titles, r.Value.Title)
			if r.Seq == 1 {
				p.Created++
			} else {
				p.Merged++
			}
			shared = shared || owners[op] > 1
			if inverse, ok := operations[packageID("undo", r.ID)]; ok && inverse.UndoImport && inverse.Material == r.Material && slices.Equal(inverse.Parents, []string{r.ID}) {
				undone++
				continue
			}
			if owners[op] > 1 {
				p.Reason = "有其他批次共用的修订，请逐项处理"
				continue
			}
			next, err := reverseImport(r, live[r.Material])
			if err != nil {
				p.Reason = "资料已有后续修改，请在资料历史中逐项处理"
				continue
			}
			p.Undo = append(p.Undo, next)
		}
		// 两台设备各自离线导入重叠子集，另一批次先完成撤销时会共用部分反向修订。
		// 这不是缺少备份内容，仍可按当前事实恢复，但不能重复整批解绑。
		if undone > 0 && undone < len(b.Operations) {
			if shared {
				p.Reason = "部分资料已随其他批次撤销，请逐项核对"
			} else {
				p.Incomplete = true
			}
		}
		if p.Incomplete {
			p.Reason = "批次尚未同步完整"
			incomplete = true
		}
		p.Undone = undone == len(b.Operations)
		if p.Reason != "" || p.Undone {
			p.Undo = nil
		}
		result = append(result, p)
	}
	return result, incomplete
}

// PriorImport 接收原预览文件、选择、已有批次与资料，返回已提交的相同保护点或零值，无外部错误。
// 响应丢失后以全部内容和每个目标核对回执。即使资料后来被编辑或撤销，也不能再次将其写回。
func PriorImport(items []PublicMaterial, choices []MaterialChoice, batches []MaterialBatch, states []MaterialState) MaterialBatch {
	if len(choices) == 0 {
		return MaterialBatch{}
	}
	selected := map[string]string{}
	for _, c := range choices {
		if c.Index < 0 || c.Index >= len(items) {
			return MaterialBatch{}
		}
		selected[PackEntryKey(items[c.Index])] = c.Target
	}
	if len(selected) != len(choices) {
		return MaterialBatch{}
	}
	byID := map[string]MaterialRevision{}
	for _, s := range states {
		for _, r := range s.History {
			byID[r.ID] = r
		}
	}
	for _, b := range batches {
		if len(b.Operations) != len(choices) {
			continue
		}
		seen := map[string]bool{}
		for _, op := range b.Operations {
			r := byID[op]
			target, ok := selected[r.ImportKey]
			if ok && (r.Seq == 1 && target == "" || r.Seq > 1 && target == r.Material) {
				seen[r.ImportKey] = true
			}
		}
		if len(seen) == len(choices) {
			return b
		}
	}
	return MaterialBatch{}
}
