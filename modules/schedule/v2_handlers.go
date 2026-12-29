package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/schedule/domain"
)

const (
	memoryEntriesPrefKey = "schedule_memory_entries"
	sourceGrantsPrefKey  = "schedule_source_grants"
)

// mountV2Routes 注册 Schedule V2 全部扩展接口（Phase 3 / 4 / 6）。
func (m *Module) mountV2Routes(r chi.Router) {
	// Phase 3: 任务状态、子任务、周期操作、主动结转、统一分页搜索、目标验收/风险/拆解、回收站、跨端稍后
	r.Post("/schedule/todos/{id}/status", m.handleSetTodoStatus)
	r.Put("/schedule/todos/{id}/subtasks/{sid}/v2", m.handleUpdateSubtaskV2)
	r.Post("/schedule/todos/{id}/repeat-action", m.handleTodoRepeatAction)
	r.Post("/schedule/todos/carryover", m.handleTodoCarryover)
	r.Get("/schedule/search", m.handleUnifiedSearch)

	r.Post("/schedule/goals/{id}/confirm-complete", m.handleGoalConfirmComplete)
	r.Get("/schedule/goals/risks", m.handleGoalRisks)
	r.Post("/schedule/goals/{id}/decompose-apply", m.handleGoalDecomposeApply)

	r.Get("/schedule/recycle-bin", m.handleListRecycleBin)
	r.Post("/schedule/recycle-bin/soft-delete", m.handleRecycleSoftDelete)
	r.Post("/schedule/recycle-bin/restore", m.handleRecycleRestore)
	r.Post("/schedule/recycle-bin/purge", m.handleRecyclePurge)
	r.Post("/schedule/recycle-bin/purge-expired", m.handleRecyclePurgeExpired)

	r.Get("/schedule/reminders/global-snoozes", m.handleListGlobalSnoozes)
	r.Post("/schedule/reminders/global-snoozes", m.handleCreateGlobalSnooze)
	r.Post("/schedule/reminders/global-snoozes/{id}/dismiss", m.handleDismissGlobalSnooze)

	// Phase 4: 独立执行时间块、排程可用性、自动排程预览/应用、临时冲突差异/应用、统一快捷录入解析
	r.Get("/schedule/time-blocks", m.handleListTimeBlocks)
	r.Post("/schedule/time-blocks", m.handleCreateTimeBlock)
	r.Put("/schedule/time-blocks/{id}", m.handleUpdateTimeBlock)
	r.Delete("/schedule/time-blocks/{id}", m.handleDeleteTimeBlock)
	r.Post("/schedule/time-blocks/{id}/split", m.handleSplitTimeBlock)
	r.Post("/schedule/time-blocks/{id}/duplicate", m.handleDuplicateTimeBlock)
	r.Post("/schedule/time-blocks/merge", m.handleMergeTimeBlocks)

	r.Get("/schedule/scheduling/availability", m.handleSchedulingAvailability)
	r.Post("/schedule/scheduling/plan-preview", m.handleSchedulingPlanPreview)
	r.Post("/schedule/scheduling/plan-apply", m.handleSchedulingPlanApply)
	r.Post("/schedule/scheduling/conflict-diff", m.handleSchedulingConflictDiff)
	r.Post("/schedule/scheduling/conflict-apply", m.handleSchedulingConflictApply)
	r.Post("/schedule/quick-parse", m.handleQuickParse)

	// Phase 6: 基线冻结与收工复盘、结构化记忆中心、数据源分级授权与撤回
	r.Post("/schedule/planner/plans/{date}/confirm", m.handleConfirmDailyPlan)
	r.Get("/schedule/planner/plans/{date}/review", m.handleGetDailyReview)
	r.Put("/schedule/planner/plans/{date}/review", m.handleSaveDailyReview)

	r.Get("/schedule/memory/entries", m.handleListMemoryEntries)
	r.Post("/schedule/memory/entries", m.handleCreateMemoryEntry)
	r.Put("/schedule/memory/entries/{id}", m.handleUpdateMemoryEntry)
	r.Delete("/schedule/memory/entries/{id}", m.handleDeleteMemoryEntry)

	r.Get("/schedule/grants", m.handleGetSourceGrants)
	r.Put("/schedule/grants", m.handleSaveSourceGrants)
	r.Post("/schedule/grants/{source}/revoke", m.handleRevokeSourceGrant)
}

// ---------------------------------------------------------------- Phase 3: Task Status, Subtask V2, Repeat, Carryover

