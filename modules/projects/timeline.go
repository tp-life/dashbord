// 甘特图提供项目内与同组项目的自然日计划视图。数据来自项目自己的可见表，不读取或修改日程时间块。
package projects

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/go-chi/chi/v5"
)

// timelineRow 只投影绘图和批准所需的字段，排除任务说明、备注、平台正文及项目配置。
type timelineRow struct {
	board.Bar
	Project   string    `json:"project"`
	ProjectID string    `json:"project_id"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Milestone string    `json:"milestone,omitempty"`
	Due       string    `json:"due,omitempty"`
	Version   time.Time `json:"version"`
}

// timelineMarker 保留里程碑，即使该目标下暂无计划任务也能看见日期。
type timelineMarker struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Day     string `json:"day,omitempty"`
}

// timelineView 的版本覆盖成员、任务及里程碑。任何一项改变均要求重新核对，不能把预览应用于另一个范围。
type timelineView struct {
	Version string           `json:"version"`
	Group   string           `json:"group,omitempty"`
	Rows    []timelineRow    `json:"rows"`
	Markers []timelineMarker `json:"markers"`
}

// timelineRequest 指定手动修改的一项。没有确认摘要时仅返回提案，清空必须显式声明。
type timelineRequest struct {
	ID      string      `json:"id"`
	Version string      `json:"version"`
	Span    *board.Span `json:"span"`
	Clear   bool        `json:"clear"`
	Cascade bool        `json:"cascade"`
	Confirm string      `json:"confirm"`
}

// timelineHash 接收 value（只含字符串、时间、数组与布尔量的内部快照），返回版本字符串，无外部错误。
// 编码失败时返回空串，调用方拒绝空版本，避免空值误作批准。
func timelineHash(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// readTimeline 接收 tx（已有读写快照）、project（入口项目）、group（是否展开同组）、loc（提醒展示时区）。
// 返回轻量视图、原始任务索引与查询错误。组被解散或项目被回收时禁止扩大读取范围，未分组项目不会自动归为一组。
func readTimeline(tx *sql.Tx, project string, group bool, loc *time.Location) (timelineView, map[string]Task, error) {
	view := timelineView{Rows: []timelineRow{}, Markers: []timelineMarker{}}
	tasks := map[string]Task{}
	var groupID string
	if err := tx.QueryRow("SELECT group_id FROM projects_live_items WHERE id=? AND archived=0", project).Scan(&groupID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return view, nil, ErrNotFound
		}
		return view, nil, err
	}
	if groupID != "" {
		g, err := scanProjectGroup(tx.QueryRow(groupSelect+" WHERE id=?", groupID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return view, nil, err
		}
		if err == nil && g.Active() {
			view.Group = g.Name
		}
	}
	filter, arg := "id=?", project
	if group {
		if view.Group == "" {
			return view, nil, errors.New("项目组已不可用，请切回单项目")
		}
		filter, arg = "group_id=?", groupID
	}
	rows, err := tx.Query("SELECT id,name FROM projects_live_items WHERE archived=0 AND "+filter+" ORDER BY name,id", arg)
	if err != nil {
		return view, nil, err
	}
	// 必须先释放成员游标，再在同一个 SQLite 快照中读取计划，避免跨连接拼接不同成员版本。
	type member struct{ ID, Name string }
	members := []member{}
	for rows.Next() {
		var item member
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			rows.Close()
			return view, nil, err
		}
		members = append(members, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return view, nil, err
	}
	if loc == nil {
		loc = time.Local
	}
	for _, owner := range members {
		goals, err := readMilestones(tx, owner.ID, false)
		if err != nil {
			return view, nil, err
		}
		for _, goal := range goals {
			marker := timelineMarker{ID: goal.ID, Project: owner.Name, Title: goal.Title}
			if goal.DueAt != nil {
				marker.Day = goal.DueAt.In(loc).Format(time.DateOnly)
			}
			view.Markers = append(view.Markers, marker)
		}
		items, err := readTasks(tx, TaskFilter{ProjectID: owner.ID}, false)
		if err != nil {
			return view, nil, err
		}
		for _, t := range items {
			tasks[t.ID] = t
			work := t.details()
			row := timelineRow{Project: owner.Name, ProjectID: owner.ID, Number: t.Number, Title: t.Title, Milestone: t.MilestoneID, Version: t.UpdatedAt,
				Bar: board.Bar{ID: t.ID, Span: work.PlanSpan, Before: []string{}, Closed: t.Status == TaskDone}}
			if t.DueAt != nil {
				row.Due = t.DueAt.In(loc).Format(time.DateOnly)
			}
			for id, v := range work.Requires {
				if v%2 == 1 {
					row.Before = append(row.Before, id)
				}
			}
			slices.Sort(row.Before)
			view.Rows = append(view.Rows, row)
		}
	}
	// 显示顺序也是批准依据。并列任务必须按稳定标识排序，不能依赖 SQLite 返回的同序行次序。
	slices.SortFunc(view.Rows, compareTimelineRows)
	slices.SortFunc(view.Markers, compareTimelineMarkers)
	view.Version = timelineHash([]any{project, group, groupID, members, view})
	return view, tasks, nil
}

// compareTimelineRows 接收 a、b（时间线任务），返回项目、计划日期和编号决定的顺序，无异常。未计划项排最后。
func compareTimelineRows(a, b timelineRow) int {
	if a.Project != b.Project {
		return cmp.Compare(a.Project, b.Project)
	}
	if a.ProjectID != b.ProjectID {
		return cmp.Compare(a.ProjectID, b.ProjectID)
	}
	if a.Span == nil && b.Span != nil {
		return 1
	}
	if b.Span == nil && a.Span != nil {
		return -1
	}
	if a.Span != nil && a.Span.Start != b.Span.Start {
		return cmp.Compare(a.Span.Start, b.Span.Start)
	}
	if a.Number != b.Number {
		return cmp.Compare(a.Number, b.Number)
	}
	return cmp.Compare(a.ID, b.ID)
}

// compareTimelineMarkers 接收 a、b（里程碑），按自然日及标识返回稳定顺序，无错误。
func compareTimelineMarkers(a, b timelineMarker) int {
	if a.Day != b.Day {
		return cmp.Compare(a.Day, b.Day)
	}
	return cmp.Compare(a.ID, b.ID)
}

// timeline 在 ctx（请求上下文）中按 project、group（可见范围）、loc（展示时区）与 cmd（可空的预览或确认命令）处理计划。
// 返回当前视图或提案、是否已提交及错误。确认时重新生成全部差异，不接受客户端指定的后继列表。
func (s *Store) timeline(ctx context.Context, project string, group bool, loc *time.Location, cmd *timelineRequest) (any, bool, error) {
	write := cmd != nil && cmd.Confirm != ""
	if write {
		if err := s.beginProjectWrite(); err != nil {
			return nil, false, err
		}
		defer s.endProjectWrite()
		s.removalMu.Lock()
		defer s.removalMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !write})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	view, tasks, err := readTimeline(tx, project, group, loc)
	if err != nil {
		return nil, false, err
	}
	if cmd == nil {
		return view, false, nil
	}
	if cmd.Version == "" || cmd.Version != view.Version {
		return nil, false, errTaskConflict
	}
	if cmd.Clear != (cmd.Span == nil) {
		return nil, false, errors.New("请明确设置或清除计划范围")
	}
	bars := make([]board.Bar, 0, len(view.Rows))
	for _, row := range view.Rows {
		bars = append(bars, row.Bar)
	}
	changes, err := board.ShiftPlan(bars, cmd.ID, cmd.Span, cmd.Cascade)
	if err != nil {
		return nil, false, err
	}
	token := timelineHash([]any{view.Version, cmd.ID, cmd.Cascade, changes})
	reply := map[string]any{"changes": changes, "token": token}
	if !write {
		return reply, false, nil
	}
	if token != cmd.Confirm {
		return nil, false, errTaskConflict
	}
	// 仅改工作明细和乐观版本。全部后继和出站记录共用一个事务，任一项变化或写锁竞争都整体回滚，不自动重试。
	now := time.Now().UTC()
	pending := make([]removalChange, 0, len(changes))
	for _, change := range changes {
		task := tasks[change.ID]
		work := task.details()
		work.PlanSpan = change.After
		task.Work = &work
		raw, err := task.encodeWork()
		if err != nil {
			return nil, false, err
		}
		result, err := tx.ExecContext(ctx, "UPDATE projects_tasks SET work_json=?,updated_at=? WHERE id=? AND project_id=? AND recycled_at IS NULL", raw, now, task.ID, task.ProjectID)
		if err != nil {
			return nil, false, err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return nil, false, errTaskConflict
		}
		// 跨项目顺延按实际任务归属各自记录，不能把同组其他项目的名称或任务写到发起项目。
		event := board.ScheduleChange(change.ID == cmd.ID, change.After == nil)
		if err = recordPlanChange(tx, task.ProjectID, task.ID, "", work.IterationID, work.IterationID, now, event); err != nil {
			return nil, false, err
		}
		pending = append(pending, removalChange{kind: "task", id: task.ID, at: now})
	}
	if err := stageRemovals(tx, pending); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	if err := s.flushRemovals(pending, nil); err != nil {
		return nil, true, errors.New("计划已更新，请核对同步登记")
	}
	return reply, true, nil
}

// handleTimeline 接收 w（响应流）与 r（读取、预览或批准请求），无返回值。错误沿用项目接口约定。
// 只通知项目页面，不发布日程改期或执行请求，时间块保持原样。
func (m *Module) handleTimeline(w http.ResponseWriter, r *http.Request) {
	var cmd *timelineRequest
	if r.Method == http.MethodPost {
		cmd = &timelineRequest{}
		if !decode(w, r, cmd) {
			return
		}
	}
	result, changed, err := m.st.timeline(r.Context(), chi.URLParam(r, "id"), r.URL.Query().Get("scope") == "group", m.Loc, cmd)
	if changed {
		m.changed("更新了任务计划区间")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}
