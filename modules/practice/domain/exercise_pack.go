// 题包只包含独立题目，不接受外部作答、评分、来源关系或可执行附件。导入永远追加首版，原题修订走原有编辑流程。
package domain

import (
	"errors"
	"slices"
	"strings"
)

// ExercisePack 是独立文本题库的交换清单，标识按规范化内容生成，文件不能指定本机已有实体作为覆盖目标。
type ExercisePack struct {
	Format string     `json:"format"`
	Items  []Exercise `json:"items"`
}

// PackRow 只向预览返回公开题面与判断。Event 是服务端内部的待写记录，禁止借重复检查读取历史答案。
type PackRow struct {
	Subject string     `json:"subject,omitempty"`
	Kind    string     `json:"kind"`
	Prompt  string     `json:"prompt"`
	Options []string   `json:"options,omitempty"`
	Status  string     `json:"status"`
	Detail  string     `json:"detail,omitempty"`
	Event   DrillEvent `json:"-"`
}

// InspectPack 接收文件 pack 和规范化题目到稳定编号的函数 identify，返回逐行决策。版本不支持或记录未同步完整时整包拒绝。
func (b DrillBoard) InspectPack(pack ExercisePack, identify func(Exercise) string) ([]PackRow, error) {
	if pack.Format != "practice.exercises.v1" || len(pack.Items) < 1 || len(pack.Items) > 50 {
		return nil, errors.New("请选择 practice.exercises.v1 格式的题包，一次 1 至 50 题")
	}
	if b.Incomplete {
		return nil, errors.New("训练记录不完整，请同步完成后再导入")
	}
	// 同时比对历史版本、未使用的内置题和本次题包。只核对公开题面来提醒同名冲突，不以同名推断同义。
	known := map[string][]Exercise{}
	// remember 接收题目 q，将内容加入当前快照的索引，无返回值，不改变题库。
	remember := func(q Exercise) {
		key := strings.Join(strings.Fields(q.Prompt), " ")
		known[key] = append(known[key], q)
	}
	for _, e := range b.Events {
		if e.Exercise != nil {
			remember(*e.Exercise)
		}
	}
	for _, e := range DrillSeeds() {
		remember(*e.Exercise)
	}
	rows := make([]PackRow, len(pack.Items))
	for i, q := range pack.Items {
		row := &rows[i]
		row.Subject, row.Kind, row.Prompt, row.Options = q.Subject, q.Kind, q.Prompt, q.Options
		if err := q.validate(); err != nil {
			row.Status, row.Detail = "invalid", err.Error()
			continue
		}
		if len(q.Options) == 0 {
			q.Options = nil
		}
		row.Status = "new"
		for _, old := range known[strings.Join(strings.Fields(q.Prompt), " ")] {
			// 同一题面在不同学科可能有不同语境。保留冲突提示，由用户决定是否另存，禁止静默覆盖原分类。
			if old.Subject == q.Subject && old.Kind == q.Kind && old.Prompt == q.Prompt && slices.Equal(q.Options, old.Options) && old.Key == q.Key && old.Hint == q.Hint && old.Reason == q.Reason {
				row.Status = "duplicate"
				break
			}
			row.Status = "conflict"
		}
		if row.Status == "duplicate" {
			continue
		}
		// 时间指题包格式的固定发布日期，不能取本机导入时间。两端独立导入相同内容时，编号和同步摘要必须同时相等。
		event := DrillEvent{Imported: true, DrillCommand: DrillCommand{ID: identify(q), Action: "exercise", Exercise: &q}, Seq: 1, At: 1767225600}
		if err := event.Validate(); err != nil {
			return nil, err
		}
		if _, occupied := b.Events[event.ID]; occupied {
			return nil, errors.New("题目标识与已有事件冲突，请核对来源")
		}
		row.Event = event
		remember(q)
	}
	return rows, nil
}
