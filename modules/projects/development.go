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
	// 按当前项目先排除取消项和有有效子项的父任务。子项可以属于其他里程碑，所以不能只在目标内部排重。
	ms, err := tx.QueryContext(ctx, `WITH upcoming AS MATERIALIZED (
		SELECT m.id,m.project_id,p.name,m.title,m.due_at,m.created_at
		FROM projects_live_milestones m JOIN projects_items p ON p.id=m.project_id
		WHERE p.archived=0 AND m.done=0
		ORDER BY m.due_at IS NULL,m.due_at,m.created_at,m.id LIMIT 5
	) SELECT u.id,u.project_id,u.name,u.title,u.due_at,
		(SELECT count(*) FROM projects_effective_tasks t WHERE t.milestone_id=u.id AND t.project_id=u.project_id),
		(SELECT count(*) FROM projects_effective_tasks t WHERE t.milestone_id=u.id AND t.project_id=u.project_id AND t.status='done')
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

// listActivity 只返回每个项目最近更新的一条进行中任务。标题用于展示，不作为任务身份或写操作凭据。
type listActivity struct {
	ProjectID string    `json:"project_id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

// projectListActivity 接收 ctx（context.Context，请求取消信号），返回列表摘要和读取错误。
// 单条只读语句共享同一快照，无需额外事务或写锁。先对可见任务排名再回读标题，避免复制全部任务正文。
// 同一时刻用任务标识确定次序，不能依赖 SQLite 的物理行顺序或用一个全局条数限制截掉后面的项目。
func (s *Store) projectListActivity(ctx context.Context) ([]listActivity, error) {
	rows, err := s.db.QueryContext(ctx, `WITH ranked AS (
		SELECT id,row_number() OVER (PARTITION BY project_id ORDER BY updated_at DESC,id) AS position
		FROM projects_live_tasks WHERE status='doing'
	) SELECT t.project_id,t.title,t.updated_at FROM ranked r JOIN projects_tasks t ON t.id=r.id
		JOIN projects_live_items p ON p.id=t.project_id WHERE r.position=1 ORDER BY t.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]listActivity, 0)
	for rows.Next() {
		var item listActivity
		if err = rows.Scan(&item.ProjectID, &item.Title, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// handleListActivity 接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
// 摘要失败单独报告，不影响普通项目清单。禁止浏览器缓存包含任务标题的结果。
func (m *Module) handleListActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rows, err := m.st.projectListActivity(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "暂时无法读取进行中任务"})
		return
	}
	writeJSON(w, http.StatusOK, rows)
}
