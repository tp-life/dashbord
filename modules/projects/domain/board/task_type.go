// 任务类型属于任务本身，只用于选择填写模板及筛选，不能影响工作流、完成时间或优先级。
package board

import "errors"

// TaskType 使用稳定协议值，显示名称由界面翻译。零值专门表示旧调用方没有提供字段。
type TaskType string

// General 是旧任务和未指定类型的新任务的领域默认值。用户可以显式选择它清除原分类。
const General TaskType = "general"

// Resolve 接收 previous（TaskType，编辑前的类型，新建时为空），返回规范类型或不支持的类型错误。
// 用户没有传值时优先保留现有分类。未来版本的未知类型不能偷偷降格为通用，否则旧端保存会丢失语义。
func (kind TaskType) Resolve(previous TaskType) (TaskType, error) {
	if kind == "" {
		kind = previous
	}
	switch kind {
	case "":
		return General, nil
	case General, "feature", "bug", "improvement", "refactor", "research", "docs", "ops":
		return kind, nil
	default:
		return "", errors.New("不支持此任务类型，请升级后重试")
	}
}

// Portable 无参数，返回便携协议值，无错误。沿用旧通用任务的摘要，主动恢复通用由独立字段版本证明。
func (kind TaskType) Portable() TaskType {
	if kind == General {
		return ""
	}
	return kind
}
