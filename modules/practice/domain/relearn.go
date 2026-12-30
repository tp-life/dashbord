// 临时重练聚合以一次正式的「忘了」为边界。只记录顺序、完成与撤销，不生成新的正式成绩或掌握证据。
package domain

import (
	"errors"
	"strings"
)

// RelearnEvent 是不可变操作。版本只绑定作答时的卡面，不能在题干变更后把旧进度解释为新题的重练。
type RelearnEvent struct {
	ID      string `json:"id"`
	Review  string `json:"review_id"`
	Card    string `json:"card_id"`
	Cloze   int    `json:"cloze"`
	Version string `json:"version"`
	Action  string `json:"action"`
	Target  string `json:"target,omitempty"`
	Order   int64  `json:"order"`
}

// RelearnState 仅供展示。Order 用于把再次忘记的单元移到队尾，不能作为覆盖其他设备操作的依据。
type RelearnState struct {
	Root       RelearnEvent
	Order      int64
	Repeats    int
	Finished   bool
	Incomplete bool
}

// Validate 无参数，检查事件自身的引用、版本和顺序，返回格式错误或空。乱序到达时暂不要求父项可见。
func (e RelearnEvent) Validate() error {
	if len(e.ID) != 36 || len(e.Review) != 36 || e.Card == "" || e.Cloze < 0 || len(e.Version) != 64 || strings.Trim(e.Version, "0123456789abcdef") != "" || e.Order <= 0 || e.Order > 9007199254740991 {
		return errors.New("重练操作缺少卡面版本、评分或有效顺序")
	}
	if (e.ID == e.Review) != (e.Action == "start") {
		return errors.New("重练起点与评分标识不符")
	}
	switch e.Action {
	case "start", "repeat", "finish":
		if e.Target != "" {
			return errors.New("普通重练不能撤销其他操作")
		}
	case "undo":
		if len(e.Target) != 36 || e.Target == e.ID || e.Target == e.Review {
			return errors.New("请选择要撤销的重练步骤")
		}
	default:
		return errors.New("未知重练动作")
	}
	return nil
}

// ReplayRelearn 接收同一评分下的乱序事件 rows，返回重练状态。缺项时暂停派发，标识复用或跨单元撤销返回错误。
func ReplayRelearn(rows []RelearnEvent) (RelearnState, error) {
	var state RelearnState
	events := map[string]RelearnEvent{}
	undone := map[string]bool{}
	for _, e := range rows {
		if err := e.Validate(); err != nil {
			return state, err
		}
		first := rows[0]
		if e.Review != first.Review || e.Card != first.Card || e.Cloze != first.Cloze || e.Version != first.Version {
			return state, errors.New("重练记录不属于同一评分和卡面")
		}
		if old, ok := events[e.ID]; ok && old != e {
			return state, errors.New("重练操作号被重复使用")
		}
		events[e.ID] = e
		if e.Action == "start" {
			state.Root = e
		}
		if e.Action == "undo" {
			undone[e.Target] = true
		}
	}
	state.Incomplete = state.Root.ID == ""
	// 先收集所有撤销，再折叠有效操作。并发完成各自独立，撤销仅取消本人所选的一步，不能清除另一端的完成。
	for id := range undone {
		step, ok := events[id]
		if !ok {
			state.Incomplete = true
			continue
		}
		if step.Action != "repeat" && step.Action != "finish" {
			return state, errors.New("撤销目标必须是原始重练步骤")
		}
	}
	for _, e := range events {
		if undone[e.ID] || e.Action == "undo" {
			continue
		}
		state.Order = max(state.Order, e.Order)
		if e.Action == "repeat" {
			state.Repeats++
		}
		if e.Action == "finish" {
			state.Finished = true
		}
	}
	return state, nil
}