func (m *Module) handleSetTodoStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Status        string     `json:"status"`
		WaitingUntil  *time.Time `json:"waiting_until,omitempty"`
		AbandonReason string     `json:"abandon_reason,omitempty"`
		ConfirmParent bool       `json:"confirm_parent,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.Status = strings.TrimSpace(in.Status)
	if !validTodoStatus[in.Status] {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("不支持的任务状态: %s", in.Status))
		return
	}
	cur, err := m.st.GetScheduleTodo(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	now := m.now()

	if in.Status == TodoStatusDone {
		// Q9: 父任务提前完成且仍有未完子项时，如未显式确认则返回待确认子项清单。
		var openSubs []TodoSubtask
		for _, st := range cur.Subtasks {
			if !st.Done {
				openSubs = append(openSubs, st)
			}
		}
		if len(openSubs) > 0 && !in.ConfirmParent {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				"needs_subtask_confirm": true,
				"open_subtasks":         openSubs,
				"todo":                  m.enrichTodo(*cur, now),
			})
			return
		}
		completed, next, err := m.st.ToggleScheduleTodo(id, true, now, m.Loc)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		m.todosChanged("完成待办：" + completed.Title)
		resp := map[string]any{"todo": m.enrichTodo(*completed, now)}
		if next != nil {
			resp["next"] = m.enrichTodo(*next, now)
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	// 从完成状态撤销回活跃状态时，检查可恢复的时间块及冲突（Q12）。
	var restoredBlocks, blockConflicts []TimeBlock
	if cur.Done {
		if _, _, err := m.st.ToggleScheduleTodo(id, false, now, m.Loc); err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		restoredBlocks, blockConflicts, _ = m.st.RestoreReleasedBlocksForTodo(id, now)
		cur, err = m.st.GetScheduleTodo(id)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
	}

	cur.Status = in.Status
	cur.Done = false
	cur.DoneAt = nil
	if in.Status == TodoStatusWaiting {
		cur.WaitingUntil = in.WaitingUntil
	} else {
		cur.WaitingUntil = nil
	}
	if in.Status == TodoStatusAbandoned {
		cur.AbandonReason = strings.TrimSpace(in.AbandonReason)
		_, _ = m.st.ReleaseFutureBlocksForTodo(id, now)
	} else {
		cur.AbandonReason = ""
	}
	updated, err := m.st.UpdateScheduleTodo(id, *cur)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("更新待办状态：" + updated.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"todo":            m.enrichTodo(*updated, now),
		"restored_blocks": restoredBlocks,
		"block_conflicts": blockConflicts,
	})
}

func (m *Module) handleUpdateSubtaskV2(w http.ResponseWriter, r *http.Request) {
	todoID := chi.URLParam(r, "id")
	subID := chi.URLParam(r, "sid")
	var in struct {
		Title       *string    `json:"title,omitempty"`
		Done        *bool      `json:"done,omitempty"`
		Status      *string    `json:"status,omitempty"`
		SetDue      bool       `json:"set_due,omitempty"`
		DueAt       *time.Time `json:"due_at,omitempty"`
		PlannedDate *string    `json:"planned_date,omitempty"`
		EstMinutes  *int       `json:"est_minutes,omitempty"`
		SortOrder   *int       `json:"sort_order,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	td, err := m.st.GetScheduleTodo(todoID)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	var target *TodoSubtask
	for i := range td.Subtasks {
		if td.Subtasks[i].ID == subID {
			target = &td.Subtasks[i]
			break
		}
	}
	if target == nil {
		httpx.WriteErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	if in.Title != nil {
		v := strings.TrimSpace(*in.Title)
		if v == "" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("子任务标题不能为空"))
			return
		}
		target.Title = v
	}
	if in.Done != nil {
		target.Done = *in.Done
		if target.Done {
			target.Status = TodoStatusDone
		} else if target.Status == TodoStatusDone || target.Status == "" {
			target.Status = TodoStatusTodo
		}
	}
	if in.Status != nil && validTodoStatus[*in.Status] {
		target.Status = *in.Status
		target.Done = *in.Status == TodoStatusDone
	}
	if in.SetDue {
		target.DueAt = in.DueAt
	}
	if in.PlannedDate != nil {
		target.PlannedDate = strings.TrimSpace(*in.PlannedDate)
	}
	if in.EstMinutes != nil {
		target.EstMinutes = max(*in.EstMinutes, 0)
	}
	if in.SortOrder != nil {
		target.SortOrder = *in.SortOrder
	}

	nowUTC := time.Now().UTC()
	if _, err := m.st.db().Exec(
		`UPDATE schedule_todo_subtasks SET title=?, done=?, status=?, due_at=?, planned_date=?, est_minutes=?, sort_order=? WHERE id=? AND todo_id=?`,
		target.Title, target.Done, target.Status, timeArg(target.DueAt), target.PlannedDate, target.EstMinutes, target.SortOrder, subID, todoID,
	); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	_, _ = m.st.db().Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, nowUTC, todoID)
	m.st.recordSync(SyncModSchedule, "todo", todoID, false)

	// Q9: 全部子任务完成时不自动完成父任务，而是返回 prompt_complete_parent 询问用户。
	allDone := len(td.Subtasks) > 0
	for _, st := range td.Subtasks {
		if !st.Done {
			allDone = false
			break
		}
	}
	m.todosChanged("更新子任务：" + target.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"subtask":                target,
		"prompt_complete_parent": allDone && !td.Done,
	})
}

func (m *Module) handleTodoRepeatAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Action string `json:"action"` // skip | pause | resume | end
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cur, err := m.st.GetScheduleTodo(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	if cur.Repeat == "" || cur.Repeat == RepeatNone {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该待办不是周期任务"))
		return
	}
	now := m.now()
	switch in.Action {
	case "pause":
		cur.RepeatPaused = true
		updated, err := m.st.UpdateScheduleTodo(id, *cur)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		m.todosChanged("已暂停周期任务：" + updated.Title)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"todo": m.enrichTodo(*updated, now)})
	case "resume":
		cur.RepeatPaused = false
		updated, err := m.st.UpdateScheduleTodo(id, *cur)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		m.todosChanged("已恢复周期任务：" + updated.Title)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"todo": m.enrichTodo(*updated, now)})
	case "end":
		cur.Repeat = RepeatNone
		cur.RepeatUntil = nil
		cur.RepeatPaused = false
		updated, err := m.st.UpdateScheduleTodo(id, *cur)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		m.todosChanged("已结束周期系列：" + updated.Title)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"todo": m.enrichTodo(*updated, now)})
	case "skip":
		base := todoStartOfDay(now, m.Loc)
		if cur.DueAt != nil {
			base = cur.DueAt.In(m.Loc)
		}
		nextDue, ok := domain.NextOccurrence(base, now, domain.RecurrenceRule{
			Repeat:           cur.Repeat,
			Interval:         max(cur.RepeatInterval, 1),
			Days:             cur.RepeatDays,
			AnchorDay:        cur.RepeatDay,
			Mode:             cur.RepeatMode,
			InvalidDayPolicy: cur.InvalidDayPolicy,
			Until:            cur.RepeatUntil,
		}, m.Loc, IsWorkday)
		if !ok {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("周期系列已到达结束日期，无法跳过到下一期"))
			return
		}
		nextUTC := nextDue.UTC().Truncate(time.Second)
		cur.DueAt = &nextUTC
		updated, err := m.st.UpdateScheduleTodo(id, *cur)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		m.todosChanged("已跳过本期周期任务：" + updated.Title)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"todo": m.enrichTodo(*updated, now)})
	default:
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的周期操作（支持 skip / pause / resume / end）"))
	}
}

