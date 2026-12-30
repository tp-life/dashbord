// 学习日用例使用固定时间和纯领域输入，覆盖短时回忆、预算竞争和跨日计时。
package domain

import (
	"slices"
	"testing"
	"time"
)

// TestStudyBudget 接收测试上下文 t，无返回值。预算、依赖、任务固定或采纳边界不成立时立即报告。
func TestStudyBudget(t *testing.T) {
	day := Day{Date: "2026-12-29", Zone: "Asia/Shanghai"}
	a, err := ReplayStudy(day, nil)
	if err != nil {
		t.Fatal(err)
	}
	goals := []Projection{{ID: "g", Goal: Goal{Status: "active", Title: "并发", Minutes: 45, Nodes: []Node{
		{ID: "read", Title: "阅读", Minutes: 15}, {ID: "write", Title: "练习", Minutes: 15, Requires: []string{"read"}},
	}}}}
	short := a.Suggest(5, goals, nil)
	if short.Cost != 5 || len(short.Plan.Items) != 1 || short.Plan.Items[0].Kind != "recall" || len(short.Deferred) != 2 {
		t.Fatal("短时任务不正确", short)
	}
	if err = a.CheckRoutes(short.Plan.Items, goals); err != nil {
		t.Fatal(err)
	}
	long := a.Suggest(45, goals, []Task{{Kind: "problem", Title: "今日题", Minutes: 25, Ref: "daily"}, {Kind: "cards", Title: "回忆", Minutes: 5, Ref: "cards"}})
	if long.Cost != 45 || len(long.Plan.Items) != 3 || long.Plan.Items[0].Kind != "cards" || long.Plan.Items[1].Ref != "read" {
		t.Fatal("任务预算或顺序错误", long)
	}
	if err = a.CheckRoutes([]Task{long.Deferred[0].Task}, goals); err == nil {
		t.Fatal("绕过前置步骤")
	}
	long.Plan.Items[1].Locked = true
	a.Plan = &long.Plan
	a.Version = "first"
	redo := a.Suggest(5, goals, nil)
	if len(redo.Plan.Items) != 1 || !redo.Plan.Items[0].Locked || a.Confirm(redo.Plan) == nil {
		t.Fatal("未阻止默认超时", redo)
	}
	redo.Plan.AllowOver = true
	if err = a.Confirm(redo.Plan); err != nil {
		t.Fatal(err)
	}
	redo.Plan.Items = nil
	if a.Confirm(redo.Plan) == nil {
		t.Fatal("丢失锁定项")
	}
}

// TestStudyMidnight 接收测试上下文 t，无返回值。跨越夏令时日界的限时任务须按当地日界切分并遵守截止点。
func TestStudyMidnight(t *testing.T) {
	day := Day{Date: "2026-03-08", Zone: "America/New_York"}
	start, end, err := day.Bounds()
	if err != nil || end.Sub(start) != 23*time.Hour {
		t.Fatal("日界错误", start, end, err)
	}
	at := end.Unix()
	task := Task{Kind: "route", Goal: "g", Ref: "read", Minutes: 1}
	task.ID = task.TaskID(day)
	events := []StudyEvent{
		{ID: "a", Day: day, Seq: 1, Focus: &Focus{Task: task, Mode: "timed", Work: 1, Rest: 5, Started: at - 30}},
		{ID: "b", Day: day, Seq: 2, Point: &Checkpoint{Session: "a", Spans: []Span{{From: at - 30, To: at + 90}, {From: at - 10, To: at + 20, Rest: true}}, Done: true}},
	}
	a, err := ReplayStudy(day, events)
	if err != nil || a.Seconds != 30 || a.Break != 0 || a.TaskSeconds[task.ID] != 60 {
		t.Fatal("前日统计错误", a, err)
	}
	day.Date = "2026-03-09"
	b, err := ReplayStudy(day, events)
	if err != nil || b.Seconds != 30 || b.Break != 0 || !b.FinishedNodes[[2]string{"g", "read"}] {
		t.Fatal("次日统计错误", b, err)
	}
}

// TestRouteContinuation 接收测试上下文 t，无返回值。检查跨日续学、依赖层级、手动完成和下一项解锁的一致性。
func TestRouteContinuation(t *testing.T) {
	yesterday := Day{Date: "2026-12-28", Zone: "UTC"}
	today := Day{Date: "2026-12-29", Zone: "UTC"}
	goals := []Projection{{ID: "g", Goal: Goal{Title: "并发", Minutes: 45, Status: "active", Nodes: []Node{
		{ID: "b", Title: "练习", Minutes: 20, Requires: []string{"a"}}, {ID: "a", Title: "阅读", Minutes: 15},
	}}}}
	events := []StudyEvent{{ID: "work", Day: yesterday, Seq: 1, Focus: &Focus{Task: Task{Kind: "route", Goal: "g", Ref: "a"}, Mode: "free"}}}
	agenda, err := ReplayStudy(today, events)
	if err != nil {
		t.Fatal(err)
	}
	progress := RouteProgress(goals, events)["g"]
	if progress["a"].State != "learning" || progress["b"].Level != 2 || progress["b"].State != "blocked" || len(agenda.Suggest(45, goals, nil).Plan.Items) != 0 {
		t.Fatal("重复安排或错误解锁", progress)
	}
	events = append(events, StudyEvent{ID: "finish", Day: yesterday, Seq: 2, Point: &Checkpoint{Session: "work", Done: true}})
	agenda, err = ReplayStudy(today, events)
	if err != nil {
		t.Fatal(err)
	}
	progress = RouteProgress(goals, events)["g"]
	tasks := agenda.Suggest(45, goals, nil).Plan.Items
	if progress["a"].State != "done" || progress["b"].State != "ready" || len(tasks) != 1 || tasks[0].Ref != "b" {
		t.Fatal("未解锁下一项", tasks, progress)
	}
}

