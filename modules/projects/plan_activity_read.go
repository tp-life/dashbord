// 项目检索与规则复盘共用当前可见范围。历史只保留动作及标识，标题、编号和跳转权限一律按读取时的对象解析。
package projects

import (
	"context"
	"database/sql"
	"fmt"

	"dashbord/modules/projects/domain/report"
)

// 两类目标互斥。回收阶段不展示历史，恢复后按稳定标识恢复可见性。归属变化不能把旧项目记录投向另一个项目。
// 先按范围和可见性筛选再分页，避免隐藏对象占用页容量或从总数泄露。
const visiblePlanEvents = ` FROM projects_plan_activity e
 JOIN projects_live_items p ON p.id=e.project_id` + visiblePlanTargets

// 目标与归属必须同时匹配。活动分页和复盘共享此条件，不能让回收对象在另一个入口重新可见。
const visiblePlanTargets = `
 LEFT JOIN projects_tasks t ON t.id=e.task_id AND t.project_id=p.id AND t.recycled_at IS NULL
 LEFT JOIN projects_milestones m ON m.id=e.milestone_id AND m.project_id=p.id AND m.recycled_at IS NULL
 WHERE (t.id IS NOT NULL OR m.id IS NOT NULL) `
const planEventLabel = `e.summary||' · '||CASE WHEN t.id IS NOT NULL THEN '#'||t.number||' '||t.title ELSE '里程碑 · '||m.title END`
const planEventTarget = `CASE WHEN t.id IS NOT NULL THEN 'task:'||t.id ELSE 'milestone:'||m.id END`

// reportPlanActivity 接收 ctx（请求上下文）、project（项目）、iteration（可选发生时归属）及 window（左闭右开期间）。
// 返回本机变更次数和最近二十条证据。读取失败仅提示缺失，不能把缺失解释为零风险。只读快照避免总数和明细错位。
// 迭代按变化前或变化后归属筛选，结转可以在两期核对，同一期内每个事件只计一次。不以当前归属回填过去。
func (s *Store) reportPlanActivity(ctx context.Context, project, iteration string, window report.Window) []reportSource {
	unavailable := []reportSource{{Source: "plan", Title: "本机计划变更暂时不可核对"}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return unavailable
	}
	defer tx.Rollback()
	list := readPlanActivity(ctx, tx, project, iteration, window)
	if tx.Commit() != nil {
		return unavailable
	}
	return list
}

// readPlanActivity 接收 ctx（上下文）、tx（调用方持有的只读事务）、project（授权项目）、iteration（可选发生时归属）和 window（报告期间）。
// 返回同一快照内的操作计数和最近样本。明细与任务风险分组共享事务，防止两次查询之间的编辑造成统计不一致。
// 失败只返回来源不可用的提示，事务的提交或回滚由调用者负责。
func readPlanActivity(ctx context.Context, tx *sql.Tx, project, iteration string, window report.Window) []reportSource {
	unavailable := []reportSource{{Source: "plan", Title: "本机计划变更暂时不可核对"}}
	restrict := visiblePlanEvents + ` AND e.project_id=?1 AND e.at>=?2 AND e.at<?3
 AND (?4='' OR e.previous_iteration=?4 OR e.current_iteration=?4)`
	args := []any{project, window.From.UTC(), window.To.UTC(), iteration}
	var count, entered, left int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(CASE WHEN e.risk_delta=1 THEN 1 END),COUNT(CASE WHEN e.risk_delta=-1 THEN 1 END)"+restrict, args...).Scan(&count, &entered, &left); err != nil {
		return unavailable
	}
	if count == 0 {
		return []reportSource{{Source: "plan", Title: "本机没有可见的期间操作，无法据此判断历史风险"}}
	}
	summary := fmt.Sprintf("本机共 %d 次操作。未完成任务进入阻塞或等待 %d 次，退出 %d 次（含关闭任务）。按发生次数统计。", count, entered, left)
	if count > activityPageSize {
		summary += "仅列最近 20 次。"
	}
	list := []reportSource{{Source: "plan", Title: summary}}
	rows, err := tx.QueryContext(ctx, "SELECT "+planEventTarget+","+planEventLabel+",e.at"+restrict+" ORDER BY e.at DESC,e.id LIMIT 20", args...)
	if err != nil {
		return unavailable
	}
	defer rows.Close()
	for rows.Next() {
		row := reportSource{Source: "plan"}
		if err = rows.Scan(&row.ID, &row.Title, &row.At); err != nil {
			return unavailable
		}
		list = append(list, row)
	}
	if rows.Err() != nil {
		return unavailable
	}
	return list
}