// handleTodoCarryover 集中批量处理未完成项去向（Q19：不自动篡改原截止时间）。
func (m *Module) handleTodoCarryover(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Decisions []struct {
			TodoID        string     `json:"todo_id"`
			Action        string     `json:"action"` // continue_tomorrow | set_planned_date | move_to_pool | set_waiting | abandon
			PlannedDate   string     `json:"planned_date,omitempty"`
			WaitingUntil  *time.Time `json:"waiting_until,omitempty"`
			AbandonReason string     `json:"abandon_reason,omitempty"`
		} `json:"decisions"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	now := m.now()
	tomorrowKey := todoStartOfDay(now, m.Loc).AddDate(0, 0, 1).Format("2006-01-02")

	type itemResult struct {
		TodoID string `json:"todo_id"`
		OK     bool   `json:"ok"`
		Error  string `json:"error,omitempty"`
	}
	results := make([]itemResult, 0, len(in.Decisions))
	succeeded := 0
	for _, d := range in.Decisions {
		td, err := m.st.GetScheduleTodo(d.TodoID)
		if err != nil {
			results = append(results, itemResult{TodoID: d.TodoID, OK: false, Error: err.Error()})
			continue
		}
		switch d.Action {
		case "continue_tomorrow":
			td.PlannedDate = tomorrowKey
			if td.Status == TodoStatusWaiting || td.Status == TodoStatusAbandoned {
				td.Status = TodoStatusTodo
			}
		case "set_planned_date":
			if strings.TrimSpace(d.PlannedDate) == "" {
				results = append(results, itemResult{TodoID: d.TodoID, OK: false, Error: "缺少目标计划日期"})
				continue
			}
			td.PlannedDate = strings.TrimSpace(d.PlannedDate)
		case "move_to_pool":
			td.PlannedDate = ""
			if td.Status == TodoStatusInProgress {
				td.Status = TodoStatusTodo
			}
		case "set_waiting":
			td.Status = TodoStatusWaiting
			td.WaitingUntil = d.WaitingUntil
		case "abandon":
			td.Status = TodoStatusAbandoned
			td.AbandonReason = strings.TrimSpace(d.AbandonReason)
			_, _ = m.st.ReleaseFutureBlocksForTodo(td.ID, now)
		default:
			results = append(results, itemResult{TodoID: d.TodoID, OK: false, Error: "未知结转动作: " + d.Action})
			continue
		}
		if _, err := m.st.UpdateScheduleTodo(td.ID, *td); err != nil {
			results = append(results, itemResult{TodoID: d.TodoID, OK: false, Error: err.Error()})
			continue
		}
		succeeded++
		results = append(results, itemResult{TodoID: d.TodoID, OK: true})
	}
	if succeeded > 0 {
		m.todosChanged(fmt.Sprintf("已批量处理 %d 项未完成待办", succeeded))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"succeeded": succeeded,
		"failed":    len(results) - succeeded,
		"results":   results,
	})
}

// ---------------------------------------------------------------- Unified Cursor-Paginated Search (Q45 / A13)

type unifiedSearchHit struct {
	Type        string     `json:"type"` // event | todo | subtask | goal | time_block | project_task
	ID          string     `json:"id"`
	ParentID    string     `json:"parent_id,omitempty"`
	Title       string     `json:"title"`
	Snippet     string     `json:"snippet,omitempty"`
	Status      string     `json:"status,omitempty"`
	Priority    int        `json:"priority,omitempty"`
	ListID      string     `json:"list_id,omitempty"`
	Date        string     `json:"date,omitempty"`
	At          *time.Time `json:"at,omitempty"`
	ProjectID   string     `json:"project_id,omitempty"`
	ProjectName string     `json:"project_name,omitempty"`
}

func (m *Module) handleUnifiedSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	typesParam := strings.TrimSpace(r.URL.Query().Get("types"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	listFilter := strings.TrimSpace(r.URL.Query().Get("list_id"))
	tagFilter := strings.TrimSpace(r.URL.Query().Get("tag"))
	cursor, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	if cursor < 0 {
		cursor = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var fromTime, toTime time.Time
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := parseTime(v); err == nil {
			fromTime = t
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := parseTime(v); err == nil {
			toTime = t
		}
	}

	wantType := map[string]bool{}
	if typesParam != "" {
		for _, p := range strings.Split(typesParam, ",") {
			if p = strings.TrimSpace(p); p != "" {
				wantType[p] = true
			}
		}
	}
	allowType := func(t string) bool { return len(wantType) == 0 || wantType[t] }
	matchesQ := func(fields ...string) bool {
		if q == "" {
			return true
		}
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f), q) {
				return true
			}
		}
		return false
	}

	var hits []unifiedSearchHit
	var unavailableSources []string

	if allowType("event") {
		if evs, err := m.st.ListScheduleEvents(); err == nil {
			for _, e := range evs {
				if !fromTime.IsZero() && e.EndAt.Before(fromTime) {
					continue
				}
				if !toTime.IsZero() && e.StartAt.After(toTime) {
					continue
				}
				if !matchesQ(e.Title, e.Description, e.Location) {
					continue
				}
				at := e.StartAt
				hits = append(hits, unifiedSearchHit{
					Type: "event", ID: e.ID, Title: e.Title, Snippet: e.Location,
					Date: e.StartAt.In(m.Loc).Format("2006-01-02"), At: &at, ProjectID: e.ProjectID,
				})
			}
		}
	}

	if allowType("todo") || allowType("subtask") {
		if todos, err := m.st.ListScheduleTodos(TodoFilter{View: "all", IncludeDone: true, ListID: listFilter, Tag: tagFilter, Now: m.now(), Loc: m.Loc}); err == nil {
			for _, td := range todos {
				st := td.EffectiveStatus()
				if statusFilter != "" && st != statusFilter {
					continue
				}
				if allowType("todo") && matchesQ(td.Title, td.Description, strings.Join(td.Tags, " ")) {
					dateStr := td.PlannedDate
					if dateStr == "" && td.DueAt != nil {
						dateStr = td.DueAt.In(m.Loc).Format("2006-01-02")
					}
					hits = append(hits, unifiedSearchHit{
						Type: "todo", ID: td.ID, Title: td.Title, Snippet: td.Description,
						Status: st, Priority: td.Priority, ListID: td.ListID, Date: dateStr, At: td.DueAt, ProjectID: td.ProjectID,
					})
				}
				if allowType("subtask") {
					for _, sub := range td.Subtasks {
						if matchesQ(sub.Title) {
							hits = append(hits, unifiedSearchHit{
								Type: "subtask", ID: sub.ID, ParentID: td.ID, Title: sub.Title,
								Snippet: "所属待办：" + td.Title, Status: sub.Status, Date: sub.PlannedDate, At: sub.DueAt,
							})
						}
					}
				}
			}
		}
	}

	if allowType("goal") {
		if goals, err := m.st.ListGoals(); err == nil {
			for _, g := range goals {
				if statusFilter != "" && g.Status != statusFilter {
					continue
				}
				if !matchesQ(g.Title, g.Description, g.AcceptanceCriteria) {
					continue
				}
				hits = append(hits, unifiedSearchHit{
					Type: "goal", ID: g.ID, ParentID: g.ParentID, Title: g.Title, Snippet: g.Description,
					Status: g.Status, Priority: g.Priority, At: g.TargetDate, ProjectID: g.ProjectID,
				})
			}
		}
	}

	if allowType("time_block") {
		if blocks, err := m.st.ListAllTimeBlocksForSync(); err == nil {
			for _, b := range blocks {
				if b.DeletedAt != nil || b.Status == "released" {
					continue
				}
				if !fromTime.IsZero() && b.EndAt.Before(fromTime) {
					continue
				}
				if !toTime.IsZero() && b.StartAt.After(toTime) {
					continue
				}
				if !matchesQ(b.Title) {
					continue
				}
				at := b.StartAt
				hits = append(hits, unifiedSearchHit{
					Type: "time_block", ID: b.ID, ParentID: b.TodoID, Title: b.Title,
					Status: b.Status, Date: b.PlanDate, At: &at,
				})
			}
		}
	}

	if allowType("project_task") {
		if !m.hasBrokerCapability("projects.list_tasks.v1") {
			unavailableSources = append(unavailableSources, "projects")
		} else {
			tasks := m.listProjectTasksViaBroker(r.Context(), q)
			for _, tk := range tasks {
				hits = append(hits, unifiedSearchHit{
					Type: "project_task", ID: tk.ID, Title: tk.Title, Status: tk.Status,
					Priority: tk.Priority, ProjectID: tk.ProjectID, ProjectName: tk.ProjectName, At: tk.DueAt,
				})
			}
		}
	}

	// 稳定排序以便游标分页确定性返回。
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Type != hits[j].Type {
			return hits[i].Type < hits[j].Type
		}
		if hits[i].Date != hits[j].Date {
			return hits[i].Date > hits[j].Date
		}
		return hits[i].ID < hits[j].ID
	})

	total := len(hits)
	if cursor > total {
		cursor = total
	}
	end := min(cursor+limit, total)
	page := hits[cursor:end]
	nextCursor := ""
	if end < total {
		nextCursor = strconv.Itoa(end)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":               page,
		"total":               total,
		"next_cursor":         nextCursor,
		"has_more":            end < total,
		"unavailable_sources": unavailableSources,
	})
}

func (m *Module) listProjectTasksViaBroker(ctx context.Context, q string) []plannerProjectTask {
	var projResp struct {
		Projects []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"projects"`
	}
	if ok, err := m.callBroker(ctx, "projects.list.v1", nil, &projResp); !ok || err != nil {
		return nil
	}
	qLower := strings.ToLower(strings.TrimSpace(q))
	var out []plannerProjectTask
	for _, p := range projResp.Projects {
		var tkResp struct {
			Tasks []plannerProjectTask `json:"tasks"`
		}
		if ok2, err2 := m.callBroker(ctx, "projects.list_tasks.v1", map[string]any{"project_id": p.ID}, &tkResp); ok2 && err2 == nil {
			for _, tk := range tkResp.Tasks {
				if qLower != "" && !strings.Contains(strings.ToLower(tk.Title), qLower) {
					continue
				}
				tk.ProjectID = p.ID
				tk.ProjectName = p.Name
				out = append(out, tk)
			}
		}
	}
	return out
}

