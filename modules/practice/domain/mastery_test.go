// 掌握度回放测试只使用领域事实。固定时钟与操作编号，使逆序、重复和分支重放可以逐字段比较。
package domain

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMasteryReplay 接收测试上下文 t，依次验证等级、跨场景共享、迟到来源与降级，无返回值，结论错误时立即失败。
func TestMasteryReplay(t *testing.T) {
	const day = 86400
	now := time.Unix(50*day, 0)
	// event 接收序号、来源类型和发生日，返回拥有独立标识的根记录，无外部错误。
	event := func(i int, kind string, d int64) Evidence {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		return Evidence{ID: id, Root: id, Kind: kind, Seq: 1, Concept: "channel", Scene: "Go", At: d * day}
	}
	// review 接收原提交和操作编号，生成逐项通过的复核。量表不完整时由下方格式校验拦截。
	review := func(root Evidence, i int) Evidence {
		e := event(i, "review", root.At/day+1)
		e.Seq, e.Root, e.Parents = 2, root.ID, []string{root.ID}
		e.Rubric = &Rubric{Reviewer: "同伴", Reference: "关闭规则"}
		for range rubricSize(root.Kind) {
			e.Rubric.Scores = append(e.Rubric.Scores, 2)
			e.Rubric.Feedback = append(e.Rubric.Feedback, Feedback{"退出正确", "无", "谁关闭", "发送方", "再测取消"})
		}
		return e
	}
	// attempt 接收题目标识和练习日，返回一条含题面用例且独立通过的作答，无错误。
	attempt := func(slug string, d int64) AttemptFact {
		return AttemptFact{ID: slug, Slug: slug, Grade: "good", At: d * day, Assessment: &Assessment{Raw: "good", Run: &Verification{At: d * day, Result: "passed", Version: strings.Repeat("a", 64), Total: 1, Passed: 1, Samples: 1}}}
	}
	first, other := attempt("close", 5), attempt("cancel", 7)
	facts := IndexTraining([]AttemptFact{first, other}, []RecallFact{{ID: "card", Grade: "good", At: day}})
	var events []Evidence
	// check 接收预期等级，比较正常和反向重复合入结果，返回最终投影。不收敛或等级异常时中止。
	check := func(want int) Mastery {
		t.Helper()
		for _, e := range events {
			if err := e.Validate(); err != nil {
				t.Fatal(err)
			}
		}
		m := EvaluateMastery(events, facts, "Go", now)
		reversed := slices.Clone(events)
		slices.Reverse(reversed)
		if m.Level != want || !reflect.DeepEqual(m, EvaluateMastery(append(reversed, events...), facts, "Go", now)) {
			t.Fatalf("期望等级 %d，实际 %+v", want, m)
		}
		// 每个结论必须恰好对应一个可见等级。未满足项可以保留已具备的前置证据，始终需要给出具体缺口。
		steps := m.Steps()
		if len(steps) != 5 {
			t.Fatalf("缺少逐级依据 %+v", steps)
		}
		for i, step := range steps {
			if step.Level != i+1 || step.Earned != (len(step.Missing) == 0) || step.Earned != slices.Contains(m.Reasons, step.Reason) {
				t.Fatalf("依据与摘要不一致 %+v", step)
			}
		}
		return m
	}
	check(0)
	recall := event(1, "recall", 1)
	recall.Ref = "card"
	events = append(events, recall)
	if check(1).Memory.Passed != 1 {
		t.Fatal("卡片回忆未只计入记忆")
	}
	explain := event(2, "explain", 2)
	explain.Body, explain.Shared = "由发送方关闭", true
	events = append(events, explain)
	check(1)
	events = append(events, review(explain, 3))
	check(2)
	code := event(4, "code", 5)
	code.Ref = first.ID
	events = append(events, code)
	check(3)
	novel := event(5, "code", 7)
	novel.Ref, novel.Novel = other.ID, true
	duplicate := event(6, "code", 8)
	duplicate.Ref = first.ID
	events = append(events, novel, duplicate)
	if check(4).Application.Passed != 2 {
		t.Fatal("重复关联重复计分")
	}
	// 同一批证据仅在对应场景、有效期间进入已掌握列。过期后提示复测，保留历史等级。
	route := Goal{Subject: "Go", Nodes: []Node{{ID: "n", ConceptID: "channel"}}}
	fresh := time.Unix(9*day, 0)
	if row := route.RouteBoard(nil, events, facts, fresh)["n"]; row.Column != "mastered" || row.Level != 4 {
		t.Fatal(row)
	}
	if row := route.RouteBoard(nil, events, facts, now)["n"]; row.Column != "review" || row.Level != 4 {
		t.Fatal(row)
	}
	route.Subject = "运维"
	if row := route.RouteBoard(nil, events, facts, fresh)["n"]; row.Column != "learning" || row.Level != 2 {
		t.Fatal(row)
	}
	project := event(7, "project", 9)
	project.Body, project.Tradeoff = "协程池退出", "限制并发以降低内存"
	events = append(events, project, review(project, 8))
	if len(check(5).Alerts) == 0 {
		t.Fatal("长期缺少应用未提示复测")
	}
	steps := check(5).Steps()
	wantRoots := [][]string{{recall.ID}, {explain.ID}, {code.ID}, {code.ID, novel.ID}, {code.ID, novel.ID, explain.ID, project.ID}}
	for i, ids := range wantRoots {
		if !slices.Equal(steps[i].Roots, ids) {
			t.Fatalf("第 %d 级指向错误来源 %+v", i+1, steps[i])
		}
	}
	// 同秒提交无法证明项目在熟练后完成。即使复核确实较晚，也必须保留缺口，不能用审核时间替换提交时间。
	events[6].At = novel.At
	if step := check(4).Steps()[4]; len(step.Roots) != 3 || !strings.Contains(step.Missing[0], "项目") {
		t.Fatal(step)
	}
	events[6].At = project.At
	if m := EvaluateMastery(events, facts, "服务排障", now); m.Level != 2 || m.Memory.Passed != 0 || m.Application.Passed != 0 {
		t.Fatal("泄漏了其他场景的成绩")
	}
	events[1].Assisted = true
	if path := check(4).Steps(); path[1].Earned || !path[2].Earned || !path[3].Earned || !slices.Equal(path[4].Roots, []string{code.ID, novel.ID, project.ID}) {
		t.Fatal("辅助讲解误计入精通，或抹掉独立应用", path)
	}
	events[1].Assisted = false
	earlier := attempt("cancel", 3)
	earlier.ID = "曾经尝试"
	facts = IndexTraining([]AttemptFact{first, earlier, other}, nil)
	if step := check(3).Steps()[3]; !strings.Contains(step.Missing[0], "更早作答") {
		t.Fatal(step)
	}
	other.Hints = 1
	facts = IndexTraining([]AttemptFact{first, other}, nil)
	check(3)
	other.Hints = 0
	other.At = first.At + 5
	other.Assessment.Run.At = other.At
	facts = IndexTraining([]AttemptFact{first, other}, nil)
	if step := check(3).Steps()[3]; !strings.Contains(step.Missing[0], "UTC") {
		t.Fatal(step)
	}
	facts = IndexTraining(nil, nil)
	check(2)
	events[1].Shared = false
	if EvaluateMastery(events, facts, "服务排障", now).Level != 0 {
		t.Fatal("未授权共享仍能产生等级")
	}
}

