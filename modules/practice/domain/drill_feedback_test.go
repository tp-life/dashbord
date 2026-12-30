// 复测与跨日交卷的回归用例只使用学习域中的事件投影，不依赖主机时间和数据库。
package domain

import (
	"testing"
	"time"
)

// TestRetestReceipt 接收测试上下文 t，无返回值。部分交卷、跨场景、辅助或已失效的凭据误关原题时失败。
func TestRetestReceipt(t *testing.T) {
	q := ExerciseVersion{ID: "v1", Exercise: Exercise{Kind: "blank", Key: "7"}}
	fail := &Submission{ID: "origin", Session: "s", Question: q, Scene: "Go", At: 1, Status: "failed"}
	pass := &Submission{ID: "b", Session: "t", Question: q, Scene: "Go", At: 3, Status: "passed", Retest: true, RetryOf: "origin", Answer: "7"}
	set := &DrillSet{Mode: "retest", Items: []string{q.ID, "v2"}, Retry: []string{"origin", "other"}, Scene: "Go"}
	board := DrillBoard{Attempts: map[string]*Submission{"origin": fail, "b": pass}, Sessions: []DrillState{
		{Set: &DrillSet{Mode: "strict"}, Results: []string{"origin"}, At: 2},
		{Session: "t", Head: "b", Set: set, Results: []string{"b"}, Current: &ExerciseVersion{ID: "v2"}, At: 3},
	}}
	board.ResolveReviews(nil, time.Unix(6, 0))
	safe := board.FeedbackAttempts()["b"]
	if safe.Status != "pending" || safe.Answer != "" || safe.Question.Key != "" || fail.Resolved || pass.Answer != "7" || board.Submitted(6)["b"] != nil {
		t.Fatal("交卷前暴露答题结果或篡改原始记录")
	}
	focus := board.FocusWeakness(fail.ID)
	if focus == nil || len(focus.Active) != 1 || focus.Active[0] != "b" {
		t.Fatal("提前释放成组复测", focus)
	}
	cmd := DrillCommand{Action: "start", Set: &DrillSet{Mode: "retest", Items: []string{q.ID}, Retry: []string{"origin"}, Scene: "Go"}}
	if board.CheckRetest(cmd, nil) == nil {
		t.Fatal("直接开卷绕过进行中的分组")
	}
	// 两端同时完成。选择稳定的最早凭据；迟到的辅助会撤销该分支资格，仍可由另一份独立记录证明。
	second := *pass
	second.ID, second.Session = "a", "u"
	board.Attempts["a"] = &second
	board.Sessions[1].At, board.Sessions[1].Current = 5, nil
	board.Sessions = append(board.Sessions, DrillState{Session: "u", Set: cmd.Set, At: 5, Results: []string{"a"}})
	board.ResolveReviews(nil, time.Unix(4, 0))
	if fail.Resolved {
		t.Fatal("提前引用次日交卷")
	}
	board.ResolveReviews(nil, time.Unix(5, 0))
	if !fail.Resolved || fail.Resolution != "a" || fail.ResolvedAt != 5 {
		t.Fatal("同秒凭据不稳定", fail)
	}
	second.Help = 2
	board.ResolveReviews(nil, time.Unix(5, 0))
	if fail.Resolution != "b" {
		t.Fatal("未改用有效凭据", fail)
	}
	pass.Scene = "其他"
	board.ResolveReviews(nil, time.Unix(5, 0))
	if fail.Resolved || fail.Resolution != "" || fail.ResolvedAt != 0 {
		t.Fatal("跨场景或有辅助仍然解决", fail)
	}
}

// TestReportDrillMidnight 接收测试上下文 t，无返回值。检查跨零点交卷恰好结算一次，已交卷的公共前缀不因分叉重复。
func TestReportDrillMidnight(t *testing.T) {
	now := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
	midnight := now.Unix() - 3600
	in := ReportInput{Drills: DrillBoard{Attempts: map[string]*Submission{
		"x": {ID: "x", At: midnight - 1, Status: "passed"}, "y": {ID: "y", At: midnight, Status: "failed"},
	}, Sessions: []DrillState{{At: midnight, Results: []string{"x", "y"}, Set: &DrillSet{Mode: "exam"}}, {At: midnight + 1, Results: []string{"x"}, Set: &DrillSet{Mode: "exam"}, Current: &ExerciseVersion{ID: "next"}}}}}
	for date, want := range map[string]int{"2026-12-19": 0, "2026-12-20": 2} {
		report, err := in.BuildReport(ReportScope{Day: Day{Date: date, Zone: "UTC"}, Kind: "daily"}, now)
		if err != nil || report.Stats.Attempts != want {
			t.Fatal(date, report.Stats, err)
		}
	}
}
