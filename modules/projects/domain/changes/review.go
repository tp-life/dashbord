// 本文件约束字段冲突的人工处理。浏览器只能声明选择来源，仅允许对可编辑的普通文本提交新正文。
package changes

import (
	"errors"
	"strings"
)

// Choice 表示一个争议组的决议。自定义值只在选择 edit 时生效，空说明表示主动清除。
type Choice struct {
	Source string `json:"source"`
	Text   string `json:"text,omitempty"`
}

// Editable 无参数，返回当前字段是否支持自由编辑，无错误。结构化状态必须沿用已校验的整组值。
func (g Group) Editable() bool {
	switch g.Name {
	case "name", "title", "description", "acceptance", "background", "proposal", "criteria", "conclusion":
		return true
	}
	return false
}

// Protected 无参数，返回当前组是否必须留在原配置管理入口处理，无错误。
// 仓库身份、脚本和部署模板可能含有授权关联、命令和凭据。未来增加的组默认禁止在此查看与写入。
func (g Group) Protected() bool {
	switch g.Name {
	case "weight", "period", "ending", "iteration_id", "blocked", "waiting", "acceptance", "background", "proposal", "criteria", "conclusion", "columns", "membership", "name", "title", "description", "tags", "note", "links", "archived", "stage", "pinned", "parent_task_id", "estimate", "timing", "checklist", "task_type", "priority", "milestone", "schedule", "workflow", "position", "done":
		return false
	}
	return true
}

// Decide 接收 choice（Choice，当前组选择），返回允许的来源及规范化文本或校验错误。
// 不允许以缺省值跳过某个冲突。受保护组只允许明确确认保留当前配置，避免把历史命令重新带回运行环境。
func (g Group) Decide(choice Choice) (Choice, error) {
	if choice.Source != "edit" && choice.Text != "" {
		return Choice{}, errors.New("选择已有版本时不能附加正文")
	}
	if choice.Source == "current" {
		return choice, nil
	}
	if g.Protected() {
		return Choice{}, errors.New("敏感配置请在同步设置中核对")
	}
	switch choice.Source {
	case "unassign":
		// 双方指向的组都已经失效时，允许只解除当前归属。不能借此清除其他字段或提交任意目标标识。
		if g.Name != "membership" {
			return Choice{}, errors.New("只有项目归属可以解除关联")
		}
		return choice, nil
	case "local", "remote":
		return choice, nil
	case "edit":
		if !g.Editable() {
			return Choice{}, errors.New("该字段不支持直接编辑")
		}
		if g.Name == "name" || g.Name == "title" {
			choice.Text = strings.TrimSpace(choice.Text)
			if choice.Text == "" {
				return Choice{}, errors.New("名称或标题不能为空")
			}
		}
		return choice, nil
	}
	return Choice{}, errors.New("请为每个争议字段选择版本")
}
