// 诊断建议在固定的时间与训练分支下计算。测试检查可采纳条件，不创建任何正式掌握度证据。
package domain

import (
	"testing"
	"time"
)

// TestStartingPoints 接收测试上下文 t，核对独立客观题、时钟、未交卷和分支边界，无返回值，违规推荐时立即失败。
func TestStartingPoints(t *testing.T) {
	now := time.Unix(20, 0)
	s := &Submission{Session: "s", Diagnostic: true, At: 10, Question: ExerciseVersion{Exercise: Exercise{Kind: "judge"}}, Status: "passed"}
	written := &Submission{Session: "s", Diagnostic: true, At: 11, Question: ExerciseVersion{Exercise: Exercise{Kind: "teach"}}, Status: "pending"}
	done := DrillState{Head: "b", At: 11, Session: "s", Set: &DrillSet{Mode: "diagnose", Items: []string{"x", "y"}}, Results: []string{"a", "b"}}
	b := DrillBoard{Sessions: []DrillState{done}, Attempts: map[string]*Submission{"a": s, "b": written}}
	// check 接收期望的起点代码字符串，返回唯一一条摘要。主观题误计为独立客观成绩或出现多余记录时中止。
	check := func(want string) StartingPoint {
		t.Helper()
		rows := b.StartingPoints(now)
		if len(rows) != 1 || rows[0].Suggestion != want || rows[0].Subjective != 1 || rows[0].Reason == "" {
			t.Fatal(rows)
		}
		return rows[0]
	}
	if check("familiar").Correct != 1 {
		t.Fatal("独立正确数错误")
	}
	s.Status = "failed"
	if check("beginner").Missed != 1 {
		t.Fatal("错误数丢失")
	}
	s.Unsure = true
	if check("").Excluded != 1 {
		t.Fatal("自报不确定计入独立测试")
	}
	s.Unsure = false
	s.At = 21
	check("")
	s.At = 10
	b.Incomplete = true
	check("")
	b.Incomplete = false
	pending := done
	pending.Head = "c"
	pending.Current = &s.Question
	b.Sessions = append(b.Sessions, pending)
	check("")
	b.Sessions = b.Sessions[1:]
	if len(b.StartingPoints(now)) != 0 {
		t.Fatal("未交卷应隐藏")
	}
	done.Set.Mode = "strict"
	b.Sessions = []DrillState{done}
	if len(b.StartingPoints(now)) != 0 {
		t.Fatal("普通训练误作起点诊断")
	}
}
