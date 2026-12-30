package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
)

const timedTodoLength = 30 * time.Minute

// TodoItem is the API view of a ScheduleTodo enriched with resolved metadata.
type TodoItem struct {
	ScheduleTodo
	ProjectName string           `json:"project_name,omitempty"`
	Overdue     bool             `json:"overdue,omitempty"`
	Targets     []PlanTargetView `json:"targets,omitempty"`
}

func (m *Module) mountTodos(r chi.Router) {
	r.Get("/schedule/todo-lists", m.handleListTodoLists)
	r.Post("/schedule/todo-lists", m.handleCreateTodoList)
	r.Put("/schedule/todo-lists/{id}", m.handleUpdateTodoList)
	r.Delete("/schedule/todo-lists/{id}", m.handleDeleteTodoList)

	r.Get("/schedule/todos", m.handleListTodos)
	r.Post("/schedule/todos", m.handleCreateTodo)
	r.Post("/schedule/todos/reorder", m.handleReorderTodos)
	r.Post("/schedule/todos/batch", m.handleBatchTodos)
	r.Get("/schedule/search", m.handleSearch)
	r.Get("/schedule/todos/{id}", m.handleGetTodo)
	r.Put("/schedule/todos/{id}", m.handleUpdateTodo)
	r.Delete("/schedule/todos/{id}", m.handleDeleteTodo)
	r.Post("/schedule/todos/{id}/toggle", m.handleToggleTodo)
	r.Post("/schedule/todos/{id}/promote", m.handlePromoteTodo)

	r.Post("/schedule/todos/{id}/subtasks", m.handleCreateSubtask)
	r.Put("/schedule/todos/{id}/subtasks/{sid}", m.handleUpdateSubtask)
	r.Delete("/schedule/todos/{id}/subtasks/{sid}", m.handleDeleteSubtask)
}

func (m *Module) enrichTodo(t ScheduleTodo, now time.Time) TodoItem {
	pname := ""
	if t.ProjectID != "" {
		pname = m.projectNameMap()[t.ProjectID]
	}
	items := []TodoItem{{
		ScheduleTodo: t,
		ProjectName:  pname,
		Overdue:      IsTodoOverdue(&t, now, m.Loc),
	}}
	m.enrichTodoItems(items)
	return items[0]
}

