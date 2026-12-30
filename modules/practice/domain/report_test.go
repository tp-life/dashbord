// 报告侧重验证范围、日界、隐私及确定性，所有资料均为内存中的虚构样本。
package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestReportPeriod 接收测试环境 t，无返回值。跨夏令时、午夜重叠、诊断或回忆计数不符时失败。
func TestReportPeriod(t *testing.T) {
	day := Day{Date: "2026-03-08", Zone: "America/New_York"}
	start, end, err := day.Bounds()
	if err != nil || end.Sub(start) != 23*time.Hour {
		t.Fatal(start, end, err)
	}
	at := start.Unix()
	session := &Session{ID: "s", Day: Day{Date: "2026-03-07", Zone: day.Zone}, Focus: Focus{Started: at - 15, Task: Task{Title: "跨日"}}, Spans: []Span{{From: at - 15, To: at + 60}, {From: at + 30, To: at + 90}}, Done: true, Note: "私密停点"}
	in := ReportInput{Sessions: []*Session{session}, Facts: IndexTraining([]AttemptFact{
		{ID: "a", At: at - 1, Grade: "good", Slug: "demo"}, {ID: "b", At: at, Grade: "hard", Slug: "demo"}, {ID: "c", At: end.Unix(), Grade: "good", Slug: "demo"},
	}, []RecallFact{{ID: "f", At: at + 1, Grade: "again"}}), Drills: DrillBoard{Sessions: []DrillState{{At: at, Set: &DrillSet{Mode: "strict"}, Results: []string{"p"}}, {At: at, Set: &DrillSet{Mode: "diagnose"}, Results: []string{"d"}}}, Attempts: map[string]*Submission{
		"d": {ID: "d", At: at, Diagnostic: true, Answer: "秘密答案", Status: "passed"},
		"p": {ID: "p", At: at, Status: "passed", Answer: "秘密答案"},
	}}}
	now := end.AddDate(0, 0, 5)
	daily, err := in.BuildReport(ReportScope{Day: day, Kind: "daily"}, now)
	if err != nil || daily.Stats != (ReportStats{Seconds: 90, Sessions: 1, Finished: 1, Attempts: 2, Weak: 1, Passed: 1, Recalls: 1, Forgotten: 1}) {
		t.Fatal(daily, err)
	}
	raw, _ := json.Marshal(daily)
	if strings.Contains(string(raw), "秘密答案") || strings.Contains(string(raw), "私密停点") {
		t.Fatal("摘要泄露原文")
	}
	focus, err := in.BuildReport(ReportScope{Day: day, Kind: "session", Session: "s"}, now)
	if err != nil || focus.Through != day.Date || focus.Scope.Day != session.Day || focus.Stats.Attempts != 0 || focus.Stats.Seconds != 105 {
		t.Fatal(focus, err)
	}
	week, err := in.BuildReport(ReportScope{Day: day, Kind: "weekly"}, now)
	if err != nil || week.Scope.Day.Date != "2026-03-02" || week.Through != day.Date || week.Stats.Attempts != 3 || week.Stats.Pending != 1 || week.Previous == nil {
		t.Fatal(week, err)
	}
	month, err := in.BuildReport(ReportScope{Day: day, Kind: "monthly"}, now)
	if err != nil || month.Scope.Day.Date != "2026-03-01" || month.Stats.Attempts != 4 || month.Previous == nil {
		t.Fatal(month, err)
	}
	again, err := in.BuildReport(week.Scope, now.AddDate(0, 0, 1))
	if err != nil || again.ID != week.ID {
		t.Fatal("闭合周期重复生成不稳定", err)
	}
}

// TestReportReferences 接收测试环境 t，无返回值。检查会话的实际作答时间、阶段覆盖、完成约束及不完整证据处理。
func TestReportReferences(t *testing.T) {
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	day := Day{Date: "2026-12-06", Zone: "UTC"}
	in := ReportInput{Goals: []Projection{{ID: "g", Goal: Goal{Title: "并发", Subject: "Go", Status: "active", Nodes: []Node{
		{ID: "n", ConceptID: "c", Concept: "通道", Title: "收发"}, {ID: "m", Title: "调试"},
	}}}}, Drills: DrillBoard{Sessions: []DrillState{{Head: "head", Set: &DrillSet{Title: "边界"}, Results: []string{"a", "b"}}}, Attempts: map[string]*Submission{
		"a": {ID: "a", At: now.Unix() - 86401, Concept: "c", Scene: "Go", Status: "passed"},
		"b": {ID: "b", At: now.Unix() - 86400, Concept: "c", Scene: "其他", Status: "failed"},
	}}}
	session, err := in.BuildReport(ReportScope{Kind: "session", Day: day, Drill: "head"}, now)
	if err != nil || session.Scope.Day.Date != "2026-12-04" || session.Through != "2026-12-05" || session.Stats.Attempts != 2 {
		t.Fatal(session, err)
	}
	again, err := in.BuildReport(session.Scope, now.AddDate(0, 0, 2))
	if err != nil || again.ID != session.ID {
		t.Fatal("旧训练日期漂移", err)
	}
	stage, err := in.BuildReport(ReportScope{Kind: "stage", Day: day, Goal: "g", Node: "n"}, now)
	if err != nil || stage.Stats.Attempts != 1 || stage.Stats.Passed != 1 {
		t.Fatal(stage, err)
	}
	scope := ReportScope{Kind: "goal", Day: day, Goal: "g"}
	if _, err = in.BuildReport(scope, now); err == nil {
		t.Fatal("未完成目标生成完成报告")
	}
	in.Goals[0].Goal.Status = "completed"
	goal, err := in.BuildReport(scope, now)
	raw, _ := json.Marshal(goal.Lines)
	if err != nil || !strings.Contains(string(raw), "缺少验收证据") || !strings.Contains(string(raw), "尚无有效证据") {
		t.Fatal(goal, err)
	}
}
