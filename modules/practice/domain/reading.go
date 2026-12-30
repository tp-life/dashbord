// 资料阅读仅修改学习者自己的续学位置。浏览器保留原文和范围，领域不依赖文件、外部阅读器或设备密钥。
package domain

import (
	"errors"
	"slices"
	"strconv"
)

// ReadingMark 是从某版书目出发的个人停点。行号从一开始，位置相对于本人选择的输入全文。
type ReadingMark struct {
	ID       string   `json:"id"`
	Material string   `json:"material"`
	Parents  []string `json:"parents"`
	Line     int      `json:"line"`
}

// NextReading 接收单份资料的修订历史 rows、停点 mark 和服务端秒数 at，返回资料修订、是否新增与校验错误。
// 只按本人读到的位置更新，不按最大行号合并，避免回读时跳过旧章节。输入最多 512 KiB，每行至少占一个分隔字节。
func NextReading(rows []MaterialRevision, mark ReadingMark, at int64) (MaterialRevision, bool, error) {
	var zero MaterialRevision
	if mark.Line < 1 || mark.Line > 524289 || len(mark.Parents) == 0 || slices.Contains(mark.Parents, mark.ID) {
		return zero, false, errors.New("请核对阅读位置和原资料版本")
	}
	// 从所有已见父项回溯自己的祖先。并发修改可能已自动合并为一份资料，不能任取一个分支或覆盖其余改动。
	// 重发时只重建当初读到的版本，避免把后来出现的修订当成本次操作的一部分。
	index := make(map[string]MaterialRevision, len(rows))
	for _, row := range rows {
		if row.Material == mark.Material {
			index[row.ID] = row
		}
	}
	var history []MaterialRevision
	seen := map[string]bool{}
	pending := slices.Clone(mark.Parents)
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if seen[id] {
			continue
		}
		r, ok := index[id]
		if !ok {
			return zero, false, errors.New("原资料不可用，请先核对版本")
		}
		seen[id] = true
		history = append(history, r)
		pending = append(pending, r.Parents...)
	}
	states, err := MaterialHistory(history)
	if err != nil || len(states) != 1 || states[0].Status != "active" || !slices.Equal(states[0].Heads, mark.Parents) {
		return zero, false, errors.New("资料已移除或版本不一致，请核对后再保存")
	}
	value := states[0].Value
	value.Progress.Resume = "输入第 " + strconv.Itoa(mark.Line) + " 行"
	// 回读已完成的资料不改变完成状态，保存位置也不会自动生成掌握记录。
	if value.Progress.State == "new" {
		value.Progress.State = "reading"
	}
	cmd := MaterialCommand{ID: mark.ID, Material: mark.Material, Parents: mark.Parents, Value: value}
	if receipt, ok := index[mark.ID]; ok {
		if !receipt.Matches(cmd) {
			return zero, false, errors.New("停点编号已用于其他修订，请核对原稿")
		}
		return receipt, false, nil
	}
	// 只继承父项的既有弱引用。版本冲突、移除或缺失分支由资料聚合拒绝，禁止凭过期书目恢复引用。
	next, err := NextMaterial(rows, nil, cmd, at)
	return next, err == nil, err
}
