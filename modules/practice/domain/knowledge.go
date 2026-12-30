// 路线知识图谱是学习目标、步骤与掌握证据的只读投影。索引随同步或恢复重新生成，不拥有原资料，也不生成新的成绩。
package domain

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// KnowledgeUse 对应一个目标内的一次引用。来源是学习者手填的位置，不代表已验证或有权读取的外部内容。
type KnowledgeUse struct {
	Version string   `json:"version"`
	Goal    string   `json:"goal"`
	Title   string   `json:"title"`
	Scene   string   `json:"scene"`
	Status  string   `json:"status"`
	Node    string   `json:"node"`
	Step    string   `json:"step"`
	Source  string   `json:"source"`
	State   string   `json:"state"`
	Level   int      `json:"level"`
	Before  []string `json:"before,omitempty"`
	After   []string `json:"after,omitempty"`
}

// KnowledgePoint 聚合稳定概念号相同的引用。别名只用于展示和检索，不改变名称、来源及所属目标。
type KnowledgePoint struct {
	ID    string         `json:"id"`
	Names []string       `json:"names"`
	Uses  []KnowledgeUse `json:"uses"`
}

// KnowledgeMap 只保留有稳定标识的概念。无知识点的旧步骤仍可按来源检索，不能按文本推断概念身份。
type KnowledgeMap struct {
	Redirects map[string]string `json:"redirects,omitempty"`
	Relations []RelationState   `json:"relations"`
	Points    []KnowledgePoint  `json:"points"`
	Unlinked  []KnowledgeUse    `json:"unlinked"`
}

// Scene 返回当前目标的评估场景，无参数或错误。与证据输入的长度约束保持一致，中文按字符截断。
func (g Goal) Scene() string {
	scene := []rune(strings.TrimSpace(g.Subject))
	return string(scene[:min(80, len(scene))])
}

// BuildKnowledge 接收目标投影、有序学习记录、证据、训练事实和统一评估时间，返回可重建的图谱，无写入或外部错误。
// 跨目标只统一概念身份。前置边保留目标和步骤语境，即使不同路线顺序相反，也不拼成全局依赖环。
func BuildKnowledge(goals []Projection, history []StudyEvent, events []Evidence, facts TrainingFacts, now time.Time) KnowledgeMap {
	result := KnowledgeMap{Points: []KnowledgePoint{}, Unlinked: []KnowledgeUse{}}
	progress := RouteProgress(goals, history)
	indices := map[string]int{}
	levels := map[[2]string]int{}
	evidence := map[string][]Evidence{}
	for _, event := range events {
		evidence[event.Concept] = append(evidence[event.Concept], event)
	}
	for _, projection := range goals {
		g := projection.Goal
		if g.Status == "trashed" {
			continue
		}
		scene := g.Scene()
		// 使用本目标的步骤号解析边，避免跨目标重名或重复步骤号串线。没有概念的中间步骤不能推断为直接关系。
		ids := map[string]string{}
		before, after := map[string][]string{}, map[string][]string{}
		for _, node := range g.Nodes {
			ids[node.ID] = node.ConceptID
		}
		for _, node := range g.Nodes {
			if node.ConceptID == "" {
				continue
			}
			seen := map[string]bool{}
			for _, parent := range node.Requires {
				from := ids[parent]
				if from == "" || from == node.ConceptID {
					continue
				}
				if !seen[from] {
					before[node.ID] = append(before[node.ID], from)
					seen[from] = true
				}
				if !slices.Contains(after[parent], node.ConceptID) {
					after[parent] = append(after[parent], node.ConceptID)
				}
			}
		}
		for _, node := range g.Nodes {
			use := KnowledgeUse{Version: projection.Version, Goal: projection.ID, Title: g.Title, Scene: scene, Status: g.Status, Node: node.ID, Step: node.Title, Source: strings.TrimSpace(node.Source), State: progress[projection.ID][node.ID].State, Before: before[node.ID], After: after[node.ID]}
			id := node.ConceptID
			if id == "" {
				if use.Source != "" {
					result.Unlinked = append(result.Unlinked, use)
				}
				continue
			}
			index, ok := indices[id]
			if !ok {
				index = len(result.Points)
				indices[id] = index
				result.Points = append(result.Points, KnowledgePoint{ID: id})
			}
			// 每个概念和场景只重算一次。路线完成、手动标记和其他场景的训练不会直接提高本场景等级。
			key := [2]string{id, scene}
			if _, ok := levels[key]; !ok {
				levels[key] = EvaluateMastery(evidence[id], facts, scene, now).Level
			}
			use.Level = levels[key]
			point := &result.Points[index]
			if !slices.Contains(point.Names, node.Concept) {
				point.Names = append(point.Names, node.Concept)
			}
			point.Uses = append(point.Uses, use)
		}
	}
	return result
}

