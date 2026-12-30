// 序列操作属于项目的本机仓库上下文。当前操作由实际仓库状态决定，前端不能自行宣布冲突已解决或指定要结束的命令。
package repository

import (
	"errors"
	"strings"
)

// SequenceIntent 描述一次开始或后续动作。开始时选择固定提交，后续动作不允许重新选择目标。
type SequenceIntent struct {
	Action   string `json:"action"`
	Kind     string `json:"kind"`
	Target   string `json:"target,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Mainline int    `json:"mainline,omitempty"`
}

// SequenceState 是瞬时事实。Blocked 表示存在不能在界面安全处理的复杂序列，不允许退化为启动另一次操作。
type SequenceState struct {
	Kind      string   `json:"kind"`
	Blocked   string   `json:"blocked,omitempty"`
	Head      string   `json:"head"`
	Branch    string   `json:"branch"`
	Original  string   `json:"original,omitempty"`
	Target    string   `json:"target,omitempty"`
	Conflicts []string `json:"conflicts"`
	Unstaged  int      `json:"unstaged"`
	Untracked int      `json:"untracked"`
	Staged    int      `json:"staged"`
}

// Check 接收 in（用户意图），返回允许执行或阻断的原因。检查基于真实动作和目标，不依赖界面按钮是否可见。
func (s SequenceState) Check(in SequenceIntent) error {
	if s.Blocked != "" {
		return errors.New(s.Blocked)
	}
	if s.Head == "" {
		return errors.New("请先创建初始提交")
	}
	switch in.Kind {
	case "merge", "rebase", "cherry-pick", "revert":
	default:
		return errors.New("未知的 Git 操作")
	}
	if in.Action == "start" {
		if s.Kind != "" {
			return errors.New("已有操作进行中，请先结束当前操作")
		}
		if s.Branch == "" || s.Staged+s.Unstaged+s.Untracked+len(s.Conflicts) > 0 {
			return errors.New("请切换到本地分支并提交或储藏全部改动")
		}
		if len(in.Target) != len(s.Head) || strings.Trim(in.Target, "0123456789abcdef") != "" {
			return errors.New("请选择完整目标提交号")
		}
		if in.Target == s.Head && in.Kind != "revert" {
			return errors.New("目标就是当前提交")
		}
		if in.Mainline < 0 || in.Mainline != 0 && (in.Kind == "merge" || in.Kind == "rebase") {
			return errors.New("当前操作不能指定该主线父提交")
		}
		return nil
	}
	if in.Kind != s.Kind || in.Target != "" || in.Ref != "" || in.Mainline != 0 {
		return errors.New("操作类型或目标已改变，请刷新实际进度")
	}
	if s.Untracked != 0 {
		return errors.New("请先移开未跟踪文件，避免后续步骤覆盖工作区内容")
	}
	switch in.Action {
	case "continue":
		if len(s.Conflicts) != 0 {
			return errors.New("请先逐个解决冲突并暂存")
		}
		if s.Unstaged != 0 {
			return errors.New("仍有未暂存改动，请先核对后再继续")
		}
	case "skip":
		if s.Kind == "merge" {
			return errors.New("合并不能跳过，请继续或中止")
		}
	case "abort":
	default:
		return errors.New("请选择继续、中止或可用的跳过操作")
	}
	return nil
}

// Controls 无参数，返回按当前事实可以预览的后续动作。没有活动序列或特殊格式不支持时返回空列表，无错误。
func (s SequenceState) Controls() []string {
	controls := []string{}
	for _, action := range []string{"continue", "skip", "abort"} {
		if s.Check(SequenceIntent{Kind: s.Kind, Action: action}) == nil {
			controls = append(controls, action)
		}
	}
	return controls
}

// ValidateMainline 接收 parents（目标提交的父提交个数），返回选择的主线是否合法。
// 普通提交没有主线歧义，合并提交只有在明确指定相对哪个父提交取差异后才能摘取或反做。
func (in SequenceIntent) ValidateMainline(parents int) error {
	if in.Kind != "cherry-pick" && in.Kind != "revert" {
		return nil
	}
	if parents > 1 && (in.Mainline < 1 || in.Mainline > parents) {
		return errors.New("目标是合并提交，请按父提交顺序指定有效主线编号")
	}
	if parents <= 1 && in.Mainline != 0 {
		return errors.New("普通提交不需要主线编号")
	}
	return nil
}