// ---------------------------------------------------------------- Phase 3/6: Goals Acceptance, Risks & Idempotent Decompose

func (m *Module) handleGoalConfirmComplete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	g, err := m.st.GetGoal(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	g.Status = GoalStatusDone
	now := m.now().UTC()
	g.CompletedAt = &now
	updated, err := m.st.UpdateGoal(id, *g)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.changed("已验收完成目标：" + updated.Title)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// GoalRisk 描述一条可解释的目标风险提醒（Q30：停滞、临近截止、缺行动项、方向偏离）。
type GoalRisk struct {
	GoalID     string `json:"goal_id"`
	GoalTitle  string `json:"goal_title"`
	Kind       string `json:"kind"` // stalled | deadline_risk | no_actionable | plan_drift
	Severity   string `json:"severity"`
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion"`
}

func (m *Module) handleGoalRisks(w http.ResponseWriter, _ *http.Request) {
	goals, err := m.st.ListGoals()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	now := m.now()
	var risks []GoalRisk
	for _, g := range goals {
		if g.Status != GoalStatusActive {
			continue
		}
		if g.StalledDays >= 7 {
			risks = append(risks, GoalRisk{
				GoalID: g.ID, GoalTitle: g.Title, Kind: "stalled", Severity: "warn",
				Evidence:   fmt.Sprintf("已连续 %d 天无任务推进", g.StalledDays),
				Suggestion: "拆解 1 条 30 分钟内可执行的小任务并加入明日计划",
			})
		}
		if g.TodoTotal == 0 && g.ProgressMode == GoalProgressAuto {
			risks = append(risks, GoalRisk{
				GoalID: g.ID, GoalTitle: g.Title, Kind: "no_actionable", Severity: "info",
				Evidence:   "目标下尚无关联的可执行待办",
				Suggestion: "为该目标补充阶段或至少 1 条可执行待办",
			})
		}
		if g.TargetDate != nil {
			daysLeft := int(g.TargetDate.Sub(now).Hours() / 24)
			openLeft := g.TodoTotal - g.TodoDone
			if daysLeft <= 7 && openLeft > 0 && g.Progress < 80 {
				risks = append(risks, GoalRisk{
					GoalID: g.ID, GoalTitle: g.Title, Kind: "deadline_risk", Severity: "warn",
					Evidence:   fmt.Sprintf("距目标日仅剩 %d 天，当前进度 %d%%，剩余 %d 项未完待办", max(daysLeft, 0), g.Progress, openLeft),
					Suggestion: "优先锁定关键任务或评估调整目标日期与范围",
				})
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"risks": risks})
}

// handleGoalDecomposeApply 幂等提交目标拆解草稿（A11 修复）：
// 每个建议项带稳定 suggestion_id，重试去重，新建阶段失败时绝不把其任务静默改挂父目标。
func (m *Module) handleGoalDecomposeApply(w http.ResponseWriter, r *http.Request) {
	goalID := chi.URLParam(r, "id")
	parent, err := m.st.GetGoal(goalID)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	var in struct {
		Stages []struct {
			SuggestionID       string `json:"suggestion_id"`
			Title              string `json:"title"`
			Description        string `json:"description,omitempty"`
			Horizon            string `json:"horizon,omitempty"`
			Weight             int    `json:"weight,omitempty"`
			AcceptanceCriteria string `json:"acceptance_criteria,omitempty"`
			Tasks              []struct {
				SuggestionID string `json:"suggestion_id"`
				Title        string `json:"title"`
				Description  string `json:"description,omitempty"`
				EstMinutes   int    `json:"est_minutes,omitempty"`
				PlannedDate  string `json:"planned_date,omitempty"`
				Priority     int    `json:"priority,omitempty"`
			} `json:"tasks,omitempty"`
		} `json:"stages"`
		DirectTasks []struct {
			SuggestionID string `json:"suggestion_id"`
			Title        string `json:"title"`
			Description  string `json:"description,omitempty"`
			EstMinutes   int    `json:"est_minutes,omitempty"`
			PlannedDate  string `json:"planned_date,omitempty"`
			Priority     int    `json:"priority,omitempty"`
		} `json:"direct_tasks,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	type failItem struct {
		SuggestionID string `json:"suggestion_id"`
		Title        string `json:"title"`
		Error        string `json:"error"`
	}
	createdStages, reusedStages, createdTodos, reusedTodos := 0, 0, 0, 0
	var failures []failItem

	// 阶段目标只能拆出任务，不能再拆子阶段（Q28）。
	if parent.ParentID != "" && len(in.Stages) > 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("阶段目标最多两层，只能拆解出任务，不能再建子阶段"))
		return
	}

	for idx, st := range in.Stages {
		sid := strings.TrimSpace(st.SuggestionID)
		if sid == "" {
			sid = fmt.Sprintf("stage-%d-%s", idx, strings.TrimSpace(st.Title))
		}
		detGoalID := syncUUID5("goal-decompose-stage", goalID, sid)
		if _, gerr := m.st.GetGoal(detGoalID); gerr == nil {
			reusedStages++
		} else {
			horizon := st.Horizon
			if horizon == "" {
				horizon = GoalHorizonShort
			}
			g := Goal{
				ID:                 detGoalID,
				ParentID:           goalID,
				Title:              strings.TrimSpace(st.Title),
				Description:        st.Description,
				Horizon:            horizon,
				Status:             GoalStatusActive,
				Priority:           parent.Priority,
				ProgressMode:       GoalProgressAuto,
				Weight:             st.Weight,
				AcceptanceCriteria: st.AcceptanceCriteria,
				CreatedAt:          time.Now().UTC(),
				UpdatedAt:          time.Now().UTC(),
			}
			if verr := m.st.validateGoal(&g, nil); verr != nil {
				failures = append(failures, failItem{SuggestionID: sid, Title: st.Title, Error: verr.Error()})
				// A11: 阶段创建失败时，绝不把该阶段下任务静默改挂父目标。
				for _, tk := range st.Tasks {
					failures = append(failures, failItem{SuggestionID: tk.SuggestionID, Title: tk.Title, Error: "所属阶段创建失败，任务未挂入父目标"})
				}
				continue
			}
			if uerr := m.st.SyncUpsertGoal(g); uerr != nil {
				failures = append(failures, failItem{SuggestionID: sid, Title: st.Title, Error: uerr.Error()})
				continue
			}
			m.st.recordSync(SyncModSchedule, "goal", g.ID, false)
			createdStages++
		}
		for tidx, tk := range st.Tasks {
			tsid := strings.TrimSpace(tk.SuggestionID)
			if tsid == "" {
				tsid = fmt.Sprintf("task-%d-%s", tidx, strings.TrimSpace(tk.Title))
			}
			detTodoID := syncUUID5("goal-decompose-todo", detGoalID, tsid)
			if _, terr := m.st.GetScheduleTodo(detTodoID); terr == nil {
				reusedTodos++
				continue
			}
			if _, cerr := m.st.CreateScheduleTodo(ScheduleTodo{
				ID:          detTodoID,
				Title:       tk.Title,
				Description: tk.Description,
				GoalID:      detGoalID,
				EstMinutes:  tk.EstMinutes,
				PlannedDate: tk.PlannedDate,
				Priority:    tk.Priority,
				AllDay:      true,
			}); cerr != nil {
				failures = append(failures, failItem{SuggestionID: tsid, Title: tk.Title, Error: cerr.Error()})
				continue
			}
			createdTodos++
		}
	}

	for tidx, tk := range in.DirectTasks {
		tsid := strings.TrimSpace(tk.SuggestionID)
		if tsid == "" {
			tsid = fmt.Sprintf("direct-%d-%s", tidx, strings.TrimSpace(tk.Title))
		}
		detTodoID := syncUUID5("goal-decompose-todo", goalID, tsid)
		if _, terr := m.st.GetScheduleTodo(detTodoID); terr == nil {
			reusedTodos++
			continue
		}
		if _, cerr := m.st.CreateScheduleTodo(ScheduleTodo{
			ID:          detTodoID,
			Title:       tk.Title,
			Description: tk.Description,
			GoalID:      goalID,
			EstMinutes:  tk.EstMinutes,
			PlannedDate: tk.PlannedDate,
			Priority:    tk.Priority,
			AllDay:      true,
		}); cerr != nil {
			failures = append(failures, failItem{SuggestionID: tsid, Title: tk.Title, Error: cerr.Error()})
			continue
		}
		createdTodos++
	}

	if createdStages > 0 || createdTodos > 0 {
		m.todosChanged("采纳目标拆解草稿")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"created_stages": createdStages,
		"reused_stages":  reusedStages,
		"created_todos":  createdTodos,
		"reused_todos":   reusedTodos,
		"failed":         len(failures),
		"failures":       failures,
	})
}

// ---------------------------------------------------------------- Phase 3: Recycle Bin & Global Snoozes

func (m *Module) handleListRecycleBin(w http.ResponseWriter, _ *http.Request) {
	items, err := m.st.ListRecycleBin(m.now())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":          items,
		"retention_days": RecycleBinRetentionDays,
	})
}

func (m *Module) handleRecycleSoftDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TodoIDs  []string `json:"todo_ids,omitempty"`
		EventIDs []string `json:"event_ids,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	now := m.now()
	batchID := ""
	total := 0
	if len(in.TodoIDs) > 0 {
		b, n, err := m.st.SoftDeleteTodos(in.TodoIDs, now)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		batchID = b
		total += n
	}
	for _, eid := range in.EventIDs {
		if b, err := m.st.SoftDeleteEvent(eid, now); err == nil {
			if batchID == "" {
				batchID = b
			}
			total++
		}
	}
	if total > 0 {
		m.todosChanged(fmt.Sprintf("已移入回收站（%d 项，保留 %d 天）", total, RecycleBinRetentionDays))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted":        total,
		"batch_id":       batchID,
		"retention_days": RecycleBinRetentionDays,
	})
}

func (m *Module) handleRecycleRestore(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EntityType string `json:"entity_type,omitempty"`
		EntityID   string `json:"entity_id,omitempty"`
		BatchID    string `json:"batch_id,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.st.RestoreRecycleBinItem(in.EntityType, in.EntityID, in.BatchID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if n > 0 {
		m.todosChanged(fmt.Sprintf("已从回收站恢复 %d 项", n))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"restored": n})
}

func (m *Module) handleRecyclePurge(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EntityType string `json:"entity_type"`
		EntityID   string `json:"entity_id"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.PurgeRecycleBinItem(in.EntityType, in.EntityID); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("已彻底删除回收站条目")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"purged": true})
}

