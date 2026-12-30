// 同义合并只改变图谱中的查找方式，不改写用户录入的目标、卡片、证据和关系端点。
// 每次追加时明确保留原编号，撤销无需反向猜测新内容属于哪一方。
package domain

import (
	"errors"
	"slices"
)

// SplitMove 指定从既有概念转到同义关系另一端的步骤。目标版本绑定打开预览时的内容，防止旧选择被应用到已改写的步骤。
type SplitMove struct {
	Goal    string `json:"goal"`
	Version string `json:"version"`
	Node    string `json:"node"`
	To      string `json:"to"`
}

// MergeChoice 是用户选择的同义关系和已见的分支。Merged 为真时将起点重定向至终点，为假时恢复独立展示。
type MergeChoice struct {
	Moves   []SplitMove `json:"moves,omitempty"`
	ID      string      `json:"id"`
	Edge    string      `json:"edge"`
	Parents []string    `json:"parents"`
	Merged  bool        `json:"merged"`
}

// MergeUse 保留受影响步骤的目标版本及原归属，防止用户预览后另一个设备改动位置却仍按旧范围确认。
type MergeUse struct {
	Goal    string `json:"goal"`
	Version string `json:"version"`
	Title   string `json:"title"`
	Node    string `json:"node"`
	Concept string `json:"concept"`
	Step    string `json:"step"`
	Source  string `json:"source"`
}

// MergeCard 是已有普通评分对应的卡片摘要。相同卡片的多个评分只展示一次，私密来源不参与解析。
type MergeCard struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// MergeImpact 是临时核对清单。证据按原始事件去重，复核、申诉及撤回仅参与版本检查，不能增加学习次数。
type MergeImpact struct {
	// 改派涉及的目标完整内容只在事务内使用，预览只传回目标名称和步骤，不暴露无关路线。
	Changes  []Revision          `json:"-"`
	Choice   MergeChoice         `json:"choice"`
	Value    RelationValue       `json:"value"`
	Uses     []MergeUse          `json:"uses"`
	Cards    []MergeCard         `json:"cards"`
	Evidence map[string]int      `json:"evidence"`
	Related  map[string][]string `json:"related"`
	Events   []string            `json:"events"`
	Reviews  []string            `json:"reviews"`
}

// CanEditRelation 接受当前历史和普通编辑请求，返回是否需要先进行合并预览的错误。并发分支只能裁决为未合并状态，之后可重新核对归属。
func CanEditRelation(rows []RelationRevision, cmd RelationCommand) error {
	if cmd.Merged {
		return errors.New("请先预览同义合并的影响")
	}
	for _, r := range rows {
		if r.Edge == cmd.Edge && r.Merged && slices.Contains(cmd.Parents, r.ID) {
			states, err := RelationHistory(rows)
			if err != nil {
				return err
			}
			for _, state := range states {
				if state.Edge == cmd.Edge && state.Status == "conflict" {
					return nil
				}
			}
			return errors.New("请先撤销合并再编辑同义关系")
		}
	}
	return nil
}

// PlanMerge 接收已见分支、当前目标、关系修订、证据和时间，返回核对清单、候选修订或过期、缺项、闭环错误。
// 用户确认和预览共用此规则，不能仅凭端点名字相同合并，也不能合并到另一个已合并的概念。
func PlanMerge(c MergeChoice, goals []Projection, rows []RelationRevision, events []Evidence, at int64) (MergeImpact, RelationRevision, error) {
	plan := MergeImpact{Choice: c, Uses: []MergeUse{}, Cards: []MergeCard{}, Evidence: map[string]int{}, Related: map[string][]string{}}
	var next RelationRevision
	states, err := ProjectRelations(goals, rows)
	if err != nil {
		return plan, next, err
	}
	for _, s := range states {
		if s.Edge != c.Edge {
			continue
		}
		last := s.History[len(s.History)-1]
		if last.Value.Kind != "synonym" || last.Merged == c.Merged || !slices.Equal(c.Parents, s.Heads) || s.Status == "incomplete" || s.Status == "conflict" || s.Status == "removed" || c.Merged && s.Status != "active" {
			return plan, next, errors.New("同义关系已变化或尚不可用，请重新核对")
		}
		plan.Value = last.Value
		break
	}
	if plan.Value.Kind == "" {
		return plan, next, errors.New("没有可核对的同义关系")
	}
	next, err = NextRelation(rows, RelationCommand{ID: c.ID, Edge: c.Edge, Parents: c.Parents, Value: plan.Value, Merged: c.Merged}, at)
	if err != nil {
		return plan, next, err
	}
	if c.Merged {
		if err = CheckRelation(goals, rows, next); err != nil {
			return plan, next, err
		}
	}
	if len(c.Moves) > 0 {
		if c.Merged {
			return plan, next, errors.New("只有撤销合并时可以调整步骤归属")
		}
		plan.Changes, err = splitSteps(c.Moves, goals, rows, next)
		if err != nil {
			return plan, next, err
		}
	}
	// involved 接收原知识点号，返回是否属于合并双方，不依赖重定向结果，无错误。
	involved := func(id string) bool { return id == plan.Value.From || id == plan.Value.To }
	reviews := map[string]bool{}
	for _, p := range goals {
		if p.Goal.Status == "trashed" {
			continue
		}
		for _, n := range p.Goal.Nodes {
			if !involved(n.ConceptID) {
				continue
			}
			plan.Uses = append(plan.Uses, MergeUse{p.ID, p.Version, p.Goal.Title, n.ID, n.ConceptID, n.Title, n.Source})
			if n.Record != nil && n.Record.Kind == "card_review" {
				reviews[n.Record.ID] = true
			}
		}
	}
	for _, s := range states {
		if s.Edge == c.Edge {
			continue
		}
		for _, r := range s.History {
			if slices.Contains(s.Heads, r.ID) && (involved(r.Value.From) || involved(r.Value.To)) {
				plan.Related[s.Edge] = s.Heads
			}
		}
	}
	seen := map[string]bool{}
	for _, e := range events {
		if !involved(e.Concept) || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		plan.Events = append(plan.Events, e.ID)
		if e.ID == e.Root {
			plan.Evidence[e.Concept]++
			if e.Kind == "recall" {
				reviews[e.Ref] = true
			}
		}
	}
	for id := range reviews {
		plan.Reviews = append(plan.Reviews, id)
	}
	slices.Sort(plan.Reviews)
	slices.Sort(plan.Events)
	return plan, next, nil
}