func (m *Module) projectNameMap() map[string]string {
	names := map[string]string{}
	var resp struct {
		Projects []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"projects"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Archived projects included: a todo or event linked to one still shows its project's name.
	if ok, err := m.callBroker(ctx, "projects.list.v1", map[string]any{"include_archived": true}, &resp); ok && err == nil {
		for _, p := range resp.Projects {
			names[p.ID] = p.Name
		}
	}
	return names
}

func (m *Module) todoOccurrences(from, to time.Time) []Occurrence {
	todos, err := m.st.ListDatedScheduleTodos()
	if err != nil {
		return nil
	}
	names := m.projectNameMap()
	out := make([]Occurrence, 0, len(todos))
	for _, t := range todos {
		if t.DueAt == nil {
			continue
		}
		start := t.DueAt.UTC()
		end := start.Add(timedTodoLength)
		if t.AllDay {
			end = start.In(m.Loc).AddDate(0, 0, 1).UTC()
		}
		if !end.After(from) || !start.Before(to) {
			continue
		}
		ev := ScheduleEvent{
			ID:             "todo:" + t.ID,
			Title:          t.Title,
			Description:    t.Description,
			StartAt:        start,
			EndAt:          end,
			AllDay:         t.AllDay,
			RemindMinutes:  t.RemindMinutes,
			Repeat:         t.Repeat,
			RepeatUntil:    t.RepeatUntil,
			RepeatInterval: t.RepeatInterval,
			RepeatDays:     t.RepeatDays,
			NoteID:         t.NoteID,
			ProjectID:      t.ProjectID,
			CreatedAt:      t.CreatedAt,
			UpdatedAt:      t.UpdatedAt,
		}
		out = append(out, Occurrence{
			ScheduleEvent: ev,
			Start:         start,
			End:           end,
			Source:        "todo",
			Ref:           t.ID,
			ProjectName:   names[t.ProjectID],
			Done:          t.Done,
			Priority:      t.Priority,
		})
	}
	return out
}

func (m *Module) checkTodoReminders(since, now time.Time, allDayAt time.Duration) []dueReminder {
	var out []dueReminder
	todos, err := m.st.ListDatedScheduleTodos()
	if err != nil {
		log.Printf("[schedule] 读取待办失败: %v", err)
		return nil
	}
	for i := range todos {
		t := &todos[i]
		if t.Done || t.DueAt == nil || t.RemindMinutes < 0 {
			continue
		}
		ev := ScheduleEvent{
			ID:            t.ID,
			Title:         t.Title,
			StartAt:       t.DueAt.UTC(),
			EndAt:         t.DueAt.UTC().Add(timedTodoLength),
			AllDay:        t.AllDay,
			RemindMinutes: t.RemindMinutes,
			Repeat:        RepeatNone,
			RemindedAt:    t.RemindedAt,
			CreatedAt:     t.CreatedAt,
		}
		occ, ok := DueReminder(&ev, since, now, m.Loc, allDayAt)
		if !ok || createdAfterReminder(&ev, occ, now, allDayAt) {
			continue
		}
		if err := m.st.SetTodoReminded(t.ID, occ); err != nil {
			log.Printf("[schedule] 记录待办提醒失败: %v", err)
			continue
		}
		out = append(out, dueReminder{
			at: reminderTime(&ev, occ, allDayAt),
			ev: events.Event{
				Type:     EventTypeScheduleReminder,
				Source:   m.ID(),
				Severity: events.SeverityInfo,
				Summary:  "待办提醒：" + t.Title,
				Detail:   m.describeTodo(t, occ, now),
				Link:     &events.Link{Module: m.ID(), Tab: "todos", Ref: t.ID},
				Persist:  true,
			},
		})
	}
	return out
}

func (m *Module) describeTodo(t *ScheduleTodo, occ, now time.Time) string {
	occ = occ.In(m.Loc)
	s := dayLabel(occ, now.In(m.Loc))
	if t.AllDay {
		s += " 全天截止"
	} else {
		s += " " + occ.Format("15:04")
		if d := occ.Sub(now); d >= time.Minute {
			s += fmt.Sprintf(" · %s后截止", humanDur(d))
		}
	}
	return s
}

// ---------------------------------------------------------------- Todo Lists & Todos HTTP

func decodeTodoJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return false
	}
	return true
}

func writeTodoStoreErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("记录不存在"))
		return
	}
	httpx.WriteErr(w, http.StatusBadRequest, err)
}

func (m *Module) handleListTodoLists(w http.ResponseWriter, _ *http.Request) {
	lists, err := m.st.ListTodoLists()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	counts, err := m.st.TodoSmartCounts(m.now(), m.Loc)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"lists": lists, "counts": counts})
}

