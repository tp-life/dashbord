// 调度授权仅用于当天，验证调整不会越过锁定、手填、未授权目标和已确认预算。
package domain

import "testing"

// TestDispatchBoundaries 接收测试上下文，无返回值。若权限扩大、重复安排或者重排固定项则测试失败。
func TestDispatchBoundaries(t *testing.T) {
	day := Day{Date: "2026-12-29", Zone: "UTC"}
	a, err := ReplayStudy(day, nil)
	if err != nil {
		t.Fatal(err)
	}
	// task 接收任务类型、目标与来源，返回有稳定日键的样本。无外部依赖。
	task := func(kind, goal, ref string) Task {
		v := Task{Kind: kind, Ref: ref, Goal: goal, Title: ref, Minutes: 10}
		v.ID = v.TaskID(day)
		return v
	}
	done := task("route", "go", "read")
	free := task("manual", "", "free")
	locked := task("route", "go", "pinned")
	locked.Locked = true
	other := task("route", "other", "english")
	review := task("review", "", "again")
	problem := task("problem", "", "new")
	goals := []Projection{
		{ID: "go", Goal: Goal{Title: "并发", Status: "active", Minutes: 20, Nodes: []Node{
			{ID: "read", Title: "read", Minutes: 10}, {ID: "next", Title: "next", Minutes: 10, Requires: []string{"read"}}, {ID: "pinned", Title: "pinned", Minutes: 10},
		}}},
		{ID: "other", Goal: Goal{Title: "英语", Status: "active", Minutes: 60, Nodes: []Node{{ID: "english", Title: "english", Minutes: 10}, {ID: "outside", Title: "outside", Minutes: 10}}}},
	}
	rules := Dispatch{Mode: "manual", Goals: map[string]Allocation{"go": {Auto: true, Weight: 1, Priority: 1}}}
	a.Plan = &Plan{Budget: 60, Items: []Task{done, problem, locked, free, other, review}, Dispatch: &rules}
	a.Done[done.ID] = true
	a.Started[done.ID] = true
	a.FinishedNodes[[2]string{"go", "read"}] = true
	if a.AfterCompletion(goals) != nil {
		t.Fatal("手动授权不应自动保存")
	}
	rules.Mode = "assist"
	p := a.AfterCompletion(goals)
	if p == nil || len(p.Items) != 6 || p.Items[1] != review || p.Items[2] != locked || p.Items[3] != free || p.Items[5] != problem {
		t.Fatalf("半自动误改固定位置或内容 %+v", p)
	}
	rules.Mode = "auto"
	p = a.AfterCompletion(goals)
	if p == nil || len(p.Items) != 7 || p.Items[6].Ref != "next" || p.Items[4] != other || p.Items[1] != problem || a.Cost(p.Items) > 60 {
		t.Fatalf("越过授权或预算 %+v", p)
	}
	// 模拟另一目标已授权但尚未到达本机，避免只在目标齐全时才能安全重排。
	rules.Goals["other"] = Allocation{Auto: true, Weight: 1}
	if p = a.AfterCompletion(goals[:1]); p == nil || p.Items[4] != other {
		t.Fatal("尚未同步的目标被移除", p)
	}
	delete(rules.Goals, "other")
	rules.Goals["go"] = Allocation{Auto: true, Weight: 0}
	if rules.Validate() == nil || a.AfterCompletion(goals) != nil {
		t.Fatal("零权重授权不能自动分配")
	}
	for _, v := range a.Suggest(60, goals, nil).Plan.Items {
		if v.Goal == "go" && v.ID != locked.ID && v.ID != done.ID {
			t.Fatal("零权重仍安排新任务", v)
		}
	}
}
