// 任务依赖适配器只查询项目模块可见任务。约束与历史随任务同步和备份，判定依赖本机可见快照，禁止持久化。
package projects

import (
	"database/sql"
	"encoding/json"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/google/uuid"
)

// readDependencyGraph 接收 db（只读连接或写事务）及 tasks（待判定任务），返回可读前置闭包或查询错误。
// 只沿有效边展开，使用 UNION 去重终止离线环路。目标不在活动视图中时不读取原表，不推断其标题或回收原因。
// 批量读取只使用一条查询，不需要行锁。提交时调用者必须使用与写入相同的事务，防止并发添加反向边。
func readDependencyGraph(db projectRows, tasks []Task) (board.Graph, error) {
	roots := map[string]bool{}
	for _, task := range tasks {
		for id, v := range task.details().Requires {
			if v%2 == 1 {
				roots[id] = true
			}
		}
	}
	return readDependencyNodes(db.Query, roots)
}

// readDependencyNodes 接收 query（当前快照的查询函数）和 roots（有效前置标识集合），返回可读图或查询、解码错误。
// 看板编辑和概览风险使用完全相同的完成、可见性与环路判定。风险查询可以额外绑定请求取消信号。
func readDependencyNodes(query func(string, ...any) (*sql.Rows, error), roots map[string]bool) (board.Graph, error) {
	graph := board.Graph{}
	if len(roots) == 0 {
		return graph, nil
	}
	raw, err := json.Marshal(roots)
	if err != nil {
		return nil, err
	}
	// SQLite 无法从递归结果的统计信息判断前置链长度。固定由已到达的标识驱动两次查找，
	// 防止只有一个候选时仍扫描全部可见任务。等值条件保留，项目和任务的回收过滤仍由视图执行。
	rows, err := query(`WITH RECURSIVE reachable(id) AS (
 SELECT key FROM json_each(?)
 UNION
 SELECT e.key FROM reachable r CROSS JOIN projects_live_tasks t ON t.id=r.id
 JOIN json_each(t.work_json,'$.dependencies') e WHERE e.value%2=1
 )
 SELECT t.id,t.status='done' AND t.end_reason='',coalesce(json_extract(t.work_json,'$.dependencies'),'{}')
 FROM reachable r CROSS JOIN projects_live_tasks t ON t.id=r.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, data string
		var node board.Node
		if err = rows.Scan(&id, &node.Done, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &node.Requires); err != nil {
			return nil, err
		}
		if err = node.Requires.Validate(); err != nil {
			return nil, err
		}
		graph[id] = node
	}
	return graph, rows.Err()
}

// projectGates 接收 db（读取快照）、tasks（可见列表）和 only（是否只保留候选），返回带判定的列表或读取错误。
// 归档项目仍可被其他任务引用，但自身不参与排程。原地压缩独占的结果切片，避免按每张卡片重复解析关系。
func projectGates(db projectRows, tasks []Task, only bool) ([]Task, error) {
	graph, err := readDependencyGraph(db, tasks)
	if err != nil {
		return nil, err
	}
	unknown := graph.Unknown()
	out := tasks[:0]
	for _, t := range tasks {
		gate := graph.Evaluate(t.details().Constraints, unknown)
		t.Schedulable = !t.projectArchived && t.Status != TaskDone && gate.Clear()
		if !gate.Clear() {
			t.Gate = &gate
		}
		if !only || t.Schedulable {
			out = append(out, t)
		}
	}
	return out, nil
}

// encodeTransition 接收 db（任务写事务）、task（目标任务）、previous（变更前约束）、from、to（原列和目标列）、
// advancing（是否前进）及 reason（本次人工原因），返回可写入的明细或关系、推进、读取错误。
// 先用本次提交的出边替换旧版本，再判定环路，允许在同一次编辑中移除旧环。理由不能绕过新增边检查。
func encodeTransition(db projectRows, task Task, previous board.Constraints, from, to board.Column, advancing bool, reason string) (string, error) {
	work := task.details()
	if !advancing && work.Constraints.Same(previous) {
		return task.encodeWork()
	}
	graph, err := readDependencyGraph(db, []Task{task})
	if err != nil {
		return "", err
	}
	graph[task.ID] = board.Node{Requires: work.Requires, Done: task.Status == TaskDone && task.EndReason == ""}
	unknown := graph.Unknown()
	if err = graph.CheckAdded(previous, work.Constraints, unknown); err != nil {
		return "", err
	}
	if advancing {
		gate := graph.Evaluate(work.Constraints, unknown)
		if !gate.Clear() {
			work.Constraints, err = work.Constraints.Advance(gate, reason, from, to, uuid.NewString(), time.Now())
			if err != nil {
				return "", err
			}
			task.Work = &work
		}
	}
	return task.encodeWork()
}
