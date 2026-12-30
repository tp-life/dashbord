// 知识索引回归。目标可重复使用概念和本地步骤号，关系、场景与回收状态仍需独立解释。
package domain

import (
	"slices"
	"testing"
	"time"
)

// TestKnowledgeProjection 接收测试上下文 t，无返回值。身份误合并、前置边跨目标、回收泄露、证据串场或旧定位丢失时失败。
func TestKnowledgeProjection(t *testing.T) {
	goals := []Projection{
		{ID: "one", Goal: Goal{Title: "并发基础", Status: "active", Subject: "Go", Nodes: []Node{
			{ID: "a", ConceptID: "common", Concept: "管道"},
			{ID: "b", ConceptID: "cancel", Concept: "取消", Requires: []string{"a"}},
			{ID: "c", Source: "书籍 42 页"},
		}}},
		{ID: "two", Goal: Goal{Title: "协作", Status: "archived", Subject: "分布式", Nodes: []Node{
			{ID: "a", ConceptID: "other", Concept: "管道"},
			{ID: "b", ConceptID: "common", Concept: "通道", Requires: []string{"a"}},
		}}},
		{ID: "gone", Goal: Goal{Status: "trashed", Nodes: []Node{{ID: "d", Source: "私密", ConceptID: "common", Concept: "已删除"}}}},
	}
	id := "00000000-0000-4000-8000-000000000001"
	events := []Evidence{{ID: id, Root: id, Kind: "read", Seq: 1, Concept: "common", Scene: "Go", At: 100, Body: "阅读原理"}}
	graph := BuildKnowledge(goals, nil, events, TrainingFacts{}, time.Unix(200, 0))
	if len(graph.Points) != 3 || len(graph.Unlinked) != 1 || graph.Unlinked[0].Source != "书籍 42 页" {
		t.Fatalf("图谱丢失或误并 %+v", graph)
	}
	point := graph.Points[0]
	if len(point.Uses) != 2 || !slices.Equal(point.Names, []string{"管道", "通道"}) {
		t.Fatal("跨目标复用错误", point)
	}
	first, second := point.Uses[0], point.Uses[1]
	if first.Level != 1 || second.Level != 0 || len(first.Before) != 0 || len(second.After) != 0 || !slices.Equal(first.After, []string{"cancel"}) || !slices.Equal(second.Before, []string{"other"}) {
		t.Fatal("分场景等级或边串线", point)
	}
}

// TestMaterialPreview 接收测试上下文 t，无返回值。逆序勾选、版本失效、隐私隔离或前置缺项提示不符合预期时失败。
func TestMaterialPreview(t *testing.T) {
	p := Projection{ID: "route", Version: "v1", Goal: Goal{Subject: "Go", Status: "active", Nodes: []Node{
		{ID: "a", Title: "读取", Source: "教材", Minutes: 10, SkipReason: "已学", Record: &GoalRecord{Kind: "attempt", ID: "private"}},
		{ID: "b", Title: "讲解", Source: "例题", Minutes: 15, ConceptID: "sync", Concept: "同步", Requires: []string{"a"}},
	}}}
	a, b := MaterialSelection{"route", "v1", "a"}, MaterialSelection{"route", "v1", "b"}
	// build 接收勾选项，使用可重复的标识生成器，返回预览或校验错误。每轮从相同顺序开始便于检查边的方向。
	build := func(refs ...MaterialSelection) (MaterialPreview, error) {
		ids := []string{"new1", "new2"}
		// 生成器无参数，返回本轮下一个步骤号。测试最多提交两个位置，错误接受重复项时由断言报告。
		return DraftFromMaterials([]Projection{p}, refs, func() string { id := ids[0]; ids = ids[1:]; return id })
	}
	preview, err := build(b, a)
	if err != nil {
		t.Fatal(err)
	}
	nodes := preview.Goal.Nodes
	if preview.Missing != 0 || !slices.Equal(nodes[0].Requires, []string{nodes[1].ID}) || nodes[1].ID == "a" || nodes[1].Record != nil || nodes[1].SkipReason != "" || nodes[0].ConceptID != "sync" {
		t.Fatal("误复制私有记录或遗漏依赖", nodes)
	}
	single, err := build(b)
	if err != nil || single.Missing != 1 || len(single.Goal.Nodes[0].Requires) != 0 {
		t.Fatal("未选前置未提示或指向原目标", single, err)
	}
	if _, err = build(a, a); err == nil {
		t.Fatal("重复选择未拒绝")
	}
	p.Version = "v2"
	if _, err = build(a); err == nil {
		t.Fatal("接受了过期资料")
	}
}
