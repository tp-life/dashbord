// 工作台与学习页共用路线和日历规则。测试固定输入，独立核对优先级、不同场景及夏令时日界。
package domain

import (
	"testing"
	"time"
)

// TestHomeGoalProgress 接收测试上下文 t，无返回值。跳过混入完成数、进行中目标被挤到末尾或暂停目标泄漏时失败。
func TestHomeGoalProgress(t *testing.T) {
	goals := []Projection{
		{ID: "later", Goal: Goal{Status: "active", Nodes: []Node{{ID: "a", Title: "普通步骤"}}}},
		{ID: "soon", Goal: Goal{Status: "active", Deadline: "2026-01-01", Nodes: []Node{{ID: "b", Title: "即将截止"}}}},
		{ID: "pending", Goal: Goal{Status: "active", Nodes: []Node{{ID: "p", Title: "先看这里"}, {ID: "s", SkipReason: "已有基础"}, {ID: "c", Title: "继续"}, {ID: "d"}}}},
		{ID: "paused", Goal: Goal{Status: "paused"}},
		{ID: "removed", Goal: Goal{Status: "trashed"}},
		{ID: "branch", Goal: Goal{Status: "active"}, Conflicts: []string{"other"}},
	}
	events := []StudyEvent{
		{ID: "start", Focus: &Focus{Task: Task{Kind: "route", Goal: "pending", Ref: "c"}}},
		{ID: "end", Focus: &Focus{Task: Task{Kind: "route", Goal: "pending", Ref: "d"}}},
		{ID: "finish", Point: &Checkpoint{Session: "end", Done: true}},
	}
	rows := HomeGoals(goals, events)
	want := HomeGoal{ID: "pending", Total: 4, Skipped: 1, Done: 1, Next: "继续", Learning: true}
	if len(rows) != 3 || rows[0] != want || rows[1].ID != "soon" || rows[2].ID != "later" {
		t.Fatal(rows)
	}
}

// TestHomeConceptScope 接收测试上下文 t，无返回值。禁止用图谱中的其他目标别名、合并前分数或未开始的步骤替代当前学习场景。
func TestHomeConceptScope(t *testing.T) {
	goals := []Projection{
		{ID: "a", Goal: Goal{Status: "active", Nodes: []Node{{ID: "n", Concept: "队列"}, {ID: "m", Concept: "尚未学习"}}}},
		{ID: "b", Goal: Goal{Status: "archived", Nodes: []Node{{ID: "n", Concept: "隐藏名称"}}}},
	}
	uses := []KnowledgeUse{
		{Goal: "b", Node: "n", Scene: "归档", State: "done"},
		{Goal: "a", Node: "m", Scene: "入门", State: "ready"},
		{Goal: "a", Node: "n", Scene: "已跳过", State: "skipped", Level: 3},
		{Goal: "a", Node: "n", Scene: "前置", State: "blocked", Level: 1},
		{Goal: "a", Node: "n", Scene: "应用", State: "done", Level: 3},
		{Goal: "a", Node: "n", Scene: "原理", State: "learning"},
		{Goal: "a", Node: "n", Scene: "原理", State: "learning"},
	}
	graph := KnowledgeMap{Redirects: map[string]string{"old": "queue"}, Points: []KnowledgePoint{
		{ID: "old", Uses: uses}, {ID: "queue", Names: []string{"隐藏名称"}, Uses: uses},
	}}
	rows := graph.HomeConcepts(goals)
	if len(rows) != 2 || rows[0].ID != "queue" || rows[0].Scene != "原理" || rows[0].Name != "队列" || rows[1].Level != 3 {
		t.Fatal(rows)
	}
}

// TestHomeDaysCalendar 接收测试上下文 t，无返回值。跨越当地夏令时切换仍须从周一开始、包含今天、排除未来且每天恰好一格。
func TestHomeDaysCalendar(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{time.Date(2026, 3, 9, 0, 15, 0, 0, zone), time.Date(2026, 11, 1, 23, 45, 0, 0, zone)} {
		day := now.Format(time.DateOnly)
		rows := HomeDays(now, map[string]int{day: 3})
		if len(rows) < 64 || len(rows) > 70 || rows[len(rows)-1] != (HomeDay{Date: day, Count: 3}) {
			t.Fatal(rows)
		}
		start, err := time.Parse(time.DateOnly, rows[0].Date)
		if err != nil || start.Weekday() != time.Monday {
			t.Fatal(start, err)
		}
		for i, row := range rows {
			if row.Date != start.AddDate(0, 0, i).Format(time.DateOnly) {
				t.Fatal(i, row)
			}
		}
	}
}
