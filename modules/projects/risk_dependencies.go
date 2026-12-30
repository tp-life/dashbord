// 研发概览只在本机当前快照核对前置与越过条件。查询结果不持久化，不同步或备份。
package projects

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"dashbord/modules/projects/domain/attention"
	"dashbord/modules/projects/domain/board"
)

// dependencyCandidate 只为一次批量判定保留任务标识、关系与曾经越过的条件，排除正文及人工理由。
type dependencyCandidate struct {
	id          string
	near        bool
	constraints board.Constraints
	history     []board.Gate
}

// dependencyRisk 是传回当前只读事务的临时投影，不包含所引用项目、任务标识或前置标题。
type dependencyRisk struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Pending int    `json:"pending"`
	Edges   string `json:"edges,omitempty"`
}

// dependencyRisks 接收 ctx（请求上下文）、tx（只读事务）、project（空表示全部活动项目）与 now（工作区时间）。
// 返回供汇总及明细使用的 JSON 数组，读取中断、关系损坏或编码失败返回错误。整个请求共用一个快照，无须行锁。
// 只展开临期任务或有越过记录的任务，沿可见前置取闭包。归档项目可提供已交付证明，但自身不产生新提醒。
func dependencyRisks(ctx context.Context, tx *sql.Tx, project string, now time.Time) (string, error) {
	bounds := attention.Calendar(now)
	// 全天从当日零点开始算临期，精确时间到点即转为逾期。未设日期仍能核对人工越过。
	// 历史只读取判断所需的条件。SQLite 的 -> 保留布尔和数组的 JSON 类型，避免 true 变为整数 1。
	rows, err := tx.QueryContext(ctx, `WITH candidates AS (
 SELECT t.id,t.work_json,coalesce(t.due_at<?1 AND
   ((t.all_day=1 AND t.due_at>=?2) OR (t.all_day=0 AND t.due_at>?3)),0) AS near
 FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
 WHERE p.archived=0 AND t.status!='done' AND (?4='' OR p.id=?4)
 )
 SELECT id,near,coalesce(json_extract(work_json,'$.dependencies'),'{}'),
 coalesce(json_extract(work_json,'$.blocked'),0),coalesce(json_extract(work_json,'$.waiting'),0),
 (SELECT json_group_array(json_object('blocked',h.value->'$.blocked','waiting',h.value->'$.waiting','pending',h.value->'$.pending'))
    FROM json_each(work_json,'$.dependency_overrides') h)
 FROM candidates WHERE (near AND json_type(work_json,'$.dependencies')='object')
 OR json_type(work_json,'$.dependency_overrides')='object'`, bounds.UpcomingEnd.UTC(), bounds.Today.UTC(), now.UTC(), project)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	roots := map[string]bool{}
	var candidates []dependencyCandidate
	for rows.Next() {
		var c dependencyCandidate
		var links, history string
		if err = rows.Scan(&c.id, &c.near, &links, &c.constraints.Blocked, &c.constraints.Waiting, &history); err != nil {
			return "", err
		}
		if err = json.Unmarshal([]byte(links), &c.constraints.Requires); err != nil {
			return "", err
		}
		if err = c.constraints.Requires.Validate(); err != nil {
			return "", err
		}
		if err = json.Unmarshal([]byte(history), &c.history); err != nil {
			return "", err
		}
		for id, v := range c.constraints.Requires {
			if v%2 == 1 {
				roots[id] = true
			}
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	// query 接收 statement（只读 SQL）和 args（绑定参数），返回当前快照的行集及查询错误。
	// 候选行已读尽，使用同一连接读取整张可达图。请求取消时同时中断递归查询。
	query := func(statement string, args ...any) (*sql.Rows, error) {
		return tx.QueryContext(ctx, statement, args...)
	}
	graph, err := readDependencyNodes(query, roots)
	if err != nil {
		return "", err
	}
	unknown := graph.Unknown()
	risks := []dependencyRisk{}
	for _, c := range candidates {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		gate := graph.Evaluate(c.constraints, unknown)
		kind := attention.DependencyKind(c.near, gate, c.history)
		if kind == "" {
			continue
		}
		item := dependencyRisk{ID: c.id, Kind: kind}
		if !gate.Unknown {
			item.Pending = len(gate.Pending)
			// 前置甲完成、乙重开可能同时发生，此时后继版本和未交付数均不变。看板已按稳定标识排序，
			// 将当前可核对的前置集合折成短摘要，仅参与本机组版本计算。未知关系完全跳过，不推断隐藏目标。
			if item.Pending > 0 {
				pending, err := json.Marshal(gate.Pending)
				if err != nil {
					return "", err
				}
				digest := sha256.Sum256(pending)
				item.Edges = hex.EncodeToString(digest[:])
			}
		}
		risks = append(risks, item)
	}
	raw, err := json.Marshal(risks)
	return string(raw), err
}