// splitSteps 接收步骤选择 []SplitMove、当前目标 []Projection、关系历史 []RelationRevision 和拆分版本 RelationRevision。
// 按目标生成独立修订，返回 []Revision。拒绝悬空、重复、版本过期或使其他有效关系失效的选择，不修改原投影。
func splitSteps(moves []SplitMove, goals []Projection, rows []RelationRevision, next RelationRevision) ([]Revision, error) {
	pending := map[[2]string]SplitMove{}
	for _, m := range moves {
		key := [2]string{m.Goal, m.Node}
		if _, exists := pending[key]; exists {
			return nil, errors.New("每个步骤只能选择一次归属")
		}
		pending[key] = m
	}
	names, _ := relationContext(goals)
	a, b := next.Value.From, next.Value.To
	after := slices.Clone(goals)
	var changes []Revision
	for i, p := range goals {
		if p.Goal.Status == "trashed" {
			continue
		}
		updated := p.Goal
		changed := false
		for j, n := range p.Goal.Nodes {
			key := [2]string{p.ID, n.ID}
			m, ok := pending[key]
			if !ok {
				continue
			}
			if m.Version != p.Version || len(p.Conflicts) != 0 || len(p.History) == 0 {
				return nil, errors.New("改派目标已变化或有待核对的版本，请重新预览")
			}
			if names[m.To] == "" || !(n.ConceptID == a && m.To == b || n.ConceptID == b && m.To == a) {
				return nil, errors.New("步骤只能改派到当前可用的另一方")
			}
			// 一条路线只克隆一次，保留步骤号、学习进度、资料和原有证据。修订前后不能共享可写的节点切片。
			if !changed {
				updated.Nodes = slices.Clone(p.Goal.Nodes)
				changed = true
			}
			updated.Nodes[j].ConceptID, updated.Nodes[j].Concept = m.To, names[m.To]
			delete(pending, key)
		}
		if !changed {
			continue
		}
		if err := updated.Validate(); err != nil {
			return nil, err
		}
		after[i].Goal = updated
		changes = append(changes, Revision{GoalID: p.ID, Sequence: p.History[len(p.History)-1].Sequence + 1, Before: &p.Goal, After: updated})
	}
	if len(pending) > 0 {
		return nil, errors.New("所选路线或步骤已不可用，请重新预览")
	}
	if remaining, _ := relationContext(after); remaining[a] == "" || remaining[b] == "" {
		return nil, errors.New("拆分后每个知识点请至少保留一个步骤")
	}
	// 与只撤销的结果对照。改派可能改变路线里的前置路径，不能使本来有效的关系进入待处理状态。
	history := append(slices.Clone(rows), next)
	beforeStates, err := ProjectRelations(goals, history)
	if err != nil {
		return nil, err
	}
	states, err := ProjectRelations(after, history)
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, state := range states {
		active[state.Edge] = state.Status == "active"
	}
	for _, state := range beforeStates {
		if state.Status == "active" && !active[state.Edge] {
			return nil, errors.New("改派会使已有知识关系失效，请检查路线前置条件")
		}
	}
	return changes, nil
}
