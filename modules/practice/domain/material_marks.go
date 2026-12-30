// 批量登记只允许自填书目名及阅读标记。每一项独占资料号与修订链，之后可以独立更换定位或解除关联。
package domain

import (
	"fmt"
	"slices"
	"strings"
)

// MarkRegistration 是用户确认的单条资料，不接受关联、进度、正文、权限或历史操作。
type MarkRegistration struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Source MaterialSource `json:"source"`
}

// MarkBatch 接收按选择顺序排列的登记和提交秒数，返回可独立保存的首版修订或带行号的输入错误。
// 限制每次十项以界定原件核验开销。同一位置即使版本不同也只能选择一次，改版应在该资料中核对。
func MarkBatch(items []MarkRegistration, at int64) ([]MaterialRevision, error) {
	if len(items) < 1 || len(items) > 10 {
		return nil, ExchangeIssue("请一次登记 1 至 10 个阅读标记")
	}
	var rows []MaterialRevision
	ids, marks := map[string]bool{}, map[string]bool{}
	for i, item := range items {
		key := item.Source.Format + "/" + item.Source.Mark
		if item.Source.ValidateMark() != nil || !studyRecordUUID.MatchString(item.ID) || ids[item.ID] || marks[key] {
			return nil, ExchangeIssue(fmt.Sprintf("第 %d 项的标记无效或重复", i+1))
		}
		ids[item.ID], marks[key] = true, true
		value := MaterialValue{Title: strings.TrimSpace(item.Title), Source: item.Source, Progress: MaterialProgress{State: "new"}}
		row, err := NextMaterial(nil, nil, MaterialCommand{ID: item.ID, Material: item.ID, Value: value}, at)
		if err != nil {
			return nil, ExchangeIssue(fmt.Sprintf("第 %d 项需要修改。%s", i+1, err))
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// CheckMarkBatch 接收候选首版修订与库内版本，返回是否整批已登记及阻止创建的原因。
// 同一收据的网络重试不重建已移除或后来改版的资料。部分命中时不擅自补写，避免恢复或同步间隙产生重复。
func CheckMarkBatch(rows, history []MaterialRevision) (bool, error) {
	byID := map[string]MaterialRevision{}
	for _, r := range history {
		byID[r.ID] = r
	}
	matches := 0
	for _, r := range rows {
		if prior, ok := byID[r.ID]; ok {
			if !prior.Matches(r.MaterialCommand) {
				return false, ExchangeIssue("登记编号已被占用，请刷新资料库")
			}
			matches++
		}
	}
	if matches == len(rows) {
		return true, nil
	}
	if matches != 0 {
		return false, ExchangeIssue("已有部分登记记录，请刷新后核对")
	}
	states, err := MaterialHistory(history)
	if err != nil {
		return false, err
	}
	existing := map[string]bool{}
	for _, state := range states {
		if state.Status == "removed" {
			continue
		}
		// 发生分支时仍保留所有可能生效的标记，避免用新资料绕开待核对的原关联。
		for _, r := range state.History {
			if slices.Contains(state.Heads, r.ID) && r.Value.Source.Mark != "" {
				existing[r.Value.Source.Format+"/"+r.Value.Source.Mark] = true
			}
		}
	}
	for i, r := range rows {
		if existing[r.Value.Source.Format+"/"+r.Value.Source.Mark] {
			return false, ExchangeIssue(fmt.Sprintf("第 %d 项已有资料，请在原资料中核对定位", i+1))
		}
	}
	return false, nil
}