func (m *Module) handleRecyclePurgeExpired(w http.ResponseWriter, _ *http.Request) {
	n, err := m.st.PurgeExpiredRecycleBin(m.now(), RecycleBinRetentionDays)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"purged": n})
}

func (m *Module) handleListGlobalSnoozes(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListAllGlobalSnoozesForSync()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"snoozes": list})
}

func (m *Module) handleCreateGlobalSnooze(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EntityType    string    `json:"entity_type"`
		EntityID      string    `json:"entity_id"`
		OccurrenceKey string    `json:"occurrence_key,omitempty"`
		RuleID        string    `json:"rule_id,omitempty"`
		FireAt        time.Time `json:"fire_at"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.FireAt.IsZero() {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少触发时间 fire_at"))
		return
	}
	saved, err := m.st.SaveGlobalSnooze(GlobalSnooze{
		EntityType:    in.EntityType,
		EntityID:      in.EntityID,
		OccurrenceKey: in.OccurrenceKey,
		RuleID:        in.RuleID,
		FireAt:        in.FireAt.UTC(),
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("已设置全端稍后提醒")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDismissGlobalSnooze(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	cur, err := m.st.GetGlobalSnooze(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	cur.Dismissed = true
	saved, err := m.st.SaveGlobalSnooze(*cur)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
}

// ---------------------------------------------------------------- Phase 6: Daily Baseline Confirm, Review, Memory Center, Source Grants

// handleConfirmDailyPlan 首次确认当天计划时冻结不可变基线快照，并记录锁定重点顺序（Q20 / Q26）。
func (m *Module) handleConfirmDailyPlan(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		LockedFocusIDs []string `json:"locked_focus_ids,omitempty"`
		PlanTimezone   string   `json:"plan_timezone,omitempty"`
		OpID           string   `json:"op_id,omitempty"`
	}
	_ = decodeBody(w, r, &in)

	plan, err := m.st.GetDailyPlanByDate(date)
	if errors.Is(err, ErrNotFound) {
		// 支持无 AI / 无生成计划时直接手动确认今日计划（Q2）。
		plan = &DailyPlan{
			ID:       DailyPlanID(date),
			PlanDate: date,
			Status:   "active",
			Model:    "manual",
		}
	} else if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	now := m.now().UTC()
	if in.PlanTimezone != "" {
		plan.PlanTimezone = in.PlanTimezone
	} else if plan.PlanTimezone == "" {
		plan.PlanTimezone = m.effectiveTimezoneName()
	}
	if len(in.LockedFocusIDs) > 0 {
		plan.LockedFocusIDs = in.LockedFocusIDs
	}
	plan.Status = "active"

	// Q26: 仅在首次确认时冻结基线；后续调整只追加 Changes，绝不覆盖首次基线！
	if plan.Baseline == nil {
		lockedSet := map[string]bool{}
		for _, fid := range plan.LockedFocusIDs {
			lockedSet[fid] = true
		}
		var baseItems []domain.BaselineItem
		for _, it := range plan.Items {
			if it.Dismissed {
				continue
			}
			baseItems = append(baseItems, domain.BaselineItem{
				ItemID:     it.ID,
				TodoID:     it.TodoID,
				Title:      it.Title,
				IsFocus:    it.IsTop || lockedSet[it.ID] || lockedSet[it.TodoID],
				EstMinutes: it.EstMinutes,
				SortOrder:  it.SortOrder,
			})
		}
		// 若无计划条目，则把当日 planned_date 的活跃待办冻结进基线。
		if len(baseItems) == 0 {
			if todos, terr := m.st.ListScheduleTodos(TodoFilter{View: "all", Now: m.now(), Loc: m.Loc}); terr == nil {
				for idx, td := range todos {
					if td.PlannedDate == date {
						baseItems = append(baseItems, domain.BaselineItem{
							ItemID:     td.ID,
							TodoID:     td.ID,
							Title:      td.Title,
							IsFocus:    lockedSet[td.ID],
							EstMinutes: td.EstMinutes,
							SortOrder:  idx + 1,
						})
					}
				}
			}
		}
		plan.Baseline = &domain.PlanBaselineSnapshot{
			PlanDate:    date,
			ConfirmedAt: now,
			Items:       baseItems,
		}
	} else if in.OpID != "" {
		plan.Changes = mergeIntraDayChanges(plan.Changes, []IntraDayChange{{
			OpID: in.OpID, Kind: "focus_change", Note: "更新锁定重点顺序", At: now,
		}})
	}

	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("已确认今日计划基线")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleGetDailyReview(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	loc := m.effectivePlanningLocation()
	dayStart, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("日期格式无效"))
		return
	}
	dayEnd := dayStart.AddDate(0, 0, 1)

	plan, _ := m.st.GetDailyPlanByDate(date)
	var baseline *domain.PlanBaselineSnapshot
	var savedReview *DailyReviewRecord
	var changes []IntraDayChange
	if plan != nil {
		baseline = plan.Baseline
		savedReview = plan.Review
		changes = plan.Changes
	}

	// 收集当日完成的唯一待办成果（Q5 C：完成时间仅用于日期归属，绝不推算工时）。
	var completed []domain.CompletedTaskOutcome
	var unfinished []ScheduleTodo
	if todos, err := m.st.ListScheduleTodos(TodoFilter{View: "all", IncludeDone: true, Now: m.now(), Loc: loc}); err == nil {
		for _, td := range todos {
			if td.Done && td.DoneAt != nil {
				dt := td.DoneAt.In(loc)
				if !dt.Before(dayStart) && dt.Before(dayEnd) {
					completed = append(completed, domain.CompletedTaskOutcome{
						TaskID:      td.ID,
						Title:       td.Title,
						CompletedAt: *td.DoneAt,
						GoalID:      td.GoalID,
					})
				}
			} else if !td.Done && td.EffectiveStatus() != TodoStatusAbandoned {
				if td.PlannedDate == date || (td.DueAt != nil && td.DueAt.In(loc).Before(dayEnd)) {
					unfinished = append(unfinished, td)
				}
			}
		}
	}

	// 收集当日执行时间块的预留分布（只表示计划预留，按区间并集统计）。
	var plannedBlocks []domain.PlannedBlockDistribution
	if blocks, err := m.st.ListTimeBlocksByDate(date); err == nil {
		for _, b := range blocks {
			if b.Status == "released" {
				continue
			}
			cat := "work"
			if b.ExternalSource != "" {
				cat = b.ExternalSource
			}
			plannedBlocks = append(plannedBlocks, domain.PlannedBlockDistribution{
				Category: cat,
				Interval: domain.Interval{Start: b.StartAt, End: b.EndAt},
			})
		}
	}

	metrics := domain.ComputeDailyReviewMetrics(baseline, completed, plannedBlocks)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"plan_date":  date,
		"metrics":    metrics,
		"baseline":   baseline,
		"changes":    changes,
		"review":     savedReview,
		"completed":  completed,
		"unfinished": unfinished,
	})
}

func (m *Module) handleSaveDailyReview(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		Status         string   `json:"status"` // draft | completed | skipped
		TopAchievement string   `json:"top_achievement"`
		ImpactFactors  []string `json:"impact_factors"`
		Reflection     string   `json:"reflection"`
		TomorrowFocus  []string `json:"tomorrow_focus"`
		ExportToNote   bool     `json:"export_to_note,omitempty"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	plan, err := m.st.GetDailyPlanByDate(date)
	if errors.Is(err, ErrNotFound) {
		plan = &DailyPlan{ID: DailyPlanID(date), PlanDate: date, Status: "active", Model: "manual"}
	} else if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if in.Status == "" {
		in.Status = "completed"
	}
	rec := DailyReviewRecord{
		Status:         in.Status,
		TopAchievement: strings.TrimSpace(in.TopAchievement),
		ImpactFactors:  in.ImpactFactors,
		Reflection:     strings.TrimSpace(in.Reflection),
		TomorrowFocus:  in.TomorrowFocus,
		UpdatedAt:      m.now().UTC(),
	}
	if plan.Review != nil && plan.Review.ExportedNoteID != "" {
		rec.ExportedNoteID = plan.Review.ExportedNoteID
	}

	var noteWarning string
	if in.ExportToNote {
		var md strings.Builder
		fmt.Fprintf(&md, "# %s 每日复盘\n\n", date)
		if rec.TopAchievement != "" {
			fmt.Fprintf(&md, "## 最有价值的成果\n%s\n\n", rec.TopAchievement)
		}
		if len(rec.ImpactFactors) > 0 {
			fmt.Fprintf(&md, "## 影响计划的因素\n- %s\n\n", strings.Join(rec.ImpactFactors, "\n- "))
		}
		if rec.Reflection != "" {
			fmt.Fprintf(&md, "## 收工反思\n%s\n\n", rec.Reflection)
		}
		if len(rec.TomorrowFocus) > 0 {
			fmt.Fprintf(&md, "## 明日重点\n- %s\n", strings.Join(rec.TomorrowFocus, "\n- "))
		}
		var noteRes struct {
			ID string `json:"id"`
		}
		ok, berr := m.callBroker(r.Context(), "notes.create.v1", map[string]any{
			"title":   fmt.Sprintf("每日复盘 %s", date),
			"content": md.String(),
		}, &noteRes)
		if !ok {
			noteWarning = "笔记模块未启用，复盘已仅保存在日程中"
		} else if berr != nil {
			noteWarning = "转存笔记失败：" + berr.Error()
		} else if noteRes.ID != "" {
			rec.ExportedNoteID = noteRes.ID
		}
	}

	plan.Review = &rec
	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("已保存每日复盘：" + date)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"plan":         saved,
		"review":       saved.Review,
		"note_warning": noteWarning,
	})
}

