// 跨题补弱只读取事实。覆盖同题重开、同秒复测、重复关联、多错因拆分和撤回后的重新归组。
package domain

import (
	"reflect"
	"slices"
	"testing"
)

// TestMistakeGroups 接收测试上下文 t，无返回值。跨场景误合并、旧回执关闭新失败或乱序影响分组时报告失败。
func TestMistakeGroups(t *testing.T) {
	first := AttemptFact{ID: "a", Slug: "one", At: 10, Grade: "hard", Assessment: &Assessment{
		Causes: []Cause{{ID: "cause", Seq: 1, Kind: "边界", More: []string{"概念"}}},
		Run:    &Verification{At: 10, Version: "first", Result: "failed", Samples: 1},
	}}
	pass := AttemptFact{ID: "b", Slug: "one", At: 30, Grade: "good", Retest: true, Assessment: &Assessment{Run: &Verification{At: 20, Version: "second", Result: "passed", Samples: 1}}}
	later := AttemptFact{ID: "c", Slug: "one", At: 20, Grade: "again"}
	other := AttemptFact{ID: "d", Slug: "two", At: 12, Grade: "hard", Assessment: first.Assessment}
	facts := []AttemptFact{pass, first, later, first, other, {ID: "future", Slug: "two", At: 32, Grade: "again"}}
	// link 接收提交号、作答号与场景，生成只用于重放的证据值。无需访问数据库或校验传输格式。
	link := func(id, ref, scene string) Evidence {
		return Evidence{ID: id, Root: id, Seq: 1, At: 15, Ref: ref, Concept: "C", Scene: scene, Kind: "code"}
	}
	history := []Evidence{link("1", "a", "Go"), link("2", "a", "Go"), link("3", "d", "Go"), link("4", "d", "Redis"), link("5", "c", "Go")}
	items := Mistakes(facts, 30)
	idx := GroupMistakes(items, DrillBoard{}, history, 30)
	if len(idx.Entries) != 3 || idx.Entries["code:a"].Resolution != "b" || idx.Entries["code:c"].Resolution != "" {
		t.Fatal("同秒运行或重复提交扭曲了复测结论", idx)
	}
	if len(idx.Groups) != 5 {
		t.Fatal("单次多因与重复证据计数异常", idx.Groups)
	}
	for _, g := range idx.Groups {
		if g.Scene == "Go" && g.Cause != "" && (g.First != 10 || g.Last != 12 || g.Questions != 2 || g.Open != 1 || !slices.Equal(g.History, []string{"code:d", "code:a"})) {
			t.Fatal("已解决的失败应当留在原分组", g)
		}
	}
	slices.Reverse(facts)
	slices.Reverse(history)
	if !reflect.DeepEqual(idx, GroupMistakes(Mistakes(facts, 30), DrillBoard{}, history, 30)) {
		t.Fatal("乱序导致组或组内顺序漂移")
	}
	history = append(history, Evidence{ID: "6", Root: "5", Seq: 2, At: 25, Kind: "withdraw", Parents: []string{"5"}, Concept: "C", Scene: "Go"})
	idx = GroupMistakes(items, DrillBoard{}, history, 30)
	for _, g := range idx.Groups {
		if slices.Contains(g.History, "code:c") && (g.Concept != "" || g.Scene != "") {
			t.Fatal("已撤回证据仍参与分组", g)
		}
	}
	if len(idx.Entries) != 3 {
		t.Fatal("撤回关联误删作答", idx)
	}
}

// TestCheckRetryGroup 接收测试上下文 t，无返回值。已选次因失效、试卷未交、题目换版或场景变更时仍允许开卷则失败。
func TestCheckRetryGroup(t *testing.T) {
	s := &Submission{ID: "a", Concept: "c", Scene: "Go", Question: ExerciseVersion{ID: "version"}, Status: "failed", Attribution: Attribution{Kinds: []string{"边界", "概念"}}}
	board := DrillBoard{Attempts: map[string]*Submission{"a": s}, Sessions: []DrillState{{Set: &DrillSet{Mode: "strict"}, Results: []string{"a"}}}}
	cmd := DrillCommand{Action: "start", Set: &DrillSet{Mode: "retest", Concept: "c", Scene: "Go", Items: []string{"version"}, Retry: []string{"a"}}}
	if err := board.CheckRetryGroup(cmd, "概念"); err != nil {
		t.Fatal(err)
	}
	if board.CheckRetryGroup(cmd, "思路") == nil || board.CheckRetryGroup(cmd, "") == nil {
		t.Fatal("接受了已失效的组")
	}
	s.Scene = "Redis"
	if board.CheckRetryGroup(cmd, "概念") == nil {
		t.Fatal("混入其他场景")
	}
	s.Scene = "Go"
	s.Question.ID = "another"
	if board.CheckRetryGroup(cmd, "概念") == nil {
		t.Fatal("替换了试题版本")
	}
	s.Question.ID = "version"
	board.Sessions[0].Current = &s.Question
	if board.CheckRetryGroup(cmd, "概念") == nil {
		t.Fatal("允许未交卷来源")
	}
}
