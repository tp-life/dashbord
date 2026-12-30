// 通过真实的日计划事件重放核对合并。所有预览都必须能再次走正式校验，且不回写历史或授权。
package domain

import (
	"slices"
	"testing"
)

// reviewTask 接收规划日和测试任务名称，返回已有服务端标识的五分钟自由学习任务。输入固定，无外部错误。
func reviewTask(day Day, title string) Task {
	t := Task{Kind: "manual", Ref: title, Title: title, Minutes: 5}
	t.ID = t.TaskID(day)
	return t
}

// TestRecoverPlanAfterStudy 接收测试上下文，无返回值。撤销时锁定、成绩、用时、当前调度任何一项丢失均失败。
func TestRecoverPlanAfterStudy(t *testing.T) {
	day := Day{Date: "2026-12-30", Zone: "UTC"}
	start, end, err := day.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	old, fixed, done, active := reviewTask(day, "旧任务"), reviewTask(day, "固定"), reviewTask(day, "完成"), reviewTask(day, "进行中")
	fixed.Locked = true
	route := Task{Kind: "route", Goal: "g", Ref: "node", Title: "原步骤", Minutes: 5}
	route.ID = route.TaskID(day)
	events := []StudyEvent{
		{ID: "first", Day: day, Seq: 1, Plan: &Plan{Budget: 5, AllowOver: true, Items: []Task{old, route}, Dispatch: &Dispatch{Mode: "auto", Goals: map[string]Allocation{"g": {Weight: 1, Auto: true}}}}},
		{ID: "second", Day: day, Seq: 2, Plan: &Plan{Budget: 45, Parent: stableKey("", "first"), Items: []Task{fixed, active, done}, Dispatch: &Dispatch{Mode: "manual"}}},
		{ID: "begin", Day: day, Seq: 3, Focus: &Focus{Task: done, Mode: "free", Started: start.Unix(), Work: 5, Rest: 1}},
		{ID: "receipt", Day: day, Seq: 4, Point: &Checkpoint{Session: "begin", Done: true, Spans: []Span{{From: start.Unix(), To: start.Unix() + 120}}}},
		{ID: "continue", Day: day, Seq: 5, Focus: &Focus{Task: active, Mode: "free", Started: start.Unix() + 120, Work: 5, Rest: 1}},
	}
	a, err := ReplayStudy(day, events)
	if err != nil {
		t.Fatal(err)
	}
	q := PlanComparison{Day: day, Version: a.Version, Revision: "first"}
	goals := []Projection{{ID: "g", Conflicts: []string{"branch"}, Goal: Goal{Status: "active", Nodes: []Node{{ID: "node", Title: route.Title, Minutes: 5}}}}}
	r, err := a.ReviewPlan(q, goals, end.Add(-1))
	if err != nil || !slices.Equal(r.Plan.Items, []Task{fixed, active, done, old}) || len(r.Kept) != 3 || len(r.Excluded) != 1 || r.Excluded[0].Title != route.Title {
		t.Fatal("保护任务或失效步骤不符", err, r)
	}
	if r.Plan.Dispatch.Mode != "manual" || r.Cost != 17 || r.Plan.AllowOver || a.Confirm(r.Plan) == nil {
		t.Fatal("恢复了历史授权或预算不正确", r)
	}
	r.Plan.AllowOver = true
	if err = a.Confirm(r.Plan); err != nil {
		t.Fatal(err)
	}
	if !a.Done[done.ID] || a.Seconds != 120 || len(a.History) != 2 || len(a.Plan.Items) != 3 || events[0].Plan.Dispatch.Mode != "auto" {
		t.Fatal("预览修改了学习记录")
	}
	if _, err = a.ReviewPlan(q, nil, end); err == nil {
		t.Fatal("跨日仍可恢复")
	}
	q.Version = stableKey("", "first")
	if _, err = a.ReviewPlan(q, nil, start); err == nil {
		t.Fatal("旧版本可以直接恢复")
	}
}

// TestMergePlanDraft 接收测试上下文，无返回值。跨端预算、顺序、删除意图和本机新增都必须保留，无法定位原版时拒绝猜测。
func TestMergePlanDraft(t *testing.T) {
	day := Day{Date: "2026-12-30", Zone: "UTC"}
	now, _, err := day.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	left, right, removed, extra, added := reviewTask(day, "甲"), reviewTask(day, "乙"), reviewTask(day, "移出"), reviewTask(day, "远端新增"), reviewTask(day, "本机新增")
	first := Plan{Budget: 45, Items: []Task{left, right, removed}}
	current := Plan{Parent: stableKey("", "a"), Budget: 60, Items: []Task{right, extra, left}}
	a, err := ReplayStudy(day, []StudyEvent{{Day: day, Seq: 1, ID: "a", Plan: &first}, {Day: day, Seq: 2, ID: "b", Plan: &current}})
	if err != nil {
		t.Fatal(err)
	}
	manual := added
	manual.ID = ""
	draft := Plan{Parent: current.Parent, Budget: 30, Items: []Task{left, right, removed, manual}, AllowOver: true}
	q := PlanComparison{Day: day, Version: a.Version, Draft: &draft}
	for _, unknown := range []bool{false, true} {
		if unknown {
			draft.Parent = stableKey("", "late")
		}
		r, err := a.ReviewPlan(q, nil, now)
		if err != nil || r.Uncertain != unknown || len(r.Excluded) != 1 || r.Excluded[0].Title != removed.Title || !slices.Equal(r.Plan.Items, []Task{right, extra, left, added}) {
			t.Fatal("合并结果不符", err, r)
		}
		if r.Plan.Budget != 60 || r.Plan.AllowOver || a.Confirm(r.Plan) != nil || draft.Items[3].ID != "" || !draft.AllowOver {
			t.Fatal("预算或原草案被错误覆盖", r, draft)
		}
	}
	q.Revision = "a"
	if _, err = a.ReviewPlan(q, nil, now); err == nil {
		t.Fatal("混合两种核对请求")
	}
	q.Revision = ""
	draft.Items = append(draft.Items, manual)
	if _, err = a.ReviewPlan(q, nil, now); err == nil {
		t.Fatal("接受了重复任务")
	}
}