// ---------------------------------------------------------------- Memory Center CRUD (Q32)
// 记忆条目嵌套保存在 AIUserProfile.Entries 中，复用 `ai_user_profile` 偏好同步键，
// 保证 Outbox 实体键与 PrefSpecs 完全一致且支持 NeedsRebuild 隐私过滤（AGENTS.md §1.2 #1 / A8）。

func (s *scheduleStore) ListMemoryEntries() ([]MemoryEntry, error) {
	prof, err := s.GetAIUserProfile()
	if err != nil {
		return nil, err
	}
	if prof.Entries == nil {
		return []MemoryEntry{}, nil
	}
	return prof.Entries, nil
}

func (s *scheduleStore) SaveMemoryEntries(list []MemoryEntry) error {
	prof, err := s.GetAIUserProfile()
	if err != nil {
		return err
	}
	if list == nil {
		list = []MemoryEntry{}
	}
	prof.Entries = list
	prof.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	return s.SaveAIUserProfile(prof)
}

func (m *Module) handleListMemoryEntries(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListMemoryEntries()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	now := m.now().UTC()
	active := make([]MemoryEntry, 0, len(list))
	for _, it := range list {
		if it.ExpiresAt != nil && it.ExpiresAt.Before(now) {
			continue
		}
		active = append(active, it)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": active})
}

func (m *Module) handleCreateMemoryEntry(w http.ResponseWriter, r *http.Request) {
	var in MemoryEntry
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.Content = strings.TrimSpace(in.Content)
	if in.Content == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("记忆内容不能为空"))
		return
	}
	if in.Category == "" {
		in.Category = "fixed_pref"
	}
	if in.Source == "" {
		in.Source = "user"
	}
	in.ID = uuid.NewString()
	in.UpdatedAt = m.now().UTC()
	list, _ := m.st.ListMemoryEntries()
	list = append(list, in)
	if err := m.st.SaveMemoryEntries(list); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypePreferencesChanged, Source: m.ID(), Summary: "新增规划记忆条目"})
	}
	httpx.WriteJSON(w, http.StatusOK, in)
}

