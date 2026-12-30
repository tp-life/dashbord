// 研发概览和跨项目计划入口只读本模块任务与里程碑。截止日不代表个人排程，不创建日程或新的同步实体。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"dashbord/modules/projects/domain/attention"
)

// agendaQuery 是三个固定读取范围的参数。分页只用于浏览，页内记录不构成写操作的目标集合。
type agendaQuery struct {
	View, State, Project string
	Page, Size           int
}

// agendaItem 不携带计划正文、提醒、提交记录与目录信息。不同类型的标识可以相同，导航必须同时使用种类。
type agendaItem struct {
	overviewItem
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	AllDay    bool      `json:"all_day"`
	UpdatedAt time.Time `json:"updated_at"`
	Overdue   bool      `json:"overdue,omitempty"`
}

// agendaPage 的日期与下一日边界由工作区计算，异地客户端不以设备时区重新划分全天事项。
type agendaPage struct {
	ObservedAt time.Time    `json:"observed_at"`
	Day        string       `json:"day"`
	Tomorrow   time.Time    `json:"tomorrow"`
	Items      []agendaItem `json:"items"`
	More       bool         `json:"more"`
}

// agenda 接收 ctx（context.Context，请求上下文）、now（time.Time，工作区时间）和 q（agendaQuery，浏览筛选），返回当前页或筛选、数据库错误。
// 任务与里程碑合并为一条只读语句，使用同一个 SQLite 快照，无需写锁。所有外部参数绑定传入，排序与列名仅取自固定分支。
func (s *Store) agenda(ctx context.Context, now time.Time, q agendaQuery) (agendaPage, error) {
	today := attention.Calendar(now).Today
	tomorrow := today.AddDate(0, 0, 1)
	page := agendaPage{ObservedAt: now, Day: today.Format(time.DateOnly), Tomorrow: tomorrow, Items: []agendaItem{}}

	// 统一计划项字段，保留任务状态原值以兼容后续自定义列。里程碑按当地全天处理。
	const tasks = `SELECT t.id,t.project_id,p.name AS project_name,t.title,t.due_at,t.updated_at,
 'task' AS kind,t.status,t.all_day FROM projects_live_tasks t
 JOIN projects_live_items p ON p.id=t.project_id WHERE p.archived=0 AND t.end_reason=''`
	const milestones = `SELECT m.id,m.project_id,p.name AS project_name,m.title,m.due_at,m.updated_at,
 'milestone' AS kind,CASE WHEN m.done THEN 'done' ELSE 'todo' END AS status,1 AS all_day
 FROM projects_live_milestones m JOIN projects_live_items p ON p.id=m.project_id WHERE p.archived=0`
	var query string
	var args []any
	switch q.View {
	case "recent":
		// 任一来源的第七项前面至少有六条同源记录，必然不会进入合并后的前六。各自先按索引取样，避免排序全部正文。
		query = `WITH recent_tasks AS (` + tasks + ` ORDER BY t.updated_at DESC,t.id LIMIT 6),
   recent_milestones AS (` + milestones + ` ORDER BY m.updated_at DESC,m.id LIMIT 6)
   SELECT * FROM recent_tasks UNION ALL SELECT * FROM recent_milestones
   ORDER BY updated_at DESC,kind,id LIMIT 6`
	case "today", "milestones":
		source := milestones
		if q.View == "today" {
			source = tasks + ` AND t.due_at>=? AND t.due_at<? UNION ALL ` + milestones + ` AND m.due_at>=? AND m.due_at<?`
			args = append(args, today.UTC(), tomorrow.UTC(), today.UTC(), tomorrow.UTC())
		}
		// 临时结果集只包含本模块的两种计划项，使用项目专属名称，避免与日程模块的持久表混淆。
		query = `WITH project_agenda_rows AS (` + source + `) SELECT * FROM project_agenda_rows WHERE 1=1`
		if q.Project != "" {
			query += " AND project_id=?"
			args = append(args, q.Project)
		}
		switch q.State {
		case "open":
			query += " AND status!='done'"
		case "done":
			query += " AND status='done'"
		case "all":
		default:
			return page, errors.New("无效的计划状态")
		}
		// 同一时刻以类型和稳定标识打破并列，翻页不依赖插入顺序。只多读取一条，不为判断末页扫描计数。
		query += " ORDER BY status='done',due_at IS NULL,due_at,kind,id LIMIT ? OFFSET ?"
		args = append(args, q.Size+1, q.Page*q.Size)
	default:
		return page, errors.New("无效的计划范围")
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == q.Size {
			page.More = true
			break
		}
		var item agendaItem
		if err = rows.Scan(&item.ID, &item.ProjectID, &item.ProjectName, &item.Title, &item.DueAt, &item.UpdatedAt, &item.Kind, &item.Status, &item.AllDay); err != nil {
			return page, err
		}
		if item.DueAt != nil {
			due := item.DueAt.In(now.Location())
			item.DueAt = &due
			item.Overdue = item.Status != "done" && attention.Overdue(due, item.AllDay, now)
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

// handleAgenda 接收 w（响应）和 r（计划读取请求），无返回值。拒绝未知视图和越界页码，数据库故障不能伪装为空页。
func (m *Module) handleAgenda(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	values := r.URL.Query()
	q := agendaQuery{View: values.Get("view"), State: values.Get("state"), Project: values.Get("project_id"), Size: 40}
	if q.State == "" {
		q.State = "open"
	}
	if values.Get("preview") == "1" {
		q.Size = 6
	}
	var err error
	if values.Has("page") {
		q.Page, err = strconv.Atoi(values.Get("page"))
	}
	if err != nil || q.Page < 0 || q.Page > 1000000 || (q.View != "today" && q.View != "milestones" && q.View != "recent") ||
		(q.State != "open" && q.State != "done" && q.State != "all") ||
		(q.View == "recent" && (q.Project != "" || q.Page != 0 || values.Has("state"))) {
		writeErr(w, http.StatusBadRequest, errors.New("计划范围、状态或页码无效"))
		return
	}
	page, err := m.st.agenda(r.Context(), time.Now().In(m.Loc), q)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
