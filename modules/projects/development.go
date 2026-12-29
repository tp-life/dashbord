// 研发概览是项目计划的只读投影。仅按需读取当前设备的数据，不持久化、同步或备份可再生的摘要。
package projects

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

// overviewItem 只包含导航和进度展示字段。正文、提醒、凭据、仓库目录和提交记录不属于首屏数据。
type overviewItem struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	ProjectName string     `json:"project_name"`
	Title       string     `json:"title"`
	DueAt       *time.Time `json:"due_at,omitempty"`
}

// overviewTask 保留全天语义，避免将今天全天截止的任务提前标为逾期。
type overviewTask struct {
	overviewItem
	Status string `json:"status"`
	AllDay bool   `json:"all_day"`
}

// overviewMilestone 的分母包含已完成任务。无任务的里程碑仍然可以从概览进入。
type overviewMilestone struct {
	overviewItem
	Total int `json:"total_tasks"`
	Done  int `json:"done_tasks"`
}

// developmentSummary 的两个集合即使为空也返回数组，查询失败由 HTTP 层单独报告。
type developmentSummary struct {
	Tasks      []overviewTask      `json:"tasks"`
	Milestones []overviewMilestone `json:"milestones"`
}

// development 接收查询上下文和本地次日零点，返回有限的计划摘要及存储错误。
// 两次读取共享一个 SQLite 只读快照，避免并发归档时同一项目在两块中状态不一致，无需写锁。
func (s *Store) development(ctx context.Context, tomorrow time.Time) (developmentSummary, error) {
	out := developmentSummary{Tasks: []overviewTask{}, Milestones: []overviewMilestone{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	// 同一状态组内，今天或更早到期的任务永远排在未来和未定日期之前。取全局前六时，
	// 每组的第七条都已有六个同组任务领先，因此只需按索引取各组六条，再对最多十二条排序。
	// 归档过滤必须在各组限额之前执行。按状态分组用布尔表达式，以便兼容未知的未完成状态。
	const candidates = `SELECT t.id,t.due_at,t.priority,t.updated_at FROM projects_live_tasks t
		JOIN projects_items p ON p.id=t.project_id
		WHERE t.status!='done' AND (t.status='doing')= ? AND p.archived=0
		ORDER BY (t.due_at IS NULL),t.due_at,t.priority DESC,t.updated_at DESC,t.id LIMIT 6`
	rows, err := tx.QueryContext(ctx, `WITH active AS (`+candidates+`), pending AS (`+candidates+`),
		shortlist AS (SELECT id FROM active UNION ALL SELECT id FROM pending)
		SELECT t.id,t.project_id,p.name,t.title,t.due_at,t.status,t.all_day
		FROM shortlist s JOIN projects_tasks t ON t.id=s.id JOIN projects_items p ON p.id=t.project_id
		ORDER BY CASE WHEN t.due_at < ? THEN 0 WHEN t.status='doing' THEN 1 ELSE 2 END,
			t.due_at IS NULL,t.due_at,t.priority DESC,t.updated_at DESC,t.id LIMIT 6`, 1, 0, tomorrow.UTC())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t overviewTask
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.ProjectName, &t.Title, &t.DueAt, &t.Status, &t.AllDay); err != nil {
			return out, err
		}
		out.Tasks = append(out.Tasks, t)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	// 先选定五个未完成里程碑再按项目和里程碑联合匹配，防止悬空或异常跨项目标识污染进度。
	// 两个相关计数直接从覆盖索引读取。避免连接后按里程碑重新分组，把大型计划的每条任务写入临时排序表。
	ms, err := tx.QueryContext(ctx, `WITH upcoming AS MATERIALIZED (
		SELECT m.id,m.project_id,p.name,m.title,m.due_at,m.created_at
		FROM projects_live_milestones m JOIN projects_items p ON p.id=m.project_id
		WHERE p.archived=0 AND m.done=0
		ORDER BY m.due_at IS NULL,m.due_at,m.created_at,m.id LIMIT 5
	) SELECT u.id,u.project_id,u.name,u.title,u.due_at,
		(SELECT count(*) FROM projects_live_tasks t WHERE t.milestone_id=u.id AND t.project_id=u.project_id),
		(SELECT count(*) FROM projects_live_tasks t WHERE t.milestone_id=u.id AND t.project_id=u.project_id AND t.status='done')
	FROM upcoming u ORDER BY u.due_at IS NULL,u.due_at,u.created_at,u.id`)
	if err != nil {
		return out, err
	}
	defer ms.Close()
	for ms.Next() {
		var m overviewMilestone
		if err := ms.Scan(&m.ID, &m.ProjectID, &m.ProjectName, &m.Title, &m.DueAt, &m.Total, &m.Done); err != nil {
			return out, err
		}
		out.Milestones = append(out.Milestones, m)
	}
	if err := ms.Err(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

// handleDevelopment 接收 HTTP 响应与请求，返回当日研发摘要，无函数返回值。
// 用当地日历计算日期边界以兼容夏令时，读取失败时报告错误，避免把不可用误报为零任务。
func (m *Module) handleDevelopment(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(m.Loc)
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, m.Loc)
	out, err := m.st.development(r.Context(), tomorrow)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
