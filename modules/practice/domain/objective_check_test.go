// 用固定题目版本核对作答时判分与交卷后解释。测试不连接外部服务，复测和成绩都从当前领域事实构造。
package domain

import "testing"

// TestObjectiveCheck 接收测试上下文 t，校验差集、等价答案、辅助限制和主观题边界，无返回值，判据不一致时报告失败。
func TestObjectiveCheck(t *testing.T) {
	for _, tc := range []struct {
		kind, key, answer, status, grade, expected, extra string
		index, help, limits                               int
	}{
		{"multi", "ACE", "BCE", "failed", "again", "A", "B", 0, 1, 2},
		{"single", "B", "B", "assisted", "again", "", "", 0, 2, 1},
		{"judge", "对", "对", "passed", "easy", "", "", 0, 0, 0},
		{"blank", "Channel\n chan  int ", "  chan  int ", "passed", "easy", "", "", 2, 0, 0},
		{"blank", "Channel\n chan  int ", "chan int", "failed", "again", "", "", 0, 0, 1},
		{"blank", "Channel", "channel", "failed", "again", "", "", 0, 0, 1},
	} {
		s := Submission{Question: ExerciseVersion{Exercise: Exercise{Kind: tc.kind, Key: tc.key}}, Answer: tc.answer, Raw: "easy", Help: tc.help}
		s.score()
		check := s.objectiveCheck()
		if check == nil || check.Matched != (tc.status != "failed") || s.Status != tc.status || s.Grade != tc.grade || check.Grade != s.Grade || check.Raw != s.Raw || check.Expected != tc.expected || check.Extra != tc.extra || check.Accepted != tc.index || len(check.Limits) != tc.limits {
			t.Errorf("原评分与核对不符 %+v %+v", s, check)
		}
	}
	s := Submission{Question: ExerciseVersion{Exercise: Exercise{Kind: "teach", Key: "参考"}}, Answer: "参考"}
	if s.objectiveCheck() != nil {
		t.Fatal("主观题不能按参考文本判分")
	}
}

// TestObjectiveDisclosure 接收测试上下文 t，无返回值。未交卷和依赖缺失时不得附加判据，已解决时保留原判分，越界即失败。
func TestObjectiveDisclosure(t *testing.T) {
	q := ExerciseVersion{ID: "q", Exercise: Exercise{Kind: "single", Key: "B"}}
	s := &Submission{ID: "a", Question: q, Answer: "A", Concept: "c", Scene: "Go", Raw: "good"}
	s.score()
	b := DrillBoard{Attempts: map[string]*Submission{"a": s}, Sessions: []DrillState{{Current: &q, Results: []string{"a"}, Set: &DrillSet{}}}}
	m := Mastery{Cases: []EvidenceCase{{Entry: Evidence{ID: "a", Ref: "a", Concept: "c", Scene: "Go", Kind: "quiz"}, Version: "q", Status: "failed"}}}
	m.AttachFeedback(b)
	if s.Check != nil || m.Cases[0].RetryOriginal {
		t.Fatal("未交卷提前揭晓")
	}
	b.Sessions[0].Current = nil
	b.Incomplete = true
	m.AttachFeedback(b)
	if s.Check != nil || m.Cases[0].RetryOriginal {
		t.Fatal("缺少记录仍可核对")
	}
	b.Incomplete = false
	m.AttachFeedback(b)
	if !m.Cases[0].RetryOriginal || m.Cases[0].Check == nil || m.Cases[0].Check.Matched {
		t.Fatal(m.Cases)
	}
	s.Resolved = true
	m.AttachFeedback(b)
	if m.Cases[0].RetryOriginal || !m.Cases[0].Resolved || m.Cases[0].Check == nil || m.Cases[0].Check.Grade != "again" {
		t.Fatal("已解决的原题误发复测或丢失历史成绩")
	}
}
