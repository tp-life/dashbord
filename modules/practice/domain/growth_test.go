// 成长档案只从可见、真实的活动重建，覆盖自然日、休假、跨目标关联、复测与隐私边界。
package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestGrowthCalendar 接收测试上下文，核对夏令时、休息日、休假和跨周个人纪录。无返回值，时区缺失或间隔误算即失败。
func TestGrowthCalendar(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, loc)
	days := map[string]int{"2026-03-06": 2, "2026-03-09": 1}
	// 当地周日只持续 23 小时。周六固定休息，周日请假到周一，两天均不算实际学习。
	leave := BreakRevision{BreakRequest: BreakRequest{ID: "holiday", Mode: "pause", Zone: loc.String(), Return: "2026-03-09"}, Seq: 1, At: time.Date(2026, 3, 8, 9, 0, 0, 0, loc).Unix()}
	r := GrowthRhythm(days, now, []BreakRevision{leave}, 4, 64)
	if r.Current != 2 || r.Best != 2 || r.Week != 1 || r.Target != 4 || r.Resting {
		t.Fatal(r)
	}
	r = GrowthRhythm(days, now.AddDate(0, 0, 1), []BreakRevision{leave}, 4, 64)
	if r.Current != 0 || r.Best != 2 || r.Week != 1 {
		t.Fatal("缺勤不清空旧纪录", r)
	}
	r = GrowthRhythm(days, now, nil, 0, 127)
	if !r.Resting || r.Current != 2 || r.Week != 1 || r.Target != 3 {
		t.Fatal("休息日不得虚构打卡", r)
	}
	leave.Return = ""
	resume := BreakRevision{BreakRequest: BreakRequest{ID: "resume", Parents: []string{"holiday"}, Mode: "resume", Zone: loc.String()}, At: now.Unix(), Seq: 2}
	if got := GrowthRhythm(days, now, []BreakRevision{resume, leave}, 2, 64); got.Current != 2 || got.Resting {
		t.Fatal("乱序恢复", got)
	}
}

// TestGrowthArchive 接收测试上下文，无返回值。核对同日关联筛选、真实通过、解决旧错、私有来源和重叠专注，任何重复或泄露都失败。
func TestGrowthArchive(t *testing.T) {
	at := time.Date(2026, 4, 20, 0, 0, 0, 0, time.UTC)
	// pass 接收作答和题目标识，返回具备独立复测凭据的事实，模拟同一知识点下两道不同题目。
	pass := func(id, slug string) AttemptFact {
		return AttemptFact{ID: id, Slug: slug, At: at.Unix() + 3, Retest: true, Grade: "good", Assessment: &Assessment{Run: &Verification{At: at.Unix() + 2, Result: "passed", Samples: 1}}}
	}
	attempts := []AttemptFact{{ID: "fail", Slug: "one", Grade: "again", At: at.Unix()}, pass("ok", "one"), pass("another", "two"), pass("hidden", "private")}
	in := GrowthInput{Excluded: map[string]bool{"hidden": true}}
	in.Facts = IndexTraining(attempts, nil)
	g := Goal{Title: "目标"}
	for _, id := range []string{"fail", "ok", "another"} {
		g.Nodes = append(g.Nodes, Node{ID: id, ConceptID: "proof", Concept: "归纳", Record: &GoalRecord{Kind: "attempt", ID: id}})
	}
	in.Goals = []Projection{{ID: "g", Goal: g}}
	for _, id := range []string{"a", "b"} {
		in.Sessions = append(in.Sessions, &Session{ID: id, Focus: Focus{Started: at.Unix(), Task: Task{Goal: "g", Ref: "ok"}}, Seconds: 15, Spans: []Span{{From: at.Unix(), To: at.Unix() + 15}}})
	}
	now := at.Add(time.Hour)
	a := in.Archive(now)
	s := GrowthScope{From: "2026-04-20", To: "2026-04-20", Goal: "g", Concept: "proof"}
	rows, err := a.Select(s, now)
	if err != nil || len(rows) != 5 || len(a.Rows) != 5 {
		t.Fatal(err, rows)
	}
	totals, _ := GrowthStats(rows, now)
	if totals.Days != 1 || totals.Seconds != 15 || totals.Verified != 2 || totals.Resolved != 1 || len(a.GrowthTopics()) != 1 {
		t.Fatal(totals)
	}
	raw, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatal("私人来源进入时间线", err)
	}
	in.Hidden = map[string]bool{GrowthKey("attempt", "ok"): true}
	a = in.Archive(now)
	totals, _ = GrowthStats(a.Rows, now)
	if totals.Resolved != 0 || len(a.GrowthTopics()) != 0 {
		t.Fatal("档案保留了已移除的证明")
	}
	s.Goal = "missing"
	if rows, err = a.Select(s, now); err != nil || len(rows) != 0 {
		t.Fatal("失效目标不应匹配全部活动")
	}
	s.To = "2026-01-01"
	if _, err = a.Select(s, now); err == nil {
		t.Fatal("倒序范围应拒绝")
	}
}
