// 路线模板以目标图为核对基准，即使外部重算了摘要，也不能导入悬空依赖或引用本库知识点。
package domain

import "testing"

// TestRouteProtection 接收测试上下文，无返回值。循环依赖、伪造局部标识、使用中撤销或无依据撤销未被拦截时失败。
func TestRouteProtection(t *testing.T) {
	g := Goal{Title: "示例", Subject: "中文", Minutes: 12, Criteria: "可复述", Status: "active", Nodes: []Node{{ID: "x", Title: "先读", Minutes: 4, Concept: "主题", ConceptID: "topic"}, {ID: "y", Title: "再说", Minutes: 8, Requires: []string{"x"}}}}
	item := PublicRouteOf(g)
	pack := NewRoutePack([]PublicRoute{item})
	rows, _, err := pack.ImportRoutes([]RouteChoice{{Key: item.Key, Mode: "copy", Title: item.Title}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[0]
	p := Replay(rows)
	n := r.After.Nodes[0]
	task := Task{Goal: p.ID, Ref: n.ID, Kind: "route"}
	for _, tc := range []struct {
		events    []StudyEvent
		materials []MaterialRevision
		evidence  []Evidence
		relations []RelationRevision
	}{
		{events: []StudyEvent{{Plan: &Plan{Items: []Task{task}}}}},
		{events: []StudyEvent{{Focus: &Focus{Task: task}}}},
		{materials: []MaterialRevision{{MaterialCommand: MaterialCommand{Value: MaterialValue{Links: []MaterialLink{{Goal: p.ID, Node: n.ID}}}}}}},
		{evidence: []Evidence{{Concept: n.ConceptID}}},
		{relations: []RelationRevision{{RelationCommand: RelationCommand{Value: RelationValue{From: n.ConceptID}}}}},
	} {
		state := RouteProtections([]Projection{p}, tc.events, tc.materials, tc.evidence, tc.relations)
		if len(state) != 1 || state[0].Reason == "" || state[0].Undo.ID != "" {
			t.Fatal("允许撤销仍有引用的步骤", state)
		}
	}
	undo := routeInverse(r)
	undo.After.Title = "伪造目标"
	if Replay([]Revision{r, undo}).Goal.Status != "active" {
		t.Fatal("接受了不匹配的前像")
	}
	// 不能仅凭重新签算的校验值将文件中的旧引用或循环依赖认作有效路线。
	for _, bad := range []string{"n2", "n1", "missing"} {
		v := PublicRouteOf(g)
		v.Steps[0].Requires = []string{bad}
		v.Key = ""
		v.Key = routeDigest(v)
		if NewRoutePack([]PublicRoute{v}).CheckManifest() == nil {
			t.Fatal("非法依赖通过校验", bad)
		}
	}
	item.Steps[0].Group = "existing-id"
	item.Key = ""
	item.Key = routeDigest(item)
	if NewRoutePack([]PublicRoute{item}).CheckManifest() == nil {
		t.Fatal("导入沿用了外部编号")
	}
}