func (m *Module) handleUpdateMemoryEntry(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in MemoryEntry
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	list, err := m.st.ListMemoryEntries()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	found := false
	for i := range list {
		if list[i].ID == id {
			if strings.TrimSpace(in.Content) != "" {
				list[i].Content = strings.TrimSpace(in.Content)
			}
			if in.Category != "" {
				list[i].Category = in.Category
			}
			list[i].Evidence = in.Evidence
			list[i].ExpiresAt = in.ExpiresAt
			list[i].Pinned = in.Pinned
			list[i].NoLearn = in.NoLearn
			list[i].UpdatedAt = m.now().UTC()
			in = list[i]
			found = true
			break
		}
	}
	if !found {
		httpx.WriteErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	if err := m.st.SaveMemoryEntries(list); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, in)
}

func (m *Module) handleDeleteMemoryEntry(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	list, err := m.st.ListMemoryEntries()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]MemoryEntry, 0, len(list))
	removed := false
	for _, it := range list {
		if it.ID == id {
			removed = true
			continue
		}
		out = append(out, it)
	}
	if !removed {
		httpx.WriteErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	if err := m.st.SaveMemoryEntries(out); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// ---------------------------------------------------------------- Source Grants & Revocation (Q33 / Q61)

func defaultSourceGrants() []SourceGrant {
	now := time.Now().UTC()
	return []SourceGrant{
		{Source: "todos", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "goals", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "schedule_events", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "projects", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "notes", Level: "local_only", AllowLocked: false, GrantVersion: 1, UpdatedAt: now},
		{Source: "practice", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "codelab", Level: "summary_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "collect", Level: "local_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "rss", Level: "local_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "github", Level: "local_only", GrantVersion: 1, UpdatedAt: now},
		{Source: "books", Level: "local_only", GrantVersion: 1, UpdatedAt: now},
	}
}

func (s *scheduleStore) GetSourceGrants() ([]SourceGrant, error) {
	var list []SourceGrant
	ok, err := s.getAppSettingJSON(sourceGrantsPrefKey, false, &list)
	if err != nil {
		return nil, err
	}
	if !ok || len(list) == 0 {
		return defaultSourceGrants(), nil
	}
	return list, nil
}

func (s *scheduleStore) SaveSourceGrants(list []SourceGrant) error {
	// 授权状态属设备安全策略，不随普通偏好旁路泄漏（仅本机持久或受控同步）。
	return s.putAppSettingJSON(sourceGrantsPrefKey, list, false, false)
}

func (m *Module) handleGetSourceGrants(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.GetSourceGrants()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"grants": list})
}

