// 点评领域约束的纯内存检查。模型意见不具有正式证据的字段和确认能力。
package domain

import (
	"testing"
	"time"
)

// TestTutorFeedbackShape 接收测试上下文 t，无返回值。核对候选数量、引用真实性和四、六维量表，出现误接收或误拒绝时失败。
func TestTutorFeedbackShape(t *testing.T) {
	v := TutorFeedback{Basis: "空数组", Doubt: "未见实现", Next: "测试空数组", Causes: []string{"边界", "思路"}}
	if !v.Valid("cause", "没有考虑空数组") || v.Valid("cause", "我未考虑空值") {
		t.Fatal("错因依据校验错误")
	}
	v.Causes = []string{"边界", "边界"}
	if v.Valid("cause", "空数组") {
		t.Fatal("重复候选")
	}
	v.Causes = nil
	for _, d := range tutorDimensions {
		v.Points = append(v.Points, TutorPoint{Dimension: d, Verdict: "材料不足", Feedback: Feedback{Strength: "明确输入", Gap: "未考虑边界", Question: "空数组呢", Answer: "单独判断", Next: "补充测试"}})
		if v.Valid("critique", "空数组") != (len(v.Points) == 4) || v.Valid("project_review", "空数组") != (len(v.Points) == 6) {
			t.Fatal("量表维度不符", d)
		}
	}
	v.Points[1].Verdict = "自动通过"
	if v.Valid("project_review", "空数组") {
		t.Fatal("不应接受未知结论")
	}
}

// TestTutorFeedbackSource 接收测试上下文 t，无返回值。检查考试限制、并发修订和撤回阻断，原始来源不发生写入。
func TestTutorFeedbackSource(t *testing.T) {
	now := time.Unix(200, 0)
	board := DrillBoard{Sessions: []DrillState{{Results: []string{"a"}, Set: &DrillSet{Mode: "strict"}}}, Attempts: map[string]*Submission{"a": {ID: "a", At: 100, CauseHead: "b"}}}
	src := TutorSource{Kind: "drill", ID: "a", Heads: []string{"a"}}
	if src.Check(now, board, nil, nil) == nil {
		t.Fatal("过期归因")
	}
	src.Heads = []string{"b"}
	if err := src.Check(now, board, nil, nil); err != nil {
		t.Fatal(err)
	}
	board.Sessions = append(board.Sessions, DrillState{Set: &DrillSet{Mode: "exam"}, Deadline: 300, Current: &ExerciseVersion{}})
	if src.Check(now, board, nil, nil) == nil {
		t.Fatal("考试中点评")
	}
	e := TutorSource{Kind: "explain", ID: "q", Heads: []string{"q"}}
	events := []Evidence{{Root: "q", ID: "q", Kind: "explain", At: 50, Seq: 1, Body: "解释"}}
	if err := e.Check(now, DrillBoard{}, events, nil); err != nil {
		t.Fatal(err)
	}
	events = append(events, Evidence{Root: "q", ID: "r", Kind: "withdraw", At: 60, Seq: 2, Parents: []string{"q"}})
	e.Heads = []string{"r"}
	if e.Check(now, DrillBoard{}, events, nil) == nil {
		t.Fatal("证据撤回后点评")
	}
}
