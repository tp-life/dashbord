// 今日建议只传作答号。用户进入专项后，按当前学习事实核对原题与同类候选，不将建议页的旧结论当作开卷许可。
package domain

import (
	"cmp"
	"slices"
)

// RetryChoice 给出一个已确认错因下的有序作答号。第一条始终来自用户点开的建议，后续由用户自选是否一并复测。
type RetryChoice struct {
	Cause string   `json:"cause"`
	IDs   []string `json:"ids"`
}

// WeakFocus 是原作答在当前训练快照内的复测选项。多个未完成分支并列保留，不依靠墙钟替用户决定继续哪一个。
type WeakFocus struct {
	ID      string        `json:"id"`
	Active  []string      `json:"active"`
	Choices []RetryChoice `json:"choices"`
}

// retryable 接收原作答指针 s、已交卷集合 finished 与正在进行的复测集合 active，返回能否新开复测，无外部错误。
// 诊断及未来时间不会形成真实失败，未交卷不能经深链提前揭晓结果。
func retryable(s *Submission, finished, active map[string]bool) bool {
	return s != nil && finished[s.ID] && !active[s.ID] && !s.Diagnostic && !s.Resolved && (s.Status == "failed" || s.Status == "assisted")
}

// FocusWeakness 接收建议中的作答号 id，基于已解析复核的快照返回复测入口。来源失效、尚未交卷或同步未完成返回空，无写入或错误。
// 已解决时保留定位供核对。正在复测时仅列现有会话，不创建第二份相同练习。
func (board DrillBoard) FocusWeakness(id string) *WeakFocus {
	source := board.Attempts[id]
	if source == nil || source.Diagnostic || board.Incomplete || source.Status != "failed" && source.Status != "assisted" {
		return nil
	}
	finished, active := board.retryProgress()
	if !finished[id] {
		return nil
	}
	focus := &WeakFocus{ID: id, Active: []string{}, Choices: []RetryChoice{}}
	if source.Resolved {
		return focus
	}
	if active[id] {
		for _, session := range board.Sessions {
			if session.Current != nil && session.Set.Mode == "retest" && slices.Contains(session.Set.Retry[len(session.Results):], id) {
				focus.Active = append(focus.Active, session.Head)
			}
		}
		return focus
	}
	// 未归因只推荐本题，不能把没有分类的两份困难当作相同错因。跨题时优先最近失败，排除已在复测中的作答。
	others := []*Submission{}
	if len(source.Attribution.Kinds) > 0 {
		for _, s := range board.Attempts {
			if s.Concept == source.Concept && s.Scene == source.Scene && s.Question.ID != source.Question.ID && retryable(s, finished, active) {
				others = append(others, s)
			}
		}
		// 比较两次失败的时间和稳定操作号，返回排序方向。相同时间的离线作答也能跨端重建相同候选，无异常。
		slices.SortFunc(others, func(a, b *Submission) int { return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.ID, b.ID)) })
	}
	for _, kind := range source.causeGroups() {
		choice := RetryChoice{Cause: kind, IDs: []string{id}}
		seen := map[string]bool{}
		for _, s := range others {
			if seen[s.Question.ID] || !slices.Contains(s.causeGroups(), kind) {
				continue
			}
			choice.IDs = append(choice.IDs, s.ID)
			seen[s.Question.ID] = true
			if len(choice.IDs) == 50 {
				break
			}
		}
		focus.Choices = append(focus.Choices, choice)
	}
	return focus
}