// TestDayAction 接收测试上下文 t，无返回值。验证停点、过期安排、到期任务、已完成与合并冲突间的优先级，异常即终止。
func TestDayAction(t *testing.T) {
	day := Day{Date: "2026-03-10", Zone: "America/New_York"}
	a, err := ReplayStudy(day, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := []StudyEvent{{Day: Day{Date: "2026-03-03", Zone: day.Zone}, Plan: &Plan{Budget: 30}}}
	due := Task{Kind: "review", Ref: "a", Minutes: 25}
	due.ID = due.TaskID(day)
	tasks := []Task{due, due}
	if a.NextAction(true, 5, tasks, nil).Kind != "start" || a.NextAction(false, 5, tasks, old).Kind != "return" {
		t.Fatal("首访或跨夏令时的中断未正确识别")
	}
	// 续学停点归属原会话，不能把昨天刚完成的旧任务算作长期中断。
	start, _, _ := day.Bounds()
	recent, err := ReplayStudy(day, append(old, StudyEvent{ID: "s", Day: old[0].Day, Focus: &Focus{Task: due}}, StudyEvent{Day: old[0].Day, Point: &Checkpoint{Session: "s", Done: true, Spans: []Span{{From: start.Unix() - 60, To: start.Unix()}}}}))
	if err != nil || recent.NextAction(false, 5, tasks, old).Kind == "return" {
		t.Fatal("跨日续学误判中断", err)
	}
	old[0].Day.Date = "2026-03-04"
	if v := a.NextAction(false, 5, tasks, old); v.Kind != "review" || v.Review != 25 || v.Remaining != 5 {
		t.Fatal("错误的到期负担", v)
	}
	locked := Task{Kind: "problem", Ref: "b", Minutes: 25, Locked: true}
	locked.ID = locked.TaskID(day)
	a.Plan = &Plan{Items: []Task{locked}}
	if v := a.NextAction(false, 40, tasks, nil); v.Kind != "review" || v.Remaining != 15 {
		t.Fatal("无关锁定项抵扣了到期题", v)
	}
	a.Plan.Items[0].ID = due.ID
	if a.NextAction(false, 25, tasks, nil).Kind != "begin" || a.NextAction(false, 0, tasks, nil).Kind != "begin" {
		t.Fatal("已排复习被重复计算")
	}
	a.Done[due.ID] = true
	if a.NextAction(false, 25, nil, nil).Kind != "summary" {
		t.Fatal("完成后未给出总结")
	}
	a.Sessions = []*Session{{Focus: Focus{Task: locked}}}
	if a.NextAction(false, 5, tasks, nil).Kind != "resume" {
		t.Fatal("续学被到期任务遮挡")
	}
	a.Merged = true
	if a.NextAction(false, 5, tasks, nil).Kind != "compare" {
		t.Fatal("冲突须先核对")
	}
}

// TestInitialPreferences 接收测试上下文 t，无返回值。验证旧版目标、单目标起始预算与无效专注值，校验错误即终止。
func TestInitialPreferences(t *testing.T) {
	g := Projection{ID: "g", Goal: Goal{Title: "练习", Subject: "Go", Criteria: "闭卷", Minutes: 5, Status: "active", Nodes: []Node{{ID: "n", Title: "第一步", Minutes: 5}}}}
	if err := g.Goal.Validate(); err != nil {
		t.Fatal(err)
	}
	if InitialBudget(nil) != 45 || InitialBudget([]Projection{g}) != 5 || InitialBudget([]Projection{g, g}) != 45 {
		t.Fatal("预算误用")
	}
	g.Goal.FocusMode = "timed"
	if err := g.Goal.Validate(); err != nil {
		t.Fatal(err)
	}
	g.Goal.FocusMode = "unknown"
	if g.Goal.Validate() == nil {
		t.Fatal("无效专注配置进入目标修订")
	}
}

// TestResumeIntervals 接收测试上下文 t，无返回值。模拟两端乱序学习与休息，压缩结果与正式统计不一致时失败。
func TestResumeIntervals(t *testing.T) {
	s := Session{Focus: Focus{Started: 100}, Spans: []Span{
		{From: 130, To: 150, Rest: true}, {From: 105, To: 125}, {From: 120, To: 140}, {From: 105, To: 125},
		{From: 150, To: 160}, {From: 165, To: 171, Rest: true},
	}, visible: []Span{{From: 105, To: 180}, {From: 92, To: 105}}}
	original := slices.Clone(s.Spans)
	c := s.ResumeIntervals()
	if !slices.Equal(c.Work, [][2]int64{{105, 140}, {150, 160}}) ||
		!slices.Equal(c.Counted, [][2]int64{{105, 160}, {165, 171}}) ||
		!slices.Equal(c.Visible, [][2]int64{{100, 180}}) || !slices.Equal(original, s.Spans) {
		t.Fatalf("重叠或乱序区间处理错误 %+v", c)
	}
}
