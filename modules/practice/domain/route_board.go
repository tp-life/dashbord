// 看板按实际学习与同场景证据组织步骤。列位置是只读计算结果，不能通过改标题、移动目录或拖拽生成成绩。
package domain

import (
	"time"
)

// BoardEntry 只传递列标识、场景等级和当前判断依据。原作答和复核材料留在掌握度页。
type BoardEntry struct {
	Column string `json:"column"`
	Level  int    `json:"level"`
	Reason string `json:"reason"`
}

// boardEntry 接收工作进度和场景掌握度，返回单步看板位置，无错误。优先保留明确跳过选择及需要复核的风险。
// 采用 L4 熟练作为已掌握门槛，单次通过不能进入该列。待复习仅表示建议重新验证，不改动卡片排期。
func boardEntry(state string, m Mastery) BoardEntry {
	entry := BoardEntry{Column: "todo", Level: m.Level}
	attention := m.Attention()
	switch {
	case state == "skipped":
		entry.Column = "skipped"
	case attention.Priority != 0:
		entry.Column = "review"
		entry.Reason = attention.Reason
	case m.Level >= 4:
		entry.Column = "mastered"
		entry.Reason = "已跨日独立通过陌生变式"
	case state == "done":
		entry.Column = "review"
		entry.Reason = "步骤已完成，仍需验证掌握度"
	case state == "learning" || m.Level > 0:
		entry.Column = "learning"
	}
	return entry
}

// RouteBoard 接收当前目标、节点进度、证据事件、训练事实和评估时间，返回按稳定节点号索引的列与依据。
// 同一目标中的重复知识点只评估一次，跨目标使用相同概念时仍按各自学科区分应用证据，不产生写入或外部错误。
func (g Goal) RouteBoard(progress map[string]NodeProgress, events []Evidence, facts TrainingFacts, now time.Time) map[string]BoardEntry {
	scene := g.Scene()
	byConcept := map[string][]Evidence{}
	for _, e := range events {
		byConcept[e.Concept] = append(byConcept[e.Concept], e)
	}
	results := map[string]Mastery{}
	board := map[string]BoardEntry{}
	for _, n := range g.Nodes {
		m, ok := results[n.ConceptID]
		if n.ConceptID != "" && !ok {
			m = EvaluateMastery(byConcept[n.ConceptID], facts, scene, now)
			results[n.ConceptID] = m
		}
		board[n.ID] = boardEntry(progress[n.ID].State, m)
	}
	return board
}
