// 目录规则的内存样本。覆盖旧版无层级、节内排序、跨章依赖和报告范围，不持久化任何模拟成绩。
package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestOutlineScope 接收测试上下文 t，无返回值。身份、调度顺序、章节隔离或失效引用处理不符合约定时终止。
func TestOutlineScope(t *testing.T) {
	g := Goal{Title: "路线", Status: "active", Subject: "编程", Criteria: "独立实现", Minutes: 30, Nodes: []Node{
		{ID: "other", Title: "未分组", Minutes: 10}, {ID: "b", Title: "应用", Minutes: 10}, {ID: "a", Title: "基础", Minutes: 10},
	}}
	raw, err := json.Marshal(g)
	if err != nil || strings.Contains(string(raw), "chapter") || strings.Contains(string(raw), "stages") || g.Validate() != nil {
		t.Fatal("旧版摘要不兼容", string(raw), err)
	}
	g.Stages = []RouteStage{{ID: "s", Title: "起步"}, {ID: "empty", Title: "待规划"}}
	g.Chapters = []RouteChapter{{ID: "first", Stage: "s", Title: "入门"}, {ID: "next", Stage: "s", Title: "实践"}}
	g.Nodes[1].Chapter = "next"
	g.Nodes[2].Chapter = "first"
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	if nodes := g.OrderedNodes(); nodes[0].ID != "a" || nodes[1].ID != "b" || nodes[2].ID != "other" || g.Nodes[0].ID != "other" {
		t.Fatal("排序改变了原修订或未按章排列", nodes)
	}
	day := Day{Date: "2026-12-01", Zone: "UTC"}
	goals := []Projection{{ID: "g", Goal: g}}
	plan := (Agenda{Day: day}).Suggest(10, goals, nil)
	if len(plan.Plan.Items) != 1 || plan.Plan.Items[0].Ref != "a" {
		t.Fatal("调度未遵守目录次序", plan)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	in := ReportInput{Goals: goals}
	for _, n := range g.Nodes {
		in.Sessions = append(in.Sessions, &Session{Day: day, ID: n.ID, Focus: Focus{Started: now.Unix() - 120, Task: Task{Goal: "g", Ref: n.ID, Kind: "route"}}, Done: true})
	}
	scope := ReportScope{Kind: "stage", Day: day, Goal: "g", Section: "s"}
	stage, err := in.BuildReport(scope, now)
	if err != nil || stage.Stats.Sessions != 2 || !strings.Contains(stage.Title, "起步") {
		t.Fatal(stage, err)
	}
	scope.Section = "first"
	chapter, err := in.BuildReport(scope, now)
	data, _ := json.Marshal(chapter.Lines)
	if err != nil || chapter.ID == stage.ID || chapter.Stats.Sessions != 1 || !strings.Contains(string(data), "1 / 1 步") || strings.Contains(string(data), "未分组") {
		t.Fatal(chapter, err)
	}
	for _, id := range []string{"empty", "lost", "a"} {
		scope.Section = id
		if _, err := in.BuildReport(scope, now); err == nil {
			t.Fatal("失效范围扩大成全目标报告", id)
		}
	}
	scope.Section, scope.Node = "s", "a"
	if _, err := in.BuildReport(scope, now); err == nil {
		t.Fatal("不应同时接受节点与章节")
	}
	g.Nodes[1].Chapter = "no"
	if g.Validate() == nil {
		t.Fatal("悬空章节")
	}
	g.Nodes[1].Chapter = "first"
	g.Chapters[0].Stage = "no"
	if g.Validate() == nil {
		t.Fatal("悬空阶段")
	}
	g.Chapters[0].Stage = "s"
	g.Stages[1].ID = "first"
	if g.Validate() == nil {
		t.Fatal("章节与阶段标识重叠")
	}
}

// TestSkipRoute 接收测试上下文 t，无返回值。跳过只影响待排任务，取消时恢复前置检查，不能伪造完成或掌握。
func TestSkipRoute(t *testing.T) {
	g := Goal{Title: "测试", Subject: "语言", Criteria: "流畅", Status: "active", Minutes: 15, Nodes: []Node{
		{ID: "a", Title: "词汇", Minutes: 15, SkipReason: "  "}, {ID: "b", Title: "对话", Minutes: 15, Requires: []string{"a"}},
	}}
	if g.Validate() == nil {
		t.Fatal("不能接受空白跳过原因")
	}
	g.Nodes[0].SkipReason = "线下学过"
	goals := []Projection{{ID: "g", Goal: g}}
	a := Agenda{Day: Day{Zone: "UTC", Date: "2026-12-01"}, FinishedNodes: map[[2]string]bool{}}
	tasks := a.Suggest(15, goals, nil).Plan.Items
	progress := RouteProgress(goals, nil)["g"]
	board := g.RouteBoard(progress, nil, TrainingFacts{}, time.Unix(0, 0))
	if len(tasks) != 1 || tasks[0].Ref != "b" || a.CheckRoutes(tasks, goals) != nil || len(a.FinishedNodes) != 0 || progress["b"].State != "ready" || board["a"].Column != "skipped" || board["a"].Level != 0 {
		t.Fatal(tasks, progress, board)
	}
	g.Nodes[0].SkipReason = ""
	if a.CheckRoutes(tasks, goals) == nil || RouteProgress(goals, nil)["g"]["b"].State != "blocked" {
		t.Fatal("恢复排课后仍未检查依赖")
	}
}

// TestOutlineInsertions 接收测试上下文 t，无返回值。独立插入须保留各端内部顺序和基线锚点，互斥调整不可静默覆盖。
func TestOutlineInsertions(t *testing.T) {
	base := []string{"1", "2"}
	a, b := []string{"1", "B", "A", "2", "D"}, []string{"C", "1", "F", "2"}
	for _, pair := range [][2][]string{{a, b}, {b, a}} {
		merged, ok := mergeInsertions(pair[0], base, pair[1])
		if !ok || strings.Join(merged, "") != "C1BAF2D" {
			t.Fatal(merged, ok)
		}
	}
	for _, bad := range [][]string{{"2", "1"}, {"1"}, {"A", "1", "2"}} {
		if _, ok := mergeInsertions(a, base, bad); ok {
			t.Fatal("未识别冲突", bad)
		}
	}
}
