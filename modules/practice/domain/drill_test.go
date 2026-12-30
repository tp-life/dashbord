// 在确定时钟下核对跨端作答、超时边界、量表与归因。领域测试不使用宿主、数据库或其他业务模块。
package domain

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestTimedDrill 接收测试上下文 t，无返回值。验证暂停不会延长截止时间，逾期不能被重新关联成独立通过。
func TestTimedDrill(t *testing.T) {
	rows := ChannelQuestions()[:1]
	base := rows[0].At + 3600
	// add 接收提交时刻 at、操作 cmd 和预期合法标志 ok，返回新投影。格式或预期不符立即失败。
	add := func(at int64, cmd DrillCommand, ok bool) DrillBoard {
		t.Helper()
		board, err := ReplayDrills(rows)
		if err != nil {
			t.Fatal(err)
		}
		cmd.ID = fmt.Sprintf("12345678-abcd-4000-8000-%012d", len(rows))
		if cmd.Action != "start" {
			cmd.Base = board.Sessions[0].Head
		}
		e, err := board.Next(cmd, at)
		if (err == nil) != ok {
			t.Fatal(cmd.Action, err)
		}
		if !ok {
			return board
		}
		rows = append(rows, e)
		reverse := slices.Clone(rows)
		slices.Reverse(reverse)
		board, err = ReplayDrills(reverse)
		if err != nil || board.Incomplete {
			t.Fatal("乱序记录不能重放", err)
		}
		return board
	}
	start := DrillCommand{Action: "start", Set: &DrillSet{Scene: "Go", Mode: "exam", Title: "限时", Minutes: 1, Items: []string{rows[0].ID}}}
	add(base, start, true)
	add(base+2, DrillCommand{Action: "hint", Answer: "A"}, false)
	add(base+3, DrillCommand{Action: "pause", Answer: "B", Raw: "hard", Unsure: true}, true)
	s := add(base+70, DrillCommand{Action: "resume"}, true).Sessions[0]
	if s.Answer != "B" || s.Raw != "hard" || !s.Unsure || s.Deadline != base+60 {
		t.Fatal("中断改变了进度或截止时间", s)
	}
	answer := DrillCommand{Action: "submit", Answer: "B", Raw: "easy"}
	b := add(base+71, answer, true)
	id := rows[len(rows)-1].ID
	if !b.Attempts[id].Overtime || b.Attempts[id].Status != "assisted" || b.Attempts[id].Grade != "hard" {
		t.Fatal("超时仍算独立", b.Attempts[id])
	}
	evidence := Evidence{ID: id, Root: id, Ref: id, Kind: "quiz", Seq: 1, At: base + 71, Scene: "Go", Concept: "c"}
	m := EvaluateMastery([]Evidence{evidence}, TrainingFacts{Drills: b.Attempts}, "Go", time.Unix(base+72, 0))
	if m.Memory.Passed != 0 || m.Cases[0].Status != "assisted" {
		t.Fatal("补关联绕过时限", m)
	}
	add(base+100, start, true)
	b = add(base+160, answer, true)
	if b.Attempts[rows[len(rows)-1].ID].Status != "passed" {
		t.Fatal("截止时刻未接收有效成绩")
	}
}

// TestRetellEvidence 接收测试上下文 t，无返回值。未复核、辅助或申诉中的回答不得通过，缺少量表时立即失败。
func TestRetellEvidence(t *testing.T) {
	q := ChannelQuestions()[3]
	id := "10000000-0000-4000-8000-000000000001"
	other := "10000000-0000-4000-8000-000000000002"
	s := &Submission{ID: id, Question: ExerciseVersion{ID: q.ID, Exercise: *q.Exercise}, At: q.At, Raw: "good", Answer: "由协调者关闭", Concept: "chan", Scene: "Go"}
	s.score()
	facts := TrainingFacts{Drills: map[string]*Submission{id: s}}
	root := Evidence{ID: id, Root: id, Ref: id, Concept: "chan", Scene: "Go", Kind: "retell", At: q.At, Seq: 1}
	now := time.Unix(q.At+30, 0)
	rows := []Evidence{root}
	// check 接收预期状态和掌握级别，无返回值。仅理解维度可以受此量表影响。
	check := func(status string, level int) {
		t.Helper()
		m := EvaluateMastery(rows, facts, "Go", now)
		if len(m.Cases) != 1 || m.Cases[0].Status != status || m.Level != level || m.Application.Passed != 0 || m.Memory.Passed != 0 {
			t.Fatal("量表评级不符", m)
		}
	}
	check("pending", 1)
	rubric := &Rubric{Reviewer: "同伴", Reference: "关闭协议", Scores: []int{2, 2, 2, 2}}
	for range 4 {
		rubric.Feedback = append(rubric.Feedback, Feedback{"合理", "无", "谁关闭", "协调者", "独立复测"})
	}
	review, err := EvidenceCases(rows)[0].Next(Evidence{ID: other, Root: id, Concept: "chan", Scene: "Go", Parents: []string{id}, Kind: "review", Rubric: rubric, At: q.At + 10})
	if err != nil {
		t.Fatal(err)
	}
	rows = append(rows, review)
	check("passed", 2)
	s.Help = 1
	check("assisted", 1)
	s.Help = 0
	appeal, err := EvidenceCases(rows)[0].Next(Evidence{ID: "10000000-0000-4000-8000-000000000003", Root: id, Concept: "chan", Scene: "Go", Parents: []string{other}, Kind: "appeal", Body: "请重新核对", At: q.At + 20})
	if err != nil {
		t.Fatal(err)
	}
	rows = append(rows, appeal)
	check("appeal", 1)
}

// TestDrillWeakness 接收测试上下文 t，无返回值。复测失败再次打开同一错因，未查看参考的独立复测通过后才关闭失败链。
func TestDrillWeakness(t *testing.T) {
	q := ExerciseVersion{ID: "q", Exercise: Exercise{Kind: "multi", Options: []string{"甲", "乙", "丙"}, Key: "AC"}}
	if q.answerOK("AA") || q.answerOK("CA") || q.answerOK("AD") || !q.answerOK("AC") {
		t.Fatal("多选格式校验不正确")
	}
	b := DrillBoard{Attempts: map[string]*Submission{}}
	// record 接收本次与上次操作标识、回答和时间，追加一次客观作答并重建错因列表，返回该组状态，缺少记录立即失败。
	record := func(id, parent, answer string, at int64) DrillWeakness {
		t.Helper()
		s := &Submission{ID: id, Session: id, At: at, Retest: parent != "", RetryOf: parent, Question: q, Answer: answer, Raw: "good", Cause: "粗心"}
		b.Sessions = append(b.Sessions, DrillState{Session: id, At: at, Set: &DrillSet{}, Results: []string{id}})
		s.score()
		b.Attempts[id] = s
		b.ResolveReviews(nil, time.Unix(100, 0))
		w := b.Weaknesses()
		if len(w) != 1 {
			t.Fatal("归集错误", w)
		}
		return w[0]
	}
	record("a", "", "A", 1)
	if w := record("b", "a", "AC", 2); w.State != "已解决" {
		t.Fatal(w)
	}
	if w := record("c", "b", "C", 3); w.State != "待独立复测" || w.First != 1 || w.Last != 3 || len(w.History) != 2 {
		t.Fatal(w)
	}
}
