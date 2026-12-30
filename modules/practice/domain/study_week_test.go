// 学习趋势领域用例只使用内存事实。测试当前周、上一周、夏令时、独立核验与考试反馈保护。
package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestStudyWeekDates 接收测试上下文 t，无返回值。跨周、跨设备重叠、夏令时或未来区间被错误计算时失败。
func TestStudyWeekDates(t *testing.T) {
	date := Day{Zone: "America/New_York", Date: "2026-03-08"}
	start, end, err := date.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	now := end.Add(-time.Minute)
	monday := start.AddDate(0, 0, -6).Unix()
	at := start.Unix()
	in := WeekInput{Sessions: []*Session{
		{ID: "first", Done: true, Note: "私人停点", Focus: Focus{Started: monday - 60}, Spans: []Span{{From: monday - 60, To: monday + 10}}},
		{ID: "rest", Focus: Focus{Started: at - 5}, Spans: []Span{{From: at - 5, To: at + 120, Rest: true}}},
		{ID: "work", Focus: Focus{Started: at}, Spans: []Span{{From: at, To: at + 30}, {From: at + 12, To: at + 60}, {From: now.Unix() - 20, To: end.Unix() + 200}}},
	}, Reviews: []int64{at - 1, at, now.Unix(), now.Unix() + 1}}
	view := in.Summarize(now)
	if view.Today != date || view.RefreshAfter != 60 || len(view.Weeks) != 2 {
		t.Fatal(view)
	}
	old, current := view.Weeks[0], view.Weeks[1]
	if old.Seconds != 60 || old.Finished != 0 || current.Seconds != 90 || current.Rest != 65 || current.Finished != 1 || current.Recalls != 3 {
		t.Fatal(view)
	}
	if current.Days[0].Date != "2026-03-02" || current.Days[6].Date != date.Date || current.Days[6].Seconds != 80 || current.Days[6].Recalls != 2 {
		t.Fatal(current)
	}
	if len(current.Days[0].Recent) != 1 || current.Days[0].Recent[0].ID != "first" || current.Attempts != 0 {
		t.Fatal(current)
	}
	wire, err := json.Marshal(view)
	if err != nil || strings.Contains(string(wire), "私人停点") {
		t.Fatal(string(wire), err)
	}
}

// TestStudyWeekQualification 接收测试上下文 t，无返回值。辅助、诊断、复核未决、离线分支重放或不完整试卷影响独立完成数时失败。
func TestStudyWeekQualification(t *testing.T) {
	now := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	at := now.Unix()
	valid := &Assessment{Run: &Verification{At: at, Result: "passed", Samples: 1}}
	in := WeekInput{Code: []AttemptFact{
		{ID: "real", At: at, Grade: "good", Assessment: valid},
		{ID: "hint", At: at, Grade: "good", Hints: 1, Assessment: valid},
		{ID: "old", At: at, Grade: "easy"},
		{ID: "after", At: at, Grade: "easy", Assessment: &Assessment{Run: &Verification{Result: "passed", At: at + 1, Samples: 1}}},
	}, Drills: DrillBoard{Attempts: map[string]*Submission{
		"a": {At: at, Status: "passed", Answer: "不传答案"}, "b": {At: at, Status: "failed"}, "c": {At: at, Status: "assisted", Help: 1},
		"d": {At: at, Status: "pending"}, "e": {At: at, Status: "passed", Diagnostic: true}, "f": {At: at, Status: "passed", Overtime: true},
		"g": {At: at, Status: "passed"}, "h": {At: at, Status: "assisted", Question: ExerciseVersion{Exercise: Exercise{Kind: "teach"}}},
	}, Sessions: []DrillState{{Results: []string{"a", "b", "c", "d", "e", "f", "h"}}, {Results: []string{"a"}}, {Current: &ExerciseVersion{}, Set: &DrillSet{Mode: "strict"}, Results: []string{"g"}}}}}
	view := in.Summarize(now)
	week := view.Weeks[1]
	if week.Attempts != 10 || week.Verified != 5 || week.Passed != 2 || view.Minimum != 5 || len(week.Days[0].Recent) != 2 {
		t.Fatal(view)
	}
	first, err := json.Marshal(view)
	next, _ := json.Marshal(in.Summarize(now))
	if err != nil || strings.Contains(string(first), "不传答案") || string(first) != string(next) {
		t.Fatal(err, string(first))
	}
	in.Drills.Sessions[2].Set.Mode = "exam"
	in.Drills.Sessions[2].Deadline = at
	if v := in.Summarize(now); v.Hold == "" || v.RefreshAfter != 1 || len(v.Weeks) != 0 {
		t.Fatal(v)
	}
	in.Drills.Incomplete = true
	if v := in.Summarize(now.Add(time.Second)); v.Hold == "" || len(v.Weeks) != 0 {
		t.Fatal(v)
	}
}
