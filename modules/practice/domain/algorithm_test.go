// 算法专题的首练投影从训练事件重算，测试只用内存快照，避免系统时钟和事件到达顺序影响结果。
package domain

import (
	"slices"
	"testing"
	"time"
)

// TestAlgorithmFirstSubmission 接收测试上下文 t（*testing.T），无返回值。交卷越界、重练冒充首练或辅助记录生成凭据时报告失败。
func TestAlgorithmFirstSubmission(t *testing.T) {
	seed := algorithmSets()[0].questions[0]
	open := DrillEvent{DrillCommand: DrillCommand{ID: "open", Action: "start", Set: &DrillSet{Mode: "strict", Items: []string{seed.ID}}}, At: 1}
	first := &Submission{ID: "a", At: 2, Session: open.ID, Question: ExerciseVersion{ID: seed.ID}, Status: "passed", Grade: "good"}
	later := *first
	later.ID = "b"
	b := DrillBoard{Events: map[string]DrillEvent{open.ID: open, seed.ID: seed}, Attempts: map[string]*Submission{"a": first, "b": &later}, Sessions: []DrillState{{At: 3, Results: []string{"b"}}, {At: 5, Results: []string{"a"}, Current: &ExerciseVersion{}}}}
	// check 接收观察秒数（int64）、已交数量（int）和预期首练号（字符串列表），无返回值。失败时打印对应快照。
	check := func(at int64, count int, ids ...string) {
		t.Helper()
		p := b.AlgorithmPools(time.Unix(at, 0))[0]
		if slices.Contains(p.Fresh, seed.ID) || p.Completed != count || p.Independent != len(ids) || !slices.Equal(p.Proofs, ids) {
			t.Fatalf("时刻 %d 首练统计不符，期望交卷 %d、凭据 %v，得到 %+v", at, count, ids, p)
		}
	}
	// 同秒分叉的另一支先交卷也不能替代首份作答。最终交卷后仍按报告时间过滤，提前回看不可见。
	check(6, 0)
	b.Sessions[1].Current = nil
	check(4, 0)
	check(5, 1, "a")
	original := *first
	for _, bad := range []Submission{{Help: 1}, {Previewed: true}, {Retest: true}, {Unsure: true}, {Overtime: true}} {
		bad.ID, bad.Session, bad.At, bad.Question, bad.Grade, bad.Status = original.ID, original.Session, original.At, original.Question, original.Grade, original.Status
		*first = bad
		check(5, 1)
	}
	*first = original
	first.Status = "failed"
	check(5, 1)
	*first = original
	first.Diagnostic = true
	check(5, 0)
	*first = original
	b.Incomplete = true
	check(5, 0)
}
