// 从既有单选归因升级到多选，核对离线分叉、合并、撤销、复测和抽查资格不改变原始成绩。
package domain

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestCauseBranches 接收测试上下文 t，无返回值。分类被覆盖、操作号重用、旧许可错误沿用或撤销复活时失败。
func TestCauseBranches(t *testing.T) {
	a, b, c, d, e := strings.Repeat("a", 36), strings.Repeat("b", 36), strings.Repeat("c", 36), strings.Repeat("d", 36), strings.Repeat("e", 36)
	old := &Assessment{Raw: "hard", Causes: []Cause{{ID: a, Kind: "思路", Seq: 1}, {ID: b, Kind: "边界", Seq: 2}}}
	if !slices.Equal(old.CurrentCauses().Heads, []string{b}) {
		t.Fatal("旧单选历史被当作并发分支")
	}
	left, err := old.ReviseCauses(c, "实现", []string{"性能"}, []string{b})
	if err != nil {
		t.Fatal(err)
	}
	right, err := old.ReviseCauses(d, "表达", nil, []string{b})
	if err != nil {
		t.Fatal(err)
	}
	combined, err := MergeAssessment(left, right)
	if err != nil {
		t.Fatal(err)
	}
	reverse, err := MergeAssessment(right, left)
	if err != nil || !reflect.DeepEqual(combined, reverse) {
		t.Fatal("合并顺序改变了结果", err)
	}
	now := time.Unix(100, 0)
	fact := AttemptFact{ID: a, Slug: "example", At: 10, Grade: "hard", Assessment: combined}
	src := TutorSource{Kind: "algorithm", ID: a, Heads: []string{d}}
	if src.Check(now, DrillBoard{}, nil, &fact) == nil {
		t.Fatal("主因未变时遗漏并发修订")
	}
	src.Heads = []string{d, c}
	if err = src.Check(now, DrillBoard{}, nil, &fact); err != nil {
		t.Fatal(err)
	}
	mistakes := Mistakes([]AttemptFact{fact}, now.Unix())
	if len(mistakes) != 1 || mistakes[0].Count != 1 || !slices.Equal(mistakes[0].Attribution.Kinds, []string{"表达", "实现", "性能"}) {
		t.Fatal("错误统计", mistakes)
	}
	for _, more := range [][]string{{"表达"}, {"边界", "边界"}, {"未知"}} {
		if _, err := combined.ReviseCauses(e, "表达", more, src.Heads); err == nil {
			t.Fatal("接受了非法次因", more)
		}
	}
	cleared, err := combined.ReviseCauses(e, "", nil, src.Heads)
	if err != nil {
		t.Fatal(err)
	}
	again, err := MergeAssessment(cleared, left)
	if err != nil || len(again.CurrentCauses().Kinds) != 0 || len(again.Causes) != 5 {
		t.Fatal("重放旧端使撤销失效", err)
	}
	if _, err = cleared.ReviseCauses(e, "粗心", nil, src.Heads); err == nil {
		t.Fatal("同号不同内容重复提交")
	}
}

// TestSpotPoolScope 接收测试上下文 t，无返回值。跨场景借成绩、未完成、待复核、已修订或重新失败的题目入选均中止测试。
func TestSpotPoolScope(t *testing.T) {
	b := DrillBoard{Attempts: map[string]*Submission{}}
	var finished DrillState
	for _, id := range []string{"ok", "pending", "reopened", "old", "diagnose", "running", "review"} {
		q := ExerciseVersion{ID: id}
		if id != "old" {
			b.Catalog = append(b.Catalog, q)
		}
		b.Attempts[id] = &Submission{ID: id, Question: q, Status: "passed", Diagnostic: id == "diagnose", Scene: "生产"}
		finished.Results = append(finished.Results, id)
	}
	b.Attempts["pending"].Status = "pending"
	b.Attempts["review"].Status = "appeal"
	b.Attempts["fail"] = &Submission{ID: "fail", Question: ExerciseVersion{ID: "reopened"}, Scene: "生产", Status: "failed"}
	finished.Results = append(finished.Results, "fail")
	b.Sessions = []DrillState{finished, {Current: &ExerciseVersion{ID: "running"}, Set: &DrillSet{Items: []string{"running"}}}}
	pools := b.SpotPools()
	if len(pools) != 1 || !slices.Equal(pools[0].Items, []string{"ok"}) {
		t.Fatal("抽查资格异常", pools)
	}
	if b.CheckSpot(DrillSet{Items: []string{"ok"}, Scene: "其他"}) == nil {
		t.Fatal("跨场景取得资格")
	}
	b.Incomplete = true
	if len(b.SpotPools()) != 0 {
		t.Fatal("缺失事件时仍然推荐")
	}
}
