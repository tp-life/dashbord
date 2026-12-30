// 计划活动只从本机事件表按索引查找。每页重新解析项目和目标，不另存标题、权限或可同步的检索副本。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// planPageSQL 接收 req（计划检索）、owner（事务内已授权的项目或组标识）、pos（上页末项）、
// same（是否只查锚点同刻）和 limit（本段剩余容量）。返回参数化查询与绑定值，非法范围或锚点返回错误。
func planPageSQL(req activityRequest, owner string, pos activityPosition, same bool, limit int) (string, []any, error) {
	var args []any
	var where string
	index := "projects_plan_activity_time"
	switch req.Scope {
	case "project":
		index = "projects_plan_activity_owner"
		where = " AND e.project_id=?"
		args = append(args, owner)
		if pos.At != nil && pos.Project != owner {
			return "", nil, errors.New("项目活动分页范围已变化")
		}
	case "group":
		// 活跃组已由入口确认。成员集合只在当前快照内有效，不能先截取全局的二十一条再过滤。
		where = " AND e.project_id IN (SELECT id FROM projects_live_items WHERE group_id=?)"
		args = append(args, owner)
	case "all":
		// 起点项目仍需经 activityFilter 核实。下面的连接会排除已回收项目。
	default:
		return "", nil, errors.New("无效的计划活动范围")
	}
	if same {
		if pos.At == nil {
			return "", nil, errors.New("缺少计划活动分页时间")
		}
		// 时间降序、标识升序不能直接用一个同方向元组比较。固定相等时间后由索引直接定位剩余标识。
		where += " AND e.at=?"
		args = append(args, pos.At.UTC())
		if req.Scope == "project" {
			where += " AND e.id>?"
			args = append(args, pos.ID)
		} else {
			where += " AND (e.project_id,e.id)>(?,?)"
			args = append(args, pos.Project, pos.ID)
		}
	} else {
		if req.From != nil {
			where += " AND e.at>=?"
			args = append(args, req.From.UTC())
		}
		// 游标已经按原始左闭右开区间校验，续页的严格上界是上页末项时间。
		end := req.To
		if pos.At != nil {
			end = pos.At
		}
		if end != nil {
			where += " AND e.at<?"
			args = append(args, end.UTC())
		}
	}
	if req.Query != "" {
		where += " AND instr(lower(" + planEventLabel + "),?)"
		args = append(args, strings.ToLower(req.Query))
	}
	// 让事件索引提供完整顺序，项目表仅作逐项可见性与名称查找。直接用 p.id 排序会使同刻大批事件额外排序。
	query := `SELECT e.id,e.project_id,p.name,` + planEventLabel + `,e.task_id,e.milestone_id,e.at
 FROM projects_plan_activity e INDEXED BY ` + index + `
 CROSS JOIN projects_live_items p ON p.id=e.project_id` + visiblePlanTargets + where +
		" ORDER BY e.at DESC,e.project_id,e.id LIMIT ?"
	return query, append(args, limit), nil
}

// readPlanPage 接收 ctx（请求期限）、tx（调用者持有的只读事务）、req（查询）、owner（已核实范围）和 pos（游标）。
// 返回按时间排序的可见项及至多一条探测记录。查询失败不返回半页，事务由调用方结束，不持有写锁。
func readPlanPage(ctx context.Context, tx *sql.Tx, req activityRequest, owner string, pos activityPosition) ([]activityItem, error) {
	const capacity = activityPageSize + 1
	out := make([]activityItem, 0, capacity)
	// read 接收 same（是否读取同刻尾段），追加查询结果并返回 SQL 错误。退出前关闭行集，以便单连接读取下一段。
	read := func(same bool) error {
		query, args, err := planPageSQL(req, owner, pos, same, capacity-len(out))
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item activityItem
			var task, milestone sql.NullString
			if err := rows.Scan(&item.ID, &item.Project, &item.Name, &item.Title, &task, &milestone, &item.At); err != nil {
				return err
			}
			item.Task, item.Milestone = task.String, milestone.String
			out = append(out, item)
		}
		return rows.Err()
	}
	if pos.At != nil {
		if err := read(true); err != nil {
			return nil, err
		}
	}
	if len(out) < capacity && (pos.At == nil || req.From == nil || pos.At.After(*req.From)) {
		if err := read(false); err != nil {
			return nil, err
		}
	}
	return out, nil
}
