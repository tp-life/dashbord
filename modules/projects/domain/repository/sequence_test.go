// 序列决策只使用本机状态的值对象，避免让浏览器提交的动作绕过工作树保护。
package repository

import (
	"slices"
	"strings"
	"testing"
)

// TestSequenceControls 接收 t（领域用例上下文），无返回值。错误显示下一步、允许串用目标或跳过合并时失败。
func TestSequenceControls(t *testing.T) {
	state := SequenceState{Head: strings.Repeat("a", 40), Branch: "main"}
	intent := SequenceIntent{Kind: "merge", Action: "start", Target: strings.Repeat("b", 40)}
	if err := state.Check(intent); err != nil {
		t.Fatal(err)
	}
	state.Kind = "merge"
	state.Conflicts = []string{"one"}
	if state.Check(intent) == nil || !slices.Equal(state.Controls(), []string{"abort"}) {
		t.Fatal("合并冲突不应继续、跳过或重新开始")
	}
	state.Kind = "rebase"
	if !slices.Equal(state.Controls(), []string{"skip", "abort"}) {
		t.Fatal(state.Controls())
	}
	state.Conflicts = nil
	state.Staged = 1
	if !slices.Contains(state.Controls(), "continue") {
		t.Fatal("已暂存的解决结果无法继续")
	}
	intent.Action = "continue"
	intent.Kind = "rebase"
	if state.Check(intent) == nil {
		t.Fatal("后续步骤复用了启动目标")
	}
	state.Blocked = "复杂交互步骤"
	if len(state.Controls()) != 0 {
		t.Fatal("允许界面接管复杂变基")
	}
	intent = SequenceIntent{Kind: "cherry-pick"}
	if intent.ValidateMainline(2) == nil {
		t.Fatal("合并提交未选择父提交")
	}
	intent.Mainline = 2
	if intent.ValidateMainline(2) != nil || intent.ValidateMainline(1) == nil {
		t.Fatal("主线选择错误")
	}
}
