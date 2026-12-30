// 主动建议的领域边界验证，使用固定的虚构时间与作答，不调用存储、推送或模型。
package domain

import (
	"testing"
	"time"
)

// TestAdvicePolicy 接收测试上下文，无返回值。以相同偏好比较各档许可、午夜时间边界、频次和乱序版本，放宽限制即失败。
func TestAdvicePolicy(t *testing.T) {
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	r := AdviceRule{ID: "11111111-1111-4111-8111-111111111111", Level: "standard", Personalized: true, Limit: 2, From: "22:00", Until: "08:00", Seq: 1}
	p, err := ReplayAdvice([]AdviceRule{r})
	if err != nil || p.Quiet(now) || !p.Quiet(now.Add(-time.Second)) || !p.Quiet(now.Add(14*time.Hour)) {
		t.Fatal(p, err)
	}
	for i, level := range adviceLevels {
		p.Level = level
		if !p.Allows("manual", false) || p.Allows("home", false) != (i >= 1) || p.Allows("finish", false) != (i >= 2) || p.Allows("notify", true) != (i >= 3) || p.Allows("notify", false) {
			t.Fatal(level)
		}
	}
	p.Personalized = false
	if p.Allows("home", false) || p.Allows("finish", false) || p.Allows("notify", true) || !p.Allows("manual", false) {
		t.Fatal("关闭行为推荐未生效")
	}
	p.Personalized = true
	tips := []AdviceTip{{Key: "a"}, {Key: "b"}}
	log := []AdviceDelivery{{Reason: "a", At: now.Unix() - 7200}}
	if next := p.SelectAdvice(now, tips, log); next == nil || next.Key != "b" {
		t.Fatal("同因去重未寻找下一条")
	}
	if p.SelectAdvice(now.Add(-time.Second), tips, log) != nil {
		t.Fatal("提前打断")
	}
	log = append(log, AdviceDelivery{Reason: "c", At: now.Unix() - 10800})
	if p.SelectAdvice(now, tips, log) != nil {
		t.Fatal("超过当日上限")
	}
	r.Seq = 2
	r.Parents = []string{r.ID}
	r.ID = "22222222-2222-4222-8222-222222222222"
	if partial, err := ReplayAdvice([]AdviceRule{r}); err != nil || !partial.Incomplete || partial.Allows("home", false) {
		t.Fatal(partial, err)
	}
}

// TestAdviceSignals 接收测试上下文，无返回值。验证考试、休假、专注的优先顺序及连续独立完成和辅助作答的区别。
func TestAdviceSignals(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	p, _ := ReplayAdvice(nil)
	c := AdviceContext{Policy: p, Now: now, Drills: DrillBoard{Attempts: map[string]*Submission{}}}
	session := DrillState{Head: "S", Set: &DrillSet{Mode: "exam"}, Current: &ExerciseVersion{}, Deadline: now.Unix() + 10, Paused: true}
	c.Drills.Sessions = []DrillState{session}
	if c.Holds() == "" || !c.Examining() {
		t.Fatal("暂停的考试仍可获取提示")
	}
	c.Break.Paused = true
	c.Drills.Sessions = nil
	if c.Holds() == "" {
		t.Fatal("休假时打断学习")
	}
	c.Break.Paused = false
	c.Sessions = []*Session{{Focus: Focus{Started: now.Unix() - 90, Mode: "deep"}}}
	if c.Holds() == "" {
		t.Fatal("打断专注")
	}
	c.Sessions = nil
	session.Current = nil
	session.Results = []string{"1", "2", "3"}
	c.Drills.Sessions = []DrillState{session}
	for _, id := range session.Results {
		c.Drills.Attempts[id] = &Submission{ID: id, Status: "passed", Question: ExerciseVersion{ID: id}, At: now.Unix()}
	}
	if tips := c.Tips("S"); len(tips) != 1 || tips[0].Mode != "practice" || tips[0].Kind != "transfer" {
		t.Fatal(tips)
	}
	c.Drills.Attempts["2"].Help = 1
	if len(c.Tips("S")) != 0 {
		t.Fatal("计入了辅助作答")
	}
	for _, id := range []string{"1", "2"} {
		v := c.Drills.Attempts[id]
		v.Status = "failed"
		v.Question.ID = "same"
	}
	if tips := c.Tips(""); len(tips) != 1 || tips[0].Kind != "repeat" || tips[0].Mode != "principles" {
		t.Fatal(tips)
	}
	c.Policy.Choices = []AdviceRule{{Mode: "analogy"}}
	if tips := c.Tips(""); len(tips) != 1 || tips[0].Mode != "analogy" {
		t.Fatal("未沿用教学偏好", tips)
	}
}
