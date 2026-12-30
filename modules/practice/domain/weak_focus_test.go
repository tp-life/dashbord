// 薄弱点的建议和开卷必须指向同一次作答。使用内存快照模拟并发作答与过期建议，无需账号或外部服务。
package domain

import (
	"slices"
	"testing"
)

// TestAttentionKeepsSource 接收测试上下文 t，无返回值。同秒申诉和答错以申诉优先，若误配到失败作答则测试失败。
func TestAttentionKeepsSource(t *testing.T) {
	m := Mastery{Cases: []EvidenceCase{
		{Entry: Evidence{Kind: "quiz", Ref: "q"}, Status: "failed", Version: "v", At: 10},
		{Entry: Evidence{Kind: "retell", Ref: "r"}, Status: "appeal", At: 10},
	}}
	if tip := EvidenceTip(m.Attention(), "c", "知识点", "Go"); tip.Training || tip.Attempt != "" {
		t.Fatal(tip)
	}
	m.Cases = m.Cases[:1]
	tip := EvidenceTip(m.Attention(), "c", "知识点", "Go")
	if !tip.Training || tip.Attempt != "q" {
		t.Fatal(tip)
	}
	ctx := AdviceContext{Evidence: []AdviceTip{tip}}
	ctx.CheckEvidenceTips()
	if ctx.Evidence[0].Training || ctx.Evidence[0].Attempt != "" {
		t.Fatal("来源已不可用")
	}
}

// TestWeakFocus 接收测试上下文 t，无返回值。验证题目、知识点、场景、归因及复测进度的共同约束，任何越界均失败。
func TestWeakFocus(t *testing.T) {
	board := DrillBoard{Attempts: map[string]*Submission{}}
	s := DrillState{Set: &DrillSet{Mode: "strict"}}
	for i, id := range []string{"first", "same", "other", "later", "different", "otherScene", "diagnose", "done", "unavailable"} {
		board.Attempts[id] = &Submission{ID: id, At: int64(i), Status: "failed", Concept: "c", Scene: "Go",
			Question: ExerciseVersion{ID: id}, Attribution: Attribution{Kinds: []string{"边界"}}}
		if id != "unavailable" {
			s.Results = append(s.Results, id)
		}
	}
	board.Sessions = []DrillState{s}
	board.Attempts["first"].Attribution.Kinds = []string{"思路", "边界"}
	board.Attempts["same"].Question.ID = "first"
	board.Attempts["later"].Question.ID = "other"
	board.Attempts["later"].Status = "assisted"
	board.Attempts["different"].Concept = "d"
	board.Attempts["otherScene"].Scene = "其他场景"
	board.Attempts["diagnose"].Diagnostic = true
	board.Attempts["done"].Resolved = true
	if board.FocusWeakness("diagnose") != nil || board.FocusWeakness("unavailable") != nil || board.FocusWeakness("missing") != nil {
		t.Fatal("错误开放作答")
	}
	if f := board.FocusWeakness("first"); f == nil || len(f.Choices) != 2 || !slices.Equal(f.Choices[0].IDs, []string{"first"}) || !slices.Equal(f.Choices[1].IDs, []string{"first", "later"}) {
		t.Fatal(f)
	}
	board.Sessions = append(board.Sessions, DrillState{Head: "active", Current: &ExerciseVersion{}, Set: &DrillSet{Mode: "retest", Retry: []string{"first"}}})
	if f := board.FocusWeakness("first"); f == nil || len(f.Choices) > 0 || !slices.Equal(f.Active, []string{"active"}) {
		t.Fatal(f)
	}
	board.Attempts["first"].Resolved = true
	if f := board.FocusWeakness("first"); f == nil || len(f.Active)+len(f.Choices) != 0 {
		t.Fatal(f)
	}
	board.Incomplete = true
	if board.FocusWeakness("first") != nil {
		t.Fatal("同步中不应预选")
	}
}
