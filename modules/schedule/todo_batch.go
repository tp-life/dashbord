package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

func (m *Module) handleBatchTodos(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string                       `json:"action"`
		IDs    []string                     `json:"ids"`
		Items  []map[string]json.RawMessage `json:"items"`
	}
	if !decodeTodoJSON(w, r, &in) {
		return
	}
	if n := len(in.IDs) + len(in.Items); n == 0 || n > MaxTodoBatch {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("一次可处理 1 到 %d 条待办", MaxTodoBatch))
		return
	}
	resp := map[string]any{}
	var count int
	var err error
	switch in.Action {
	case "complete":
		var done []string
		var next int
		if done, next, err = m.st.CompleteScheduleTodos(in.IDs, m.now(), m.Loc); err == nil {
			count = len(done)
			resp["ids"], resp["next"] = done, next
		}
	case "reopen":
		for _, id := range in.IDs {
			if _, _, terr := m.st.ToggleScheduleTodo(id, false, m.now(), m.Loc); terr == nil {
				count++
			} else if !errors.Is(terr, ErrNotFound) {
				err = terr
			}
		}
	case "delete":
		count, err = m.st.DeleteScheduleTodos(in.IDs)
	case "set":
		patches := make([]TodoPatch, 0, len(in.Items))
		for _, it := range in.Items {
			p, perr := todoPatch(it)
			if perr != nil {
				httpx.WriteErr(w, http.StatusBadRequest, perr)
				return
			}
			patches = append(patches, p)
		}
		count, err = m.st.PatchScheduleTodos(patches, m.Loc)
	default:
		err = errors.New("不支持的批量操作")
	}
	if count > 0 {
		m.todosChanged(fmt.Sprintf("批量修改 %d 条待办", count))
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	resp["count"] = count
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func todoPatch(it map[string]json.RawMessage) (TodoPatch, error) {
	var p TodoPatch
	_, p.SetDue = it["due_at"]
	for k, dst := range map[string]any{
		"id": &p.ID, "due_at": &p.DueAt, "all_day": &p.AllDay, "remind_minutes": &p.RemindMinutes,
		"priority": &p.Priority, "list_id": &p.ListID, "repeat_days": &p.RepeatDays,
	} {
		if raw, ok := it[k]; ok {
			if err := json.Unmarshal(raw, dst); err != nil {
				return p, fmt.Errorf("字段 %s 无效: %w", k, err)
			}
		}
	}
	return p, nil
}

const maxSearchResults = 30

func matchTerms(terms []string, fields ...string) bool {
	text := strings.ToLower(strings.Join(fields, "\n"))
	for _, t := range terms {
		if !strings.Contains(text, t) {
			return false
		}
	}
	return true
}

func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	evs, todos := []Occurrence{}, []TodoItem{}
	terms := strings.Fields(strings.ToLower(r.URL.Query().Get("q")))
	if len(terms) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"events": evs, "todos": todos})
		return
	}
	now := m.now()
	names := m.projectNameMap()
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for i := range list {
		e := &list[i]
		if !matchTerms(terms, e.Title, e.Location, e.Description) {
			continue
		}
		o := m.nearest(e, now)
		o.ProjectName = names[e.ProjectID]
		evs = append(evs, o)
	}
	today := m.startOfDay(now)
	sort.SliceStable(evs, func(i, j int) bool { return nearer(evs[i].Start, evs[j].Start, today) })

	all, err := m.st.ListScheduleTodos(TodoFilter{View: "all", IncludeDone: true, Now: now, Loc: m.Loc})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, t := range all {
		if matchTerms(terms, append([]string{t.Title, t.Description}, t.Tags...)...) {
			todos = append(todos, TodoItem{ScheduleTodo: t, ProjectName: names[t.ProjectID], Overdue: IsTodoOverdue(&t, now, m.Loc)})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"events": evs[:min(len(evs), maxSearchResults)],
		"todos":  todos[:min(len(todos), maxSearchResults)],
	})
}

func (m *Module) nearest(e *ScheduleEvent, now time.Time) Occurrence {
	today := m.startOfDay(now)
	if e.Repeat == RepeatNone {
		return m.occurrence(e, e.StartAt)
	}
	for _, span := range []int{1, 8} {
		if s := Overlapping(e, today, today.AddDate(span, 0, 0), m.Loc); len(s) > 0 {
			return m.occurrence(e, s[0])
		}
	}
	if s := Starts(e, today.AddDate(-5, 0, 0), today, m.Loc); len(s) > 0 {
		return m.occurrence(e, s[len(s)-1])
	}
	return m.occurrence(e, e.StartAt)
}

func nearer(a, b, today time.Time) bool {
	pa, pb := a.Before(today), b.Before(today)
	if pa != pb {
		return pb
	}
	if pa {
		return a.After(b)
	}
	return a.Before(b)
}
