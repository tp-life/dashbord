// 路线视图是目标和独立会话的只读投影，目录顺序、依赖层级和任务状态共享同一节点标识。
package domain

// NodeProgress 表示工作进度和前置层级，不基于学习时间推导掌握度。
type NodeProgress struct {
	State string `json:"state"`
	Level int    `json:"level"`
}

// RouteProgress 接收目标投影和有序学习历史，返回按目标号、步骤号索引的进度，不创建新事件。
// 首次遍历收集操作事实，停点可在会话前到达。手动回忆和题目成绩不能代替路线步骤完成。
func RouteProgress(goals []Projection, history []StudyEvent) map[string]map[string]NodeProgress {
	done := map[string]bool{}
	for _, e := range history {
		if e.Point != nil && e.Point.Done {
			done[e.Point.Session] = true
		}
	}
	started, finished := map[[2]string]bool{}, map[[2]string]bool{}
	for _, e := range history {
		if e.Focus == nil || e.Focus.Task.Kind != "route" {
			continue
		}
		key := [2]string{e.Focus.Task.Goal, e.Focus.Task.Ref}
		started[key] = true
		finished[key] = finished[key] || done[e.ID]
	}
	result := map[string]map[string]NodeProgress{}
	for _, g := range goals {
		nodes := map[string]Node{}
		for _, node := range g.Goal.Nodes {
			nodes[node.ID] = node
		}
		progress := map[string]NodeProgress{}
		// visit 接收节点号，返回该节点的最长前置路径层级和状态。目标修订已校验无环，共用父节点只计算一次。
		var visit func(string) NodeProgress
		visit = func(id string) NodeProgress {
			if p, ok := progress[id]; ok {
				return p
			}
			p := NodeProgress{Level: 1, State: "ready"}
			for _, parent := range nodes[id].Requires {
				dep := visit(parent)
				p.Level = max(p.Level, dep.Level+1)
				if dep.State != "done" && dep.State != "skipped" {
					p.State = "blocked"
				}
			}
			key := [2]string{g.ID, id}
			if finished[key] {
				p.State = "done"
			} else if nodes[id].SkipReason != "" {
				// 已经完成的事实优先，恢复跳过时仍可依据原会话展示进行中状态。
				p.State = "skipped"
			} else if started[key] {
				p.State = "learning"
			}
			progress[id] = p
			return p
		}
		for _, node := range g.Goal.Nodes {
			visit(node.ID)
		}
		result[g.ID] = progress
	}
	return result
}