func (m *Module) handleCreateTodoList(w http.ResponseWriter, r *http.Request) {
	var in TodoList
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	l, err := m.st.CreateTodoList(in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("新建待办清单：" + l.Name)
	httpx.WriteJSON(w, http.StatusOK, l)
}

func (m *Module) handleUpdateTodoList(w http.ResponseWriter, r *http.Request) {
	var in TodoList
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	l, err := m.st.UpdateTodoList(chi.URLParam(r, "id"), in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("修改待办清单：" + l.Name)
	httpx.WriteJSON(w, http.StatusOK, l)
}

func (m *Module) handleDeleteTodoList(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteTodoList(chi.URLParam(r, "id")); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("删除待办清单")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleListTodos(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := TodoFilter{
		View:        q.Get("view"),
		ListID:      q.Get("list_id"),
		ProjectID:   q.Get("project_id"),
		GoalID:      q.Get("goal_id"),
		Tag:         q.Get("tag"),
		Q:           q.Get("q"),
		IncludeDone: q.Get("include_done") == "1" || q.Get("include_done") == "true",
		Now:         m.now(),
		Loc:         m.Loc,
	}
	if ps := q.Get("priority"); ps != "" {
		if p, err := strconv.Atoi(ps); err == nil {
			f.Priority = &p
		}
	}
	list, err := m.st.ListScheduleTodos(f)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	names := m.projectNameMap()
	now := m.now()
	out := make([]TodoItem, 0, len(list))
	for _, t := range list {
		out = append(out, TodoItem{
			ScheduleTodo: t,
			ProjectName:  names[t.ProjectID],
			Overdue:      IsTodoOverdue(&t, now, m.Loc),
		})
	}
	m.enrichTodoItems(out)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"todos": out})
}

func (m *Module) handleGetTodo(w http.ResponseWriter, r *http.Request) {
	t, err := m.st.GetScheduleTodo(chi.URLParam(r, "id"))
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.enrichTodo(*t, m.now()))
}

