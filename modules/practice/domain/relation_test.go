// 知识关系领域回归。覆盖不同教学顺序、间接约束、回收引用与离线分支，避免把不同来源的知识强制拼成一条路线。
package domain

import (
	"slices"
	"testing"
)

// TestRelationContexts 接收测试上下文 t，无返回值。仅前置受环路限制，串联不同目标、跨过无概念步骤漏检或回收后仍生效时失败。
func TestRelationContexts(t *testing.T) {
	goals := []Projection{
		{ID: "one", Goal: Goal{Nodes: []Node{
			{ID: "1", ConceptID: "a", Concept: "方法"},
			{ID: "2", Requires: []string{"1"}},
			{ID: "3", ConceptID: "b", Concept: "调用", Requires: []string{"2"}},
		}}},
		{ID: "two", Goal: Goal{Nodes: []Node{
			{ID: "1", ConceptID: "b", Concept: "调用"},
			{ID: "2", ConceptID: "c", Concept: "方法", Requires: []string{"1"}},
		}}},
	}
	const id = "00000000-0000-4000-8000-000000000001"
	row := RelationRevision{RelationCommand: RelationCommand{ID: id, Edge: id, Value: RelationValue{From: "b", To: "a"}}, At: 1, Seq: 1}
	// project 接收预期状态，返回投影。引用无效、环路判定或修订格式与预期不符时终止用例。
	project := func(status string) RelationState {
		t.Helper()
		states, err := ProjectRelations(goals, []RelationRevision{row})
		if err != nil || len(states) != 1 || states[0].Status != status {
			t.Fatalf("%s 应为 %s，得到 %+v %v", row.Value.Kind, status, states, err)
		}
		return states[0]
	}
	for _, kind := range []string{"synonym", "category", "implementation", "comparison", "application", "version", "conflict"} {
		row.Value.Kind = kind
		project("active")
	}
	row.Value.Kind = "prerequisite"
	if path := project("cycle").Path; !slices.Equal(path, []string{"b", "a", "b"}) {
		t.Fatal("未识别间接约束", path)
	}
	row.Value.From = "c"
	project("active")
	goals[1].Goal.Status = "trashed"
	project("missing")
	if CheckRelation(goals, nil, row) == nil {
		t.Fatal("允许新建悬空关系")
	}
	goals[1].Goal.Status = "active"
	project("active")
}

// TestRelationBranches 接收测试上下文 t，无返回值。重复回放、同内容并发或异常跨关系引用影响其他观点时失败。
func TestRelationBranches(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	base := RelationRevision{RelationCommand: RelationCommand{ID: id, Edge: id, Value: RelationValue{From: "a", To: "b", Kind: "synonym"}}, At: 1, Seq: 1}
	a := base
	a.ID = "00000000-0000-4000-8000-000000000002"
	a.Seq, a.Parents, a.Value.Note = 2, []string{id}, "两个术语"
	b := a
	b.ID = "00000000-0000-4000-8000-000000000003"
	other := a
	other.ID = "00000000-0000-4000-8000-000000000005"
	other.Edge = "00000000-0000-4000-8000-000000000004"
	states, err := RelationHistory([]RelationRevision{other, b, a, base, a})
	if err != nil || len(states) != 2 || states[0].Status != "active" || len(states[0].History) != 3 || !slices.Equal(states[0].Heads, []string{a.ID, b.ID}) || states[1].Status != "incomplete" {
		t.Fatal("不完整分支污染合法修订", states, err)
	}
	b.ID = a.ID
	b.Value.Note = "同号异文"
	if _, err := RelationHistory([]RelationRevision{a, b}); err == nil {
		t.Fatal("同号异文被视为重放")
	}
}

// TestMergeGuards 接收测试上下文 t，无返回值。合并不能抹掉前置约束，也不能把同一事件的重放和复核算作新证据。
func TestMergeGuards(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	row := RelationRevision{RelationCommand: RelationCommand{ID: id, Edge: id, Value: RelationValue{From: "a", To: "b", Kind: "synonym"}}, Seq: 1, At: 1}
	c := MergeChoice{ID: "00000000-0000-4000-8000-000000000002", Edge: id, Parents: []string{id}, Merged: true}
	goals := []Projection{{Goal: Goal{Nodes: []Node{
		{ID: "1", ConceptID: "a", Concept: "管道"},
		{ID: "2", ConceptID: "b", Concept: "通道", Requires: []string{"1"}},
		{ID: "3", ConceptID: "c", Concept: "发送", Requires: []string{"2"}},
	}}}}
	if _, _, err := PlanMerge(c, goals, []RelationRevision{row}, nil, 2); err == nil {
		t.Fatal("合并抹去了同义点之间的先后约束")
	}
	goals[0].Goal.Nodes[1].Requires = nil
	root := Evidence{ID: id, Root: id, Concept: "a", Kind: "read"}
	review := Evidence{ID: c.ID, Root: id, Concept: "a", Kind: "withdraw"}
	plan, next, err := PlanMerge(c, goals, []RelationRevision{row}, []Evidence{root, review, root}, 2)
	if err != nil || plan.Evidence["a"] != 1 || len(plan.Events) != 2 {
		t.Fatal("重复计入原事件或复核", plan, err)
	}
	edge := "00000000-0000-4000-8000-000000000003"
	back := RelationRevision{RelationCommand: RelationCommand{ID: edge, Edge: edge, Value: RelationValue{From: "c", To: "a", Kind: "prerequisite"}}, Seq: 1, At: 3}
	if err = CheckRelation(goals, []RelationRevision{row, next}, back); err == nil {
		t.Fatal("新增前置绕过已合并的别名形成闭环")
	}
}
