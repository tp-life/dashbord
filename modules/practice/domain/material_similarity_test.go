// 核对比对授权只绑定两份当前书目，来源定位和其他导师请求不应混入提示。
package domain

import (
	"strings"
	"testing"
)

// TestComparisonScope 接收测试上下文 t，无返回值。版本、用途或私密字段发生越界时通过断言报告。
func TestComparisonScope(t *testing.T) {
	a := MaterialState{Material: "first", Heads: []string{"v1"}, Status: "active", Value: MaterialValue{Title: "数据结构", Source: MaterialSource{Path: "private/path"}}}
	b := MaterialState{Material: "second", Heads: []string{"v2"}, Status: "active", Value: MaterialValue{Title: "算法设计"}}
	states := []MaterialState{a, b}
	in := TutorInput{Purpose: "material_compare", Compare: []ComparisonRef{{Material: a.Material, Heads: a.Heads}, {Material: b.Material, Heads: b.Heads}}}
	prompt, err := in.ComparisonPrompt(states)
	if err != nil || !strings.Contains(prompt.User, a.Value.Title) || !strings.Contains(prompt.User, b.Value.Title) || strings.Contains(prompt.User, a.Value.Source.Path) {
		t.Fatalf("比对范围不正确 %v，%s", err, prompt.User)
	}
	in.Passage = &TutorPassage{}
	if _, err = in.ComparisonPrompt(states); err == nil {
		t.Fatal("比对不得夹带原文")
	}
	in.Passage = nil
	states[1].Heads = []string{"v3"}
	if _, err = in.ComparisonPrompt(states); err == nil {
		t.Fatal("改版后应重新确认")
	}
}