func (m *Module) handleCreateTodo(w http.ResponseWriter, r *http.Request) {
	in := ScheduleTodo{
		AllDay:        true,
		RemindMinutes: NoReminder,
		Repeat:        RepeatNone,
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	t, err := m.st.CreateScheduleTodo(in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("新建待办：" + t.Title)
	httpx.WriteJSON(w, http.StatusOK, m.enrichTodo(*t, m.now()))
}

func (m *Module) handleUpdateTodo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	old, err := m.st.GetScheduleTodo(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	in := *old
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	t, err := m.st.UpdateScheduleTodo(id, in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("修改待办：" + t.Title)
	httpx.WriteJSON(w, http.StatusOK, m.enrichTodo(*t, m.now()))
}

func (m *Module) handleDeleteTodo(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteScheduleTodo(chi.URLParam(r, "id")); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("删除待办")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleToggleTodo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Done *bool `json:"done"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeTodoJSON(w, r, &in) {
			return
		}
	}
	var target bool
	if in.Done != nil {
		target = *in.Done
	} else {
		cur, err := m.st.GetScheduleTodo(id)
		if err != nil {
			writeTodoStoreErr(w, err)
			return
		}
		target = !cur.Done
	}
	now := m.now()
	var generated *ScheduleTodo
	if !target {
		generated, _ = m.st.NextTodoOf(id)
	}
	completed, next, err := m.st.ToggleScheduleTodo(id, target, now, m.Loc)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	verb := "完成待办："
	if !completed.Done {
		verb = "重新打开待办："
	}
	m.todosChanged(verb + completed.Title)
	resp := map[string]any{
		"completed": m.enrichTodo(*completed, now),
	}
	if generated != nil {
		_, gerr := m.st.GetScheduleTodo(generated.ID)
		resp["next_kept"] = gerr == nil
	}
	if next != nil {
		resp["next"] = m.enrichTodo(*next, now)
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) handleReorderTodos(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	if err := m.st.ReorderScheduleTodos(in.IDs); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("调整待办顺序")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handlePromoteTodo 接收 w（响应流）和 r（待办标识、目标及保留策略），无返回值。转入失败保留原待办。
// 传递稳定标识和分钟估算，响应丢失可由同一来源重试。两侧分属独立事务，不跨模块持锁。
func (m *Module) handlePromoteTodo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	todo, err := m.st.GetScheduleTodo(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	var in struct {
		ProjectID   string `json:"project_id"`
		MilestoneID string `json:"milestone_id"`
		ArchiveTodo bool   `json:"archive_todo"`
		KeepTodo    bool   `json:"keep_todo"`
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		in.ProjectID = todo.ProjectID
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择目标项目"))
		return
	}
	if m.Broker == nil {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "module_disabled", "module": "projects"})
		return
	}

	desc := strings.TrimSpace(todo.Description)
	if len(todo.Subtasks) > 0 {
		var lines []string
		for _, st := range todo.Subtasks {
			mark := " "
			if st.Done {
				mark = "x"
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s", mark, st.Title))
		}
		checklist := strings.Join(lines, "\n")
		if desc != "" {
			desc += "\n\n" + checklist
		} else {
			desc = checklist
		}
	}

	status := "todo"
	if todo.Done {
		status = "done"
	}
	payload, _ := json.Marshal(map[string]any{
		"source_todo":    todo.ID,
		"work":           map[string]any{"timing": map[string]int{"minutes": todo.EstMinutes}},
		"project_id":     in.ProjectID,
		"milestone_id":   in.MilestoneID,
		"title":          todo.Title,
		"description":    desc,
		"status":         status,
		"priority":       todo.Priority,
		"due_at":         todo.DueAt,
		"all_day":        todo.AllDay,
		"remind_minutes": todo.RemindMinutes,
	})
	rawRes, callErr := m.Broker.Call(r.Context(), broker.BuiltinCaller(m.ID()), "projects.create_task.v1", payload)
	if callErr != nil {
		if errors.Is(callErr, module.ErrModuleDisabled) || errors.Is(callErr, broker.ErrCapabilityUnavailable) {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "module_disabled", "module": "projects"})
			return
		}
		writeTodoStoreErr(w, callErr)
		return
	}

	// 旧能力可能忽略来源字段，收到无法核对的回执时保留本地待办，避免删除唯一的关联依据。
	var receipt struct {
		ID      string `json:"id"`
		Project string `json:"project_id"`
		Work    struct {
			Source string `json:"source_todo"`
		} `json:"work"`
	}
	encoded, err := json.Marshal(rawRes)
	if err != nil || json.Unmarshal(encoded, &receipt) != nil || receipt.ID == "" || receipt.Project != in.ProjectID || receipt.Work.Source != todo.ID {
		httpx.WriteErr(w, http.StatusConflict, errors.New("无法核对任务来源，已保留待办，请先查看项目看板"))
		return
	}
	// 消息调用期间可能发生本机或远端编辑。先核对来源版本，避免归档或删除用户刚补充的内容。
	current, err := m.st.GetScheduleTodo(todo.ID)
	if err != nil || !current.UpdatedAt.Equal(todo.UpdatedAt) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("项目已接收任务，原待办有变化，请核对后处理"))
		return
	}
	deletedID := ""
	if in.ArchiveTodo {
		archived := *todo
		archived.Done = true
		archived.Repeat = RepeatNone
		archived.RepeatUntil = nil
		_, err = m.st.UpdateScheduleTodo(todo.ID, archived)
	} else if !in.KeepTodo {
		err = m.st.DeleteScheduleTodo(todo.ID)
		if err == nil {
			deletedID = todo.ID
		}
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("项目任务已保存，原待办处理失败，请核对后重试"))
		return
	}

	m.todosChanged("待办转为项目任务：" + todo.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"task":            rawRes,
		"deleted_todo_id": deletedID,
	})
}

func (m *Module) handleCreateSubtask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	st, err := m.st.CreateTodoSubtask(chi.URLParam(r, "id"), in.Title)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("添加子任务")
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (m *Module) handleUpdateSubtask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title     *string `json:"title"`
		Done      *bool   `json:"done"`
		SortOrder *int    `json:"sort_order"`
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	st, err := m.st.UpdateTodoSubtask(chi.URLParam(r, "id"), chi.URLParam(r, "sid"), in.Title, in.Done, in.SortOrder)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("更新子任务")
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (m *Module) handleDeleteSubtask(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteTodoSubtask(chi.URLParam(r, "id"), chi.URLParam(r, "sid")); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.todosChanged("删除子任务")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