func (m *Module) handleSaveSourceGrants(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Grants []SourceGrant `json:"grants"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	now := m.now().UTC()
	for i := range in.Grants {
		if in.Grants[i].GrantVersion <= 0 {
			in.Grants[i].GrantVersion = 1
		} else {
			in.Grants[i].GrantVersion++
		}
		in.Grants[i].UpdatedAt = now
	}
	if err := m.st.SaveSourceGrants(in.Grants); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"grants": in.Grants})
}

// handleRevokeSourceGrant 撤回指定数据源授权：立即停用、清理该来源派生记忆与摘要并标记混合画像待重建（Q33 / A8）。
func (m *Module) handleRevokeSourceGrant(w http.ResponseWriter, r *http.Request) {
	source := strings.TrimSpace(chi.URLParam(r, "source"))
	if source == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少来源名称"))
		return
	}
	grants, _ := m.st.GetSourceGrants()
	now := m.now().UTC()
	found := false
	for i := range grants {
		if grants[i].Source == source {
			grants[i].Level = "disabled"
			grants[i].AllowLocked = false
			grants[i].GrantVersion++
			grants[i].UpdatedAt = now
			found = true
			break
		}
	}
	if !found {
		grants = append(grants, SourceGrant{Source: source, Level: "disabled", GrantVersion: 1, UpdatedAt: now})
	}
	if err := m.st.SaveSourceGrants(grants); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	// 清理该来源派生的记忆条目，保留用户独立输入。
	removedMem := 0
	if entries, err := m.st.ListMemoryEntries(); err == nil {
		kept := make([]MemoryEntry, 0, len(entries))
		for _, e := range entries {
			if e.Source == source {
				removedMem++
				continue
			}
			kept = append(kept, e)
		}
		if removedMem > 0 {
			_ = m.st.SaveMemoryEntries(kept)
		}
	}

	// 撤回 notes 授权时，立即清理受限笔记摘要并将混合画像标记 NeedsRebuild=true。
	removedDigests := 0
	if source == "notes" {
		if digests, err := m.listNoteDigests(r.Context(), 0, true); err == nil {
			ids := make([]string, 0, len(digests))
			for _, d := range digests {
				ids = append(ids, d.NoteID)
			}
			removedDigests, _ = m.deleteNoteDigests(r.Context(), ids)
		}
		_ = m.st.MarkAIUserProfileNeedsRebuild()
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"source":          source,
		"revoked":         true,
		"removed_memory":  removedMem,
		"removed_digests": removedDigests,
		"note":            "已停止后续读取与派生内容同步；此前已送达外部模型的历史请求无法由本地撤销。",
	})
}

func (m *Module) effectiveTimezoneName() string {
	if cfg, err := m.st.GetScheduleSettings(); err == nil && strings.TrimSpace(cfg.PlanningTimezone) != "" {
		return strings.TrimSpace(cfg.PlanningTimezone)
	}
	if m.Loc != nil && m.Loc.String() != "" {
		return m.Loc.String()
	}
	return "Local"
}

func (m *Module) effectivePlanningLocation() *time.Location {
	if cfg, err := m.st.GetScheduleSettings(); err == nil && strings.TrimSpace(cfg.PlanningTimezone) != "" {
		if l, lerr := time.LoadLocation(strings.TrimSpace(cfg.PlanningTimezone)); lerr == nil {
			return l
		}
	}
	if m.Loc != nil {
		return m.Loc
	}
	return time.Local
}

// 避免未使用的 context import
var _ = context.Background
var _ = json.Marshal
