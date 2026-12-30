// 历史记录归原聚合所有。目标步骤仅保存弱引用，既不拥有历史内容，也不据此生成完成事件或掌握证据。
package domain

import (
	"errors"
	"strings"
)

// GoalRecord 使用类型和原操作号共同定位，同一个编号出现在不同类型中时不会互相替代。
type GoalRecord struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// IsGoalRecordKind 接收来源类别 kind，返回该类别能否用于目标关联及历史筛选，不访问仓储，无错误。
func IsGoalRecordKind(kind string) bool {
	switch kind {
	case "attempt", "card_review", "submission", "session":
		return true
	default:
		return false
	}
}

// Validate 无参数，返回引用类型或标识格式错误。兼容历史非 UUID 编号，拒绝空值、路径以及嵌入正文的标识。
func (r GoalRecord) Validate() error {
	if !IsGoalRecordKind(r.Kind) {
		return errors.New("不支持的学习记录类型")
	}
	if r.ID == "" || len(r.ID) > 128 || strings.Trim(r.ID, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_:.") != "" {
		return errors.New("学习记录编号无效")
	}
	return nil
}

// AddedRecords 接收原目标 before，无原版本时传空指针。返回新增或更换的引用，不读外部数据，不会报错。
// 顺序、章节或名称改变不影响原有引用。远端先到目标、来源稍后到达时仍允许改名、归档和移除。
func (g Goal) AddedRecords(before *Goal) []GoalRecord {
	old := map[string]GoalRecord{}
	if before != nil {
		for _, node := range before.Nodes {
			if node.Record != nil {
				old[node.ID] = *node.Record
			}
		}
	}
	var added []GoalRecord
	for _, node := range g.Nodes {
		if node.Record != nil && old[node.ID] != *node.Record {
			added = append(added, *node.Record)
		}
	}
	return added
}
