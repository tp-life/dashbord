// 卡片引用记录在学习资料的修订链中。操作所在的修订就是引用时的定位快照，之后改版、恢复资料或更新个人进度均不改写出处。
package domain

import (
	"errors"
	"slices"
	"strings"
)

// CardCitation 是对一张普通知识卡的一次引用或解除声明。只保留稳定编号，不把卡片正文、评分或面试内容写入资料。
type CardCitation struct {
	Clip        MediaClip `json:"clip,omitzero"`
	Section     string    `json:"section,omitempty"`
	Card        string    `json:"card"`
	Detach      bool      `json:"detach"`
	CreationKey string    `json:"creation_key,omitempty"`
}

// CitationState 返回同一张卡仍未被后继声明取代的操作号。存在相互矛盾的并行操作时，需要用户明确核对。
type CitationState struct {
	Card     string   `json:"card"`
	Heads    []string `json:"heads"`
	Conflict bool     `json:"conflict"`
}

// sameCitation 接收两次可选声明，返回引用内容是否相同，无外部错误。请求防重不能把关联和普通资料保存混为一谈。
func sameCitation(a, b *CardCitation) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// projectCitations 接收因果链完整的资料历史及其索引，返回按卡号排列的有效引用，无外部错误。
// 同一张卡只覆盖自己看过的旧声明。合并资料的其他字段不会顺带解决引用争议，解绑与另一端改定位并发时保留双方。
func projectCitations(history []MaterialRevision, index map[string]MaterialRevision) []CitationState {
	byCard := map[string][]string{}
	var cards []string
	for _, r := range history {
		if r.Citation == nil {
			continue
		}
		id := r.Citation.Card
		if len(byCard[id]) == 0 {
			cards = append(cards, id)
		}
		byCard[id] = append(byCard[id], r.ID)
	}
	slices.Sort(cards)
	var out []CitationState
	for _, card := range cards {
		ids := byCard[card]
		// 从全部声明的父项向前走。每张卡的同一祖先最多访问一次，只有一个声明时无需遍历整份资料。
		covered := map[string]bool{}
		if len(ids) > 1 {
			var stack []string
			for _, id := range ids {
				stack = append(stack, index[id].Parents...)
			}
			for len(stack) > 0 {
				id := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if covered[id] {
					continue
				}
				covered[id] = true
				stack = append(stack, index[id].Parents...)
			}
		}
		state := CitationState{Card: card}
		var anchor MaterialRevision
		for _, id := range ids {
			if covered[id] {
				continue
			}
			r := index[id]
			if len(state.Heads) == 0 {
				anchor = r
			} else if anchor.Citation.Detach != r.Citation.Detach || !r.Citation.Detach && (r.Value.Source != anchor.Value.Source || r.Citation.Section != anchor.Citation.Section || r.Citation.Clip != anchor.Citation.Clip) {
				state.Conflict = true
			}
			state.Heads = append(state.Heads, id)
		}
		if state.Conflict || !anchor.Citation.Detach {
			out = append(out, state)
		}
	}
	return out
}

// validateCitation 接收当前资料及操作，返回版本、卡号或状态错误。引用不能夹带改书目或恢复资料操作，失效资料仍可解绑。
func (s MaterialState) validateCitation(c MaterialCommand) error {
	if c.Citation == nil {
		return nil
	}
	if s.Status == "conflict" || s.Status == "incomplete" || !SameMaterial(s.Value, c.Value) || c.Removed != (s.Status == "removed") {
		return errors.New("请先核对资料，再单独修改卡片出处")
	}
	for _, ref := range s.Citations {
		if ref.Card != c.Citation.Card {
			continue
		}
		if c.Citation.Detach {
			return nil
		}
		if !ref.Conflict {
			for _, r := range s.History {
				if r.ID == ref.Heads[0] && r.Value.Source == c.Value.Source {
					return errors.New("该卡片已引用当前位置")
				}
			}
		}
	}
	if c.Citation.Detach {
		return errors.New("卡片已解除关联")
	}
	if s.Status != "active" {
		return errors.New("仅可引用可用资料")
	}
	return nil
}

// validCitation 接收声明和修订序号，返回格式是否合法，无外部错误。首版只登记资料，不能在移除时偷偷新增引用。
func validCitation(c *CardCitation, seq int64, removed bool) bool {
	if c != nil && c.Section != "" && (c.CreationKey == "" || len(c.Section) > 640 || strings.ContainsAny(c.Section, "\n\r\x00")) {
		return false
	}
	return c == nil || (c.CreationKey == "" || !c.Detach && len(c.CreationKey) == 64) && seq > 1 && (!removed || c.Detach) && len(c.Card) > 0 && len(c.Card) <= 128 && strings.TrimSpace(c.Card) == c.Card && !strings.ContainsAny(c.Card, "\n\r\t\x00")
}
