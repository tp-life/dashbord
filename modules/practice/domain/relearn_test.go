// 用固定的乱序操作验证重练的合并规则，无数据库、网络与时钟依赖。
package domain

import (
	"strings"
	"testing"
)

// TestReplayRelearn 接收测试上下文 t，无返回值。同秒双端完成、定向撤销、延迟到达及数据冲突处理错误时失败。
func TestReplayRelearn(t *testing.T) {
	root := RelearnEvent{ID: "00000000-0000-4000-8000-000000000001", Card: "c", Version: strings.Repeat("a", 64), Action: "start", Order: 1}
	root.Review = root.ID
	// event 接收序号 n、动作 action 与可选目标 target，返回与同一评分关联的测试事件，无错误。
	event := func(n, action, target string) RelearnEvent {
		e := root
		e.ID = root.ID[:35] + n
		e.Action = action
		e.Target = target
		e.Order = 2
		return e
	}
	a := event("2", "finish", "")
	b := event("3", "finish", "")
	repeat := event("4", "repeat", "")
	undoA := event("5", "undo", a.ID)
	undoB := event("6", "undo", b.ID)
	undoRepeat := event("7", "undo", repeat.ID)
	rows := []RelearnEvent{undoA, b, root, repeat, repeat}
	if state, err := ReplayRelearn(rows); err != nil || !state.Incomplete {
		t.Fatal(state, err)
	}
	rows = append(rows, a)
	if state, err := ReplayRelearn(rows); err != nil || state.Incomplete || !state.Finished || state.Repeats != 1 {
		t.Fatal(state, err)
	}
	rows = append(rows, undoB)
	if state, err := ReplayRelearn(rows); err != nil || state.Incomplete || state.Finished || state.Order != 2 {
		t.Fatal(state, err)
	}
	rows = append(rows, undoRepeat)
	if state, err := ReplayRelearn(rows); err != nil || state.Order != 1 || state.Repeats != 0 {
		t.Fatal(state, err)
	}
	invalid := event("8", "repeat", "")
	invalid.Cloze = 2
	for _, bad := range []RelearnEvent{invalid, event("9", "undo", undoA.ID), event("2", "repeat", "")} {
		if _, err := ReplayRelearn(append(rows, bad)); err == nil {
			t.Fatal("错误的重练步骤未被拒绝", bad)
		}
	}
}
