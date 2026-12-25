package schedule

import "dashbord/modules/schedule/contract"

// todoFromCreateReq applies schedule.create_todo.v1's defaults: all-day, no reminder, no repeat.
func todoFromCreateReq(req contract.CreateTodoReq) ScheduleTodo {
	t := ScheduleTodo{
		ListID:         req.ListID,
		Title:          req.Title,
		Description:    req.Description,
		Done:           req.Done,
		Priority:       req.Priority,
		Tags:           req.Tags,
		DueAt:          req.DueAt,
		AllDay:         true,
		RemindMinutes:  NoReminder,
		Repeat:         RepeatNone,
		RepeatUntil:    req.RepeatUntil,
		RepeatInterval: req.RepeatInterval,
		RepeatDays:     req.RepeatDays,
		NoteID:         req.NoteID,
		ProjectID:      req.ProjectID,
		GoalID:         req.GoalID,
		SortOrder:      req.SortOrder,
	}
	if req.AllDay != nil {
		t.AllDay = *req.AllDay
	}
	if req.RemindMinutes != nil {
		t.RemindMinutes = *req.RemindMinutes
	}
	if req.Repeat != "" {
		t.Repeat = req.Repeat
	}
	for _, st := range req.Subtasks {
		t.Subtasks = append(t.Subtasks, TodoSubtask{Title: st.Title, Done: st.Done})
	}
	return t
}

// contractTodo mirrors a TodoItem field for field (TestContractTodoMatchesTodoItemJSON).
func contractTodo(it TodoItem) contract.Todo {
	t := it.ScheduleTodo
	out := contract.Todo{
		ID: t.ID, ListID: t.ListID, Title: t.Title, Description: t.Description, Done: t.Done, DoneAt: t.DoneAt,
		Priority: t.Priority, Tags: t.Tags, DueAt: t.DueAt, AllDay: t.AllDay, RemindMinutes: t.RemindMinutes,
		Repeat: t.Repeat, RepeatUntil: t.RepeatUntil, RepeatInterval: t.RepeatInterval, RepeatDays: t.RepeatDays,
		NoteID: t.NoteID, ProjectID: t.ProjectID, GoalID: t.GoalID, SortOrder: t.SortOrder,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, ProjectName: it.ProjectName, Overdue: it.Overdue,
	}
	if t.Subtasks != nil {
		out.Subtasks = make([]contract.Subtask, len(t.Subtasks))
		for i, s := range t.Subtasks {
			out.Subtasks[i] = contract.Subtask{ID: s.ID, TodoID: s.TodoID, Title: s.Title, Done: s.Done, SortOrder: s.SortOrder, CreatedAt: s.CreatedAt}
		}
	}
	return out
}