// TestMasteryWithdrawal 接收测试上下文 t，无返回值。离线撤回在父项迟到及并发复核场景下必须持续生效。
func TestMasteryWithdrawal(t *testing.T) {
	root := Evidence{ID: "a", Root: "a", Seq: 1, Kind: "explain", At: 1}
	opinion := Evidence{ID: "b", Root: "a", Parents: []string{"a"}, Seq: 2, Kind: "review", At: 2, Rubric: &Rubric{Scores: []int{2, 2, 2, 2}}}
	appeal := Evidence{ID: "c", Root: "a", Parents: []string{"b"}, Seq: 3, Kind: "appeal", At: 3}
	withdraw := Evidence{ID: "d", Root: "a", Parents: []string{"a"}, Seq: 2, Kind: "withdraw", At: 4}
	if EvidenceCases([]Evidence{appeal, root})[0].Status != "incomplete" {
		t.Fatal("缺失父项却已判定")
	}
	if EvidenceCases([]Evidence{appeal, root, opinion})[0].Status != "appeal" {
		t.Fatal("申诉错误覆盖")
	}
	// 重放时保留冲突和申诉的可读历史，但不能拿先到的一份通过意见作为当前判据。撤回连活动层也要移除。
	rival := opinion
	rival.ID = "e"
	for _, events := range [][]Evidence{{root, opinion, rival}, {appeal, root, opinion}, {appeal, withdraw, root, opinion}} {
		steps := EvaluateMastery(events, TrainingFacts{}, "", time.Unix(10, 0)).Steps()
		if steps[1].Earned || len(steps[1].Roots) != 0 || steps[0].Earned != (len(events) == 3) {
			t.Fatal(steps)
		}
	}
	c := EvidenceCases([]Evidence{appeal, withdraw, root, opinion})[0]
	if c.Status != "withdrawn" {
		t.Fatal("撤回被复核覆盖")
	}
}
