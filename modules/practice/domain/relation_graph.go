// 知识图谱中的前置边沿学习方向连接。每份路线是一个独立语境，手动关系在全局和每个语境中分别检查，不拼接两份相反的教学顺序。
package domain

import (
	"errors"
	"slices"
	"strings"
)

// conceptLinks 保存单一范围中的邻接表。只存稳定编号，不通过名称相似度推断身份或引用。
type conceptLinks map[string][]string

// cycle 接收起止编号、路线、双向合并索引和是否排除自身合并的标记，返回从起点出发的最短闭合路径或空列表，无外部错误。
// 从终点沿前置方向查找通往起点的有向路径，使用队列和已访问集合避免深图递归及重复节点导致的无限遍历。
func (links conceptLinks) cycle(from, to string, route conceptLinks, aliases map[string]string, skipPair bool) []string {
	if len(links[to])+len(route[to]) == 0 && (skipPair || aliases[to] == "") {
		return nil
	}
	queue := []string{to}
	previous := map[string]string{to: ""}
	for len(queue) > 0 {
		here := queue[0]
		queue = queue[1:]
		// 检查合并时排除该对自身的双向跳转，否则每次合并都会被误判为长度二的环。
		// 另一条真实的前置边即使端点相同也必须保留。
		neighbors := [][]string{links[here], route[here]}
		if alias := aliases[here]; alias != "" && !(skipPair && alias == from && here == to) {
			neighbors = append(neighbors, []string{alias})
		}
		for _, group := range neighbors {
			for _, next := range group {
				if _, ok := previous[next]; ok {
					continue
				}
				previous[next] = here
				if next == from {
					path := []string{from}
					for id := here; id != ""; id = previous[id] {
						path = append(path, id)
					}
					path = append(path, from)
					slices.Reverse(path)
					return path
				}
				queue = append(queue, next)
			}
		}
	}
	return nil
}

// relationContext 接收目标投影，返回可用概念的名称索引和各目标的前置边，无外部错误。回收站的名称和依赖不能进入可用图谱。
func relationContext(goals []Projection) (map[string]string, []conceptLinks) {
	names := map[string]string{}
	var routes []conceptLinks
	for _, p := range goals {
		if p.Goal.Status == "trashed" {
			continue
		}
		nodes := map[string]Node{}
		for _, n := range p.Goal.Nodes {
			nodes[n.ID] = n
			if n.ConceptID != "" {
				names[n.ConceptID] = n.Concept
			}
		}
		route := conceptLinks{}
		for _, n := range p.Goal.Nodes {
			if n.ConceptID == "" {
				continue
			}
			// 没有标注概念的步骤依然会约束学习顺序。仅在闭环检查中穿过这些步骤，
			// 不把间接路径显示成用户声明的直接关系。按步骤号判重，避免多条依赖路径指数展开。
			seen := map[string]bool{}
			pending := slices.Clone(n.Requires)
			for len(pending) > 0 {
				parent := pending[0]
				pending = pending[1:]
				if seen[parent] {
					continue
				}
				seen[parent] = true
				predecessor, found := nodes[parent]
				if !found {
					continue
				}
				if id := predecessor.ConceptID; id != "" {
					if id != n.ConceptID && !slices.Contains(route[id], n.ConceptID) {
						route[id] = append(route[id], n.ConceptID)
					}
					continue
				}
				pending = append(pending, predecessor.Requires...)
			}
		}
		if len(route) > 0 {
			routes = append(routes, route)
		}
	}
	return names, routes
}

