// 历史保护规则的用例只处理值对象，避免依赖 Git 配置和网络。
package repository

import (
	"strings"
	"testing"
)

// TestHistoryProtection 接收 t（测试上下文），无返回值。重置模式保存范围错误，或高风险状态可绕过核对时失败。
func TestHistoryProtection(t *testing.T) {
	target := strings.Repeat("b", 40)
	state := HistoryState{Head: strings.Repeat("a", 40), Staged: true, Dirty: true}
	for _, action := range []string{"soft", "mixed"} {
		effect, err := (HistoryIntent{Action: action, Target: target}).Plan(state)
		if err != nil || !effect.SaveHead || effect.SaveIndex != (action == "mixed") {
			t.Fatal(action, effect, err)
		}
	}
	for _, in := range []HistoryIntent{
		{Action: "hard", Target: target}, {Action: "mixed", Target: "HEAD~1"}, {Action: "soft", Target: state.Head},
		{Action: "recover", Target: target}, {Action: "amend", Message: " "}, {Action: "commit", Message: "x", Target: target},
	} {
		if _, err := in.Plan(state); err == nil {
			t.Fatal("允许不安全的历史请求", in)
		}
	}
	state.Detached = true
	if _, err := (HistoryIntent{Action: "amend", Message: "x"}).Plan(state); err == nil {
		t.Fatal("允许游离状态重写")
	}
	if effect, err := (HistoryIntent{Action: "recover", Target: state.Head, Branch: "rescue"}).Plan(state); err != nil || effect.SaveHead {
		t.Fatal("游离状态仍应能新建分支", err)
	}
}