// MaterialSelection 只携带选择时的目标版本和步骤标识。客户端不能把外部路径或自行构造的授权当作学习资料。
type MaterialSelection struct {
	Goal    string `json:"goal"`
	Version string `json:"version"`
	Node    string `json:"node"`
}

// MaterialPreview 是只读的目标草案与范围提示。遗漏的前置条件只计算数量，不将未选中步骤的正文带入新目标。
type MaterialPreview struct {
	Goal    Goal `json:"goal"`
	Missing int  `json:"missing"`
}

// DraftFromMaterials 接收当前目标投影、用户按顺序选定的资料位置和步骤号生成器，返回草案及未选前置的数量。
// 选择失效、重复、版本变化或超过单目标容量时整体拒绝，防止在用户没有察觉时改变选取范围。
func DraftFromMaterials(goals []Projection, selection []MaterialSelection, next func() string) (MaterialPreview, error) {
	var zero MaterialPreview
	if len(selection) < 1 || len(selection) > 200 {
		return zero, errors.New("请选择 1 至 200 个资料位置")
	}
	current := map[string]Projection{}
	for _, p := range goals {
		if p.Goal.Status != "trashed" {
			current[p.ID] = p
		}
	}
	draft := Goal{Status: "active", Minutes: 25, Title: "资料研习", Criteria: "独立解释所选资料的要点，并用一个新例子验证", Accepted: []string{}}
	ids := map[[2]string]string{}
	for _, ref := range selection {
		p, ok := current[ref.Goal]
		if !ok || p.Version != ref.Version || ref.Version == "" {
			return zero, errors.New("所选资料的路线已变化，请刷新后重新选择")
		}
		key := [2]string{ref.Goal, ref.Node}
		if _, exists := ids[key]; exists {
			return zero, errors.New("不要重复选择同一资料位置")
		}
		ids[key] = next()
		if draft.Subject == "" {
			draft.Subject = p.Goal.Subject
		} else if draft.Subject != p.Goal.Subject {
			draft.Subject = "跨学科研习"
		}
	}
	// 先为全部步骤分配新编号，再还原已选范围内的边。前置可能晚于后继被选择，不得按点击顺序推断依赖。
	missing := map[[2]string]bool{}
	for _, ref := range selection {
		p := current[ref.Goal]
		found := false
		for _, node := range p.Goal.Nodes {
			if node.ID != ref.Node || strings.TrimSpace(node.Source) == "" {
				continue
			}
			found = true
			// 只复制用户明确选择的定位、概念和学习要求。历史引用、完成状态、章节归属、跳过原因和验收结果均由原目标持有。
			copy := Node{ID: ids[[2]string{ref.Goal, node.ID}], Title: node.Title, Source: node.Source, Concept: node.Concept, ConceptID: node.ConceptID, Minutes: node.Minutes, Requires: []string{}}
			for _, parent := range node.Requires {
				key := [2]string{ref.Goal, parent}
				if id, ok := ids[key]; ok {
					copy.Requires = append(copy.Requires, id)
				} else {
					missing[key] = true
				}
			}
			draft.Nodes = append(draft.Nodes, copy)
			break
		}
		if !found {
			return zero, errors.New("资料位置已失效，请重新选择")
		}
	}
	title := []rune(draft.Nodes[0].Title)
	draft.Title += " · " + string(title[:min(len(title), 100)])
	if err := draft.Validate(); err != nil {
		return zero, err
	}
	return MaterialPreview{Goal: draft, Missing: len(missing)}, nil
}