// ProjectRelations 接收目标和无序修订，返回完整状态或修订错误。离线各自合法的前置边合并后可能成环，环上的所有手动边均暂缓使用。
// 先确定全部候选再统一检查，不让上传顺序决定哪条关系生效。解除冲突或恢复被删目标后重新计算，不写派生状态。
func ProjectRelations(goals []Projection, rows []RelationRevision) ([]RelationState, error) {
	states, err := RelationHistory(rows)
	if err != nil || len(states) == 0 {
		return states, err
	}
	names, routes := relationContext(goals)
	links := conceptLinks{}
	claims := map[string]int{}
	for i, s := range states {
		if s.Status != "active" {
			continue
		}
		value := s.History[len(s.History)-1].Value
		if names[value.From] == "" || names[value.To] == "" {
			states[i].Status = "missing"
			continue
		}
		if s.History[len(s.History)-1].Merged {
			claims[value.From]++
			claims[value.To]++
		}
		if value.Kind == "prerequisite" {
			links[value.From] = append(links[value.From], value.To)
		}
	}
	// 同一概念同一时刻最多参加一对合并。两端离线分别合并到不同目标时全部暂停，等待用户选择归属。
	aliases := map[string]string{}
	for i, s := range states {
		last := s.History[len(s.History)-1]
		if s.Status != "active" || !last.Merged {
			continue
		}
		a, b := last.Value.From, last.Value.To
		if claims[a] > 1 || claims[b] > 1 {
			states[i].Status = "overlap"
			continue
		}
		aliases[a], aliases[b] = b, a
	}
	for i, s := range states {
		last := s.History[len(s.History)-1]
		value := last.Value
		if s.Status != "active" || (!last.Merged && value.Kind != "prerequisite") {
			continue
		}
		// 合并使两端等价，因此任一方向的先后要求都会变成自依赖。普通前置只检查反向可达性。
		// find 接收一张路线邻接表，返回闭合路径或空列表，不修改图，也不产生外部错误。
		find := func(route conceptLinks) []string {
			path := links.cycle(value.From, value.To, route, aliases, last.Merged)
			if len(path) == 0 && last.Merged {
				return links.cycle(value.To, value.From, route, aliases, true)
			}
			return path
		}
		path := find(nil)
		for _, route := range routes {
			if len(path) > 0 {
				break
			}
			path = find(route)
		}
		if len(path) > 0 {
			states[i].Status = "cycle"
			states[i].Path = path
		}
	}
	return states, nil
}

// CheckRelation 接收可见目标、既有修订和拟提交的新版本，返回不可用端点或闭环路径错误。允许删除悬空关系，编辑时仅校验新增、恢复或更换的端点。
func CheckRelation(goals []Projection, rows []RelationRevision, next RelationRevision) error {
	if next.Removed {
		return nil
	}
	names, _ := relationContext(goals)
	if names[next.Value.From] == "" || names[next.Value.To] == "" {
		// 仅保留尚未更换的引用，防止从无关旧分支拼出两个均无权选择的新端点。
		unchanged := false
		for _, r := range rows {
			if r.Edge == next.Edge && slices.Contains(next.Parents, r.ID) && !r.Removed &&
				(names[next.Value.From] != "" || r.Value.From == next.Value.From) && (names[next.Value.To] != "" || r.Value.To == next.Value.To) {
				unchanged = true
				break
			}
		}
		if !unchanged {
			return errors.New("知识点已移除或位于回收站，请重新选择")
		}
	}
	states, err := ProjectRelations(goals, append(slices.Clone(rows), next))
	if err != nil {
		return err
	}
	for _, state := range states {
		if state.Edge != next.Edge {
			continue
		}
		if state.Status == "overlap" {
			return errors.New("该知识点已参与另一组合并，请先核对原有归属")
		}
		if state.Status == "cycle" {
			path := []string{}
			for _, id := range state.Path {
				path = append(path, names[id])
			}
			return errors.New("前置关系会形成循环：" + strings.Join(path, " → "))
		}
		if state.Status == "conflict" || state.Status == "incomplete" {
			return errors.New("请核对知识关系的全部分支")
		}
	}
	return nil
}

// ConceptRedirects 接收已核对的关系状态，返回图谱原编号到主编号的单跳映射，无外部错误。
// 缺失、成环或争用中的合并不参与跳转，调用端仍可按两个原编号查看各自的证据与步骤。
func ConceptRedirects(states []RelationState) map[string]string {
	out := map[string]string{}
	for _, s := range states {
		if s.Status != "active" || len(s.History) == 0 {
			continue
		}
		last := s.History[len(s.History)-1]
		if last.Merged {
			out[last.Value.From] = last.Value.To
		}
	}
	return out
}
