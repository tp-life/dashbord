// 路线保护点按不可变操作恢复。撤销只生成反向修订，任何学习事实、资料与冲突分支都不得物理删除。
package domain

import (
	"reflect"
	"slices"
)

// RouteProtection 是按目标回放的可撤销范围。反向值只在服务端重建，客户端仅能指定操作号与已核对版本。
type RouteProtection struct {
	ID      string   `json:"id"`
	Version string   `json:"version"`
	Title   string   `json:"title"`
	Append  bool     `json:"append"`
	Count   int      `json:"count"`
	Undone  bool     `json:"undone"`
	Reason  string   `json:"reason,omitempty"`
	Undo    Revision `json:"-"`
}

// routeInverse 接收原导入操作，返回完整反向修订。新目标进入回收站，追加操作恢复原目录。调用方已核对操作身份，无外部错误。
func routeInverse(r Revision) Revision {
	before := r.After
	after := before
	if r.Before == nil {
		after.Status = "trashed"
	} else {
		after = *r.Before
	}
	return Revision{ID: routeID("undo", r.GoalID, r.ID), RouteUndo: r.ID, GoalID: r.GoalID, Before: &before, After: after, Sequence: r.Sequence + 1}
}

// MatchesRouteUndo 接收待恢复的反向修订，返回它是否精确抵消本次导入。备份恢复前核对，防止孤立的撤销记录改变目标。
func (r Revision) MatchesRouteUndo(undo Revision) bool {
	return r.RouteImport != nil && reflect.DeepEqual(routeInverse(r), undo)
}

// RouteProtections 接收同一快照中的目标、规划与会话、资料、能力证据和知识关系，返回每次导入的影响和拒绝原因。没有外部调用。
// 只要曾经被正式学习记录引用，就保留相关节点。即便资料之后被解绑，历史定位仍然有意义。
func RouteProtections(goals []Projection, events []StudyEvent, materials []MaterialRevision, evidence []Evidence, relations []RelationRevision) []RouteProtection {
	used, concepts := map[MaterialLink]bool{}, map[string]bool{}
	for _, e := range events {
		if e.Focus != nil {
			used[MaterialLink{Goal: e.Focus.Task.Goal, Node: e.Focus.Task.Ref}] = true
		}
		if e.Plan != nil {
			for _, t := range e.Plan.Items {
				used[MaterialLink{Goal: t.Goal, Node: t.Ref}] = true
			}
		}
	}
	for _, m := range materials {
		for _, l := range m.Value.Links {
			used[l] = true
		}
	}
	for _, e := range evidence {
		concepts[e.Concept] = true
	}
	for _, r := range relations {
		concepts[r.Value.From] = true
		concepts[r.Value.To] = true
	}
	var out []RouteProtection
	for _, g := range goals {
		undone := map[string]Revision{}
		for _, r := range g.History {
			if r.RouteUndo != "" && !slices.Contains(g.Conflicts, r.ID) {
				undone[r.RouteUndo] = r
			}
		}
		for i, r := range g.History {
			if r.RouteImport == nil {
				continue
			}
			start := 0
			if r.Before != nil {
				start = len(r.Before.Nodes)
			}
			p := RouteProtection{ID: r.ID, Version: g.Version, Title: g.Goal.Title, Append: r.Before != nil, Count: len(r.After.Nodes) - start}
			switch {
			case r.MatchesRouteUndo(undone[r.ID]):
				p.Undone = true
			case i != len(g.History)-1 || len(g.Conflicts) > 0 || !reflect.DeepEqual(g.Goal, r.After):
				p.Reason = "目标已有后续修改或并发分支，已保留当前内容"
			case r.Before != nil && routeHistoryDigest(g.History[:i]) != r.RouteImport.Base:
				p.Reason = "追加时的目标版本尚未同步完整或已有并发变更"
			default:
				for _, n := range r.After.Nodes[start:] {
					if used[MaterialLink{Goal: g.ID, Node: n.ID}] || !p.Append && used[MaterialLink{Goal: g.ID}] || n.ConceptID != "" && concepts[n.ConceptID] {
						p.Reason = "导入内容已被计划、专注、资料、证据或知识关系引用"
						break
					}
				}
				if p.Reason == "" {
					p.Undo = routeInverse(r)
				}
			}
			out = append(out, p)
		}
	}
	return out
}
