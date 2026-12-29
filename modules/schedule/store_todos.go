package schedule

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/schedule/domain"
)

// Todo priority levels (matches project task priorities).
const (
	TodoPriorityNone   = 0
	TodoPriorityLow    = 1
	TodoPriorityMedium = 2
	TodoPriorityHigh   = 3
)

// MaxTodoBatch bounds one batch request.
const MaxTodoBatch = 500

// TodoList groups personal todos (NULL list_id = 收集箱 / Inbox).
type TodoList struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	Icon      string    `json:"icon"`
	SortOrder int       `json:"sort_order"`
	TodoCount int       `json:"todo_count,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TodoSubtask is a first-level checklist item belonging to a ScheduleTodo (Q9: 独立排程、估时与截止，无孙级).
type TodoSubtask struct {
	ID          string     `json:"id"`
	TodoID      string     `json:"todo_id"`
	Title       string     `json:"title"`
	Done        bool       `json:"done"`
	Status      string     `json:"status,omitempty"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	PlannedDate string     `json:"planned_date,omitempty"`
	EstMinutes  int        `json:"est_minutes,omitempty"`
	SortOrder   int        `json:"sort_order"`
	CreatedAt   time.Time  `json:"created_at"`
}

// ScheduleTodo is an independent GTD todo item with four orthogonal dimensions (ownership, status,
// plan, commitment), subtasks, tags, 3 recurrence modes, multi-reminders, and 30-day recycle bin.
type ScheduleTodo struct {
	ID               string         `json:"id"`
	ListID           string         `json:"list_id"` // "" = Inbox (NULL in DB)
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Done             bool           `json:"done"`
	DoneAt           *time.Time     `json:"done_at,omitempty"`
	Status           string         `json:"status,omitempty"`         // todo | in_progress | waiting | done | abandoned
	PlannedDate      string         `json:"planned_date,omitempty"`   // YYYY-MM-DD（独立于截止时间）
	EstMinutes       int            `json:"est_minutes,omitempty"`    // 0 表示未知
	WaitingUntil     *time.Time     `json:"waiting_until,omitempty"`  // 等待跟进日（独立于截止时间）
	AbandonReason    string         `json:"abandon_reason,omitempty"` // 已放弃原因
	Priority         int            `json:"priority"`                 // 0 none | 1 low | 2 medium | 3 high
	Tags             []string       `json:"tags"`
	DueAt            *time.Time     `json:"due_at,omitempty"`
	AllDay           bool           `json:"all_day"`
	RemindMinutes    int            `json:"remind_minutes"`
	Reminders        []ReminderRule `json:"reminders,omitempty"`
	RemindedAt       *time.Time     `json:"-"`
	Repeat           string         `json:"repeat"` // none|daily|weekdays|workdays|weekly|monthly|yearly
	RepeatUntil      *time.Time     `json:"repeat_until,omitempty"`
	RepeatInterval   int            `json:"repeat_interval"`
	RepeatDays       []int          `json:"repeat_days"`
	RepeatMode       string         `json:"repeat_mode,omitempty"`        // fixed | after_completion | independent
	InvalidDayPolicy string         `json:"invalid_day_policy,omitempty"` // clamp | skip | rollover
	RepeatPaused     bool           `json:"repeat_paused,omitempty"`
	RepeatSeriesID   string         `json:"repeat_series_id,omitempty"`
	RepeatDay        int            `json:"-"`
	RepeatFrom       string         `json:"-"`
	NoteID           string         `json:"note_id"`
	ProjectID        string         `json:"project_id"`
	GoalID           string         `json:"goal_id"`
	Targets          []PlanTarget   `json:"targets,omitempty"`
	DeletedAt        *time.Time     `json:"deleted_at,omitempty"`
	DeleteBatchID    string         `json:"delete_batch_id,omitempty"`
	SortOrder        int            `json:"sort_order"`
	Subtasks         []TodoSubtask  `json:"subtasks"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// EffectiveStatus 返回规范化的待办执行状态（兼容旧数据 done 字段）。
func (t *ScheduleTodo) EffectiveStatus() string {
	if t.Status != "" && validTodoStatus[t.Status] {
		return t.Status
	}
	if t.Done {
		return TodoStatusDone
	}
	return TodoStatusTodo
}

// TodoFilter narrows ListScheduleTodos; zero values mean unfiltered.
type TodoFilter struct {
	View        string // inbox | today | upcoming | all | done
	ListID      string
	ProjectID   string
	GoalID      string
	Tag         string
	Priority    *int
	Q           string
	IncludeDone bool
	Now         time.Time
	Loc         *time.Location
}

// TodoCounts summarizes smart-view counters for sidebar badges (Q8: 拆分今日计划/今日到期/逾期/等待/已放弃).
type TodoCounts struct {
	Inbox        int `json:"inbox"`
	Today        int `json:"today"`
	TodayPlanned int `json:"today_planned,omitempty"`
	TodayDue     int `json:"today_due,omitempty"`
	Overdue      int `json:"overdue"`
	Waiting      int `json:"waiting,omitempty"`
	Abandoned    int `json:"abandoned,omitempty"`
	Upcoming     int `json:"upcoming"`
	All          int `json:"all"`
	Done         int `json:"done"`
}

// TodoPatch changes selected fields of one todo in a batch; nil keeps a field.
type TodoPatch struct {
	ID            string
	SetDue        bool
	DueAt         *time.Time
	AllDay        *bool
	RemindMinutes *int
	Priority      *int
	ListID        *string
	RepeatDays    *[]int
}

// ---------------------------------------------------------------- Todo Lists (`schedule_todo_lists`)

const todoListCols = `id, name, color, icon, sort_order, created_at, updated_at`

func scanTodoList(r rowScanner) (TodoList, error) {
	var l TodoList
	err := r.Scan(&l.ID, &l.Name, &l.Color, &l.Icon, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

func (s *scheduleStore) ListTodoLists() ([]TodoList, error) {
	rows, err := s.db().Query(`
SELECT l.id, l.name, l.color, l.icon, l.sort_order, l.created_at, l.updated_at,
       COALESCE(c.cnt, 0)
FROM schedule_todo_lists l
LEFT JOIN (
	SELECT list_id, COUNT(*) AS cnt FROM schedule_todos WHERE done = 0 AND list_id IS NOT NULL GROUP BY list_id
) c ON c.list_id = l.id
ORDER BY l.sort_order, l.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TodoList{}
	for rows.Next() {
		var l TodoList
		if err := rows.Scan(&l.ID, &l.Name, &l.Color, &l.Icon, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt, &l.TodoCount); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *scheduleStore) GetTodoList(id string) (*TodoList, error) {
	l, err := scanTodoList(s.db().QueryRow(`SELECT `+todoListCols+` FROM schedule_todo_lists WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func validateTodoList(l *TodoList) error {
	l.Name = strings.TrimSpace(l.Name)
	if l.Name == "" {
		return errors.New("请填写清单名称")
	}
	if len([]rune(l.Name)) > 60 {
		return errors.New("清单名称不能超过 60 个字符")
	}
	l.Color = strings.TrimSpace(l.Color)
	l.Icon = strings.TrimSpace(l.Icon)
	return nil
}

func (s *scheduleStore) CreateTodoList(l TodoList) (*TodoList, error) {
	if err := validateTodoList(&l); err != nil {
		return nil, err
	}
	l.ID = uuid.NewString()
	now := time.Now().UTC()
	if l.SortOrder == 0 {
		_ = s.db().QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todo_lists`).Scan(&l.SortOrder)
	}
	l.CreatedAt, l.UpdatedAt = now, now
	_, err := s.db().Exec(`INSERT INTO schedule_todo_lists (`+todoListCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.Name, l.Color, l.Icon, l.SortOrder, l.CreatedAt, l.UpdatedAt)
	if err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "todo_list", l.ID, false)
	return &l, nil
}

func (s *scheduleStore) UpdateTodoList(id string, l TodoList) (*TodoList, error) {
	old, err := s.GetTodoList(id)
	if err != nil {
		return nil, err
	}
	if err := validateTodoList(&l); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	sortOrder := old.SortOrder
	if l.SortOrder != 0 {
		sortOrder = l.SortOrder
	}
	l.ID, l.SortOrder, l.CreatedAt, l.UpdatedAt = id, sortOrder, old.CreatedAt, now
	_, err = s.db().Exec(`UPDATE schedule_todo_lists SET name=?, color=?, icon=?, sort_order=?, updated_at=? WHERE id=?`,
		l.Name, l.Color, l.Icon, l.SortOrder, l.UpdatedAt, id)
	if err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "todo_list", id, false)
	return &l, nil
}

func (s *scheduleStore) DeleteTodoList(id string) error {
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`SELECT id FROM schedule_todos WHERE list_id=?`, id)
	if err != nil {
		return err
	}
	var affected []string
	for rows.Next() {
		var tid string
		if err := rows.Scan(&tid); err != nil {
			rows.Close()
			return err
		}
		affected = append(affected, tid)
	}
	rows.Close()

	now := time.Now().UTC()
	if len(affected) > 0 {
		if _, err := tx.Exec(`UPDATE schedule_todos SET list_id=NULL, updated_at=? WHERE list_id=?`, now, id); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM schedule_todo_lists WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.recordSync(SyncModSchedule, "todo_list", id, true)
	for _, tid := range affected {
		s.recordSync(SyncModSchedule, "todo", tid, false)
	}
	return nil
}

// ---------------------------------------------------------------- Todos (`schedule_todos`)

const todoCols = `id, COALESCE(list_id, ''), title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, reminded_at, repeat, repeat_until, COALESCE(note_id, ''), COALESCE(project_id, ''), COALESCE(goal_id, ''), sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days, targets_json, status, planned_date, est_minutes, waiting_until, abandon_reason, repeat_mode, invalid_day_policy, repeat_paused, repeat_series_id, reminders_json, deleted_at, delete_batch_id`

func scanTodo(r rowScanner) (ScheduleTodo, error) {
	var t ScheduleTodo
	var doneAt, dueAt, remindedAt, repeatUntil, waitingUntil, deletedAt sql.NullTime
	var tagsJSON, days, targetsJSON, remindersJSON string
	err := r.Scan(
		&t.ID, &t.ListID, &t.Title, &t.Description, &t.Done, &doneAt, &t.Priority,
		&tagsJSON, &dueAt, &t.AllDay, &t.RemindMinutes, &remindedAt, &t.Repeat, &repeatUntil,
		&t.NoteID, &t.ProjectID, &t.GoalID, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt, &t.RepeatDay, &t.RepeatFrom,
		&t.RepeatInterval, &days, &targetsJSON,
		&t.Status, &t.PlannedDate, &t.EstMinutes, &waitingUntil, &t.AbandonReason,
		&t.RepeatMode, &t.InvalidDayPolicy, &t.RepeatPaused, &t.RepeatSeriesID, &remindersJSON, &deletedAt, &t.DeleteBatchID,
	)
	if err != nil {
		return t, err
	}
	t.DoneAt = sqlNullTime(doneAt)
	t.DueAt = sqlNullTime(dueAt)
	t.RemindedAt = sqlNullTime(remindedAt)
	t.RepeatUntil = sqlNullTime(repeatUntil)
	t.WaitingUntil = sqlNullTime(waitingUntil)
	t.DeletedAt = sqlNullTime(deletedAt)
	t.Tags = parseTagsJSON(tagsJSON)
	t.Targets = parseTargetsJSON(targetsJSON)
	t.Reminders = unmarshalRemindersJSON(remindersJSON)
	t.RepeatDays = parseRepeatDays(days)
	if t.Status == "" {
		if t.Done {
			t.Status = TodoStatusDone
		} else {
			t.Status = TodoStatusTodo
		}
	}
	if t.RepeatMode == "" {
		t.RepeatMode = "fixed"
	}
	if t.InvalidDayPolicy == "" {
		t.InvalidDayPolicy = "clamp"
	}
	t.Subtasks = []TodoSubtask{}
	return t, nil
}

func parseTargetsJSON(raw string) []PlanTarget {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []PlanTarget
	_ = json.Unmarshal([]byte(raw), &out)
	return normalizePlanTargets(out)
}

func marshalTargets(targets []PlanTarget) string {
	norm := normalizePlanTargets(targets)
	if len(norm) == 0 {
		return "[]"
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func parseTagsJSON(raw string) []string {
	var tags []string
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &tags)
	}
	if tags == nil {
		return []string{}
	}
	return tags
}

func normalizeTags(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		if len([]rune(tag)) > 40 {
			tag = string([]rune(tag)[:40])
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func marshalTags(tags []string) string {
	b, err := json.Marshal(normalizeTags(tags))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (s *scheduleStore) attachTodoSubtasks(todos []ScheduleTodo) error {
	if len(todos) == 0 {
		return nil
	}
	idx := make(map[string]int, len(todos))
	ids := make([]any, 0, len(todos))
	for i := range todos {
		todos[i].Subtasks = []TodoSubtask{}
		idx[todos[i].ID] = i
		ids = append(ids, todos[i].ID)
	}
	rows, err := s.db().Query(
		`SELECT id, todo_id, title, done, status, due_at, planned_date, est_minutes, sort_order, created_at FROM schedule_todo_subtasks WHERE todo_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY sort_order, created_at`,
		ids...,
	)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var st TodoSubtask
		var stDue sql.NullTime
		if err := rows.Scan(&st.ID, &st.TodoID, &st.Title, &st.Done, &st.Status, &stDue, &st.PlannedDate, &st.EstMinutes, &st.SortOrder, &st.CreatedAt); err != nil {
			return err
		}
		st.DueAt = sqlNullTime(stDue)
		if st.Status == "" {
			if st.Done {
				st.Status = TodoStatusDone
			} else {
				st.Status = TodoStatusTodo
			}
		}
		if i, ok := idx[st.TodoID]; ok {
			todos[i].Subtasks = append(todos[i].Subtasks, st)
		}
	}
	return rows.Err()
}

// IsTodoOverdue reports whether an undone, non-abandoned, non-deleted todo is past its due time.
func IsTodoOverdue(t *ScheduleTodo, now time.Time, loc *time.Location) bool {
	if t.Done || t.EffectiveStatus() == TodoStatusAbandoned || t.DeletedAt != nil || t.DueAt == nil {
		return false
	}
	if loc == nil {
		loc = time.Local
	}
	due := t.DueAt.In(loc)
	if t.AllDay {
		y, m, d := due.Date()
		endOfDueDay := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
		return !endOfDueDay.After(now.In(loc))
	}
	return !due.After(now)
}

func todoStartOfDay(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	t = t.In(loc)
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func (s *scheduleStore) ListDatedScheduleTodos() ([]ScheduleTodo, error) {
	rows, err := s.db().Query(`SELECT ` + todoCols + ` FROM schedule_todos WHERE deleted_at IS NULL AND due_at IS NOT NULL ORDER BY due_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduleTodo{}
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *scheduleStore) TodoSmartCounts(now time.Time, loc *time.Location) (TodoCounts, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if loc == nil {
		loc = time.Local
	}
	today := todoStartOfDay(now, loc)
	todayKey := today.Format("2006-01-02")
	tomorrow := today.AddDate(0, 0, 1)
	next7 := today.AddDate(0, 0, 7)

	rows, err := s.db().Query(`SELECT list_id, done, status, planned_date, due_at, all_day FROM schedule_todos WHERE deleted_at IS NULL`)
	if err != nil {
		return TodoCounts{}, err
	}
	defer rows.Close()
	var c TodoCounts
	for rows.Next() {
		var listID sql.NullString
		var done, allDay bool
		var status, plannedDate string
		var due sql.NullTime
		if err := rows.Scan(&listID, &done, &status, &plannedDate, &due, &allDay); err != nil {
			return TodoCounts{}, err
		}
		if status == "" {
			if done {
				status = TodoStatusDone
			} else {
				status = TodoStatusTodo
			}
		}
		if status == TodoStatusDone || done {
			c.Done++
			continue
		}
		if status == TodoStatusAbandoned {
			c.Abandoned++
			continue
		}
		c.All++
		if status == TodoStatusWaiting {
			c.Waiting++
		}
		if !listID.Valid || listID.String == "" {
			c.Inbox++
		}
		isPlannedToday := plannedDate == todayKey
		isDueToday := false
		isOverdue := false
		if due.Valid {
			t := ScheduleTodo{Done: false, Status: status, DueAt: &due.Time, AllDay: allDay}
			isOverdue = IsTodoOverdue(&t, now, loc)
			if isOverdue {
				c.Overdue++
			}
			d := due.Time.In(loc)
			if !isOverdue && d.Before(tomorrow) {
				isDueToday = true
			}
			if d.Before(next7) {
				c.Upcoming++
			}
		}
		if isPlannedToday {
			c.TodayPlanned++
		}
		if isDueToday {
			c.TodayDue++
		}
		if isPlannedToday || isDueToday || isOverdue {
			c.Today++
		}
	}
	return c, rows.Err()
}

func (s *scheduleStore) ListScheduleTodos(f TodoFilter) ([]ScheduleTodo, error) {
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	loc := f.Loc
	if loc == nil {
		loc = time.Local
	}
	today := todoStartOfDay(now, loc)
	todayKey := today.Format("2006-01-02")
	tomorrow := today.AddDate(0, 0, 1)
	next7 := today.AddDate(0, 0, 7)

	q := `SELECT ` + todoCols + ` FROM schedule_todos WHERE deleted_at IS NULL`
	args := []any{}

	switch f.View {
	case "done":
		q += ` AND (done = 1 OR status = 'done')`
	case "abandoned":
		q += ` AND status = 'abandoned'`
	case "waiting":
		q += ` AND done = 0 AND status = 'waiting'`
	case "inbox":
		q += ` AND done = 0 AND status != 'abandoned' AND (list_id IS NULL OR list_id = '')`
	case "today":
		q += ` AND done = 0 AND status != 'abandoned' AND (planned_date = ? OR (due_at IS NOT NULL AND due_at < ?))`
		args = append(args, todayKey, tomorrow.UTC())
	case "upcoming":
		q += ` AND done = 0 AND status != 'abandoned' AND ((planned_date >= ? AND planned_date < ?) OR (due_at IS NOT NULL AND due_at < ?))`
		args = append(args, todayKey, next7.Format("2006-01-02"), next7.UTC())
	case "overdue":
		q += ` AND done = 0 AND status != 'abandoned' AND due_at IS NOT NULL`
	case "all":
		if !f.IncludeDone {
			q += ` AND done = 0 AND status != 'abandoned'`
		}
	default:
		if !f.IncludeDone {
			q += ` AND done = 0 AND status != 'abandoned'`
		}
	}

	if f.ListID != "" {
		q += ` AND list_id = ?`
		args = append(args, f.ListID)
	}
	if f.ProjectID != "" {
		q += ` AND project_id = ?`
		args = append(args, f.ProjectID)
	}
	if f.GoalID != "" {
		q += ` AND goal_id = ?`
		args = append(args, f.GoalID)
	}
	if f.Priority != nil {
		q += ` AND priority = ?`
		args = append(args, *f.Priority)
	}

	orderBy := ` ORDER BY done ASC, sort_order ASC, due_at IS NULL ASC, due_at ASC, priority DESC, created_at DESC`
	if f.View == "done" {
		orderBy = ` ORDER BY done_at DESC, updated_at DESC`
	}

	rows, err := s.db().Query(q+orderBy, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	qLower := strings.ToLower(strings.TrimSpace(f.Q))
	tagFilter := strings.TrimSpace(f.Tag)

	out := []ScheduleTodo{}
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		if f.View == "overdue" && !IsTodoOverdue(&t, now, loc) {
			continue
		}
		if tagFilter != "" {
			found := false
			for _, tg := range t.Tags {
				if tg == tagFilter {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if qLower != "" {
			match := strings.Contains(strings.ToLower(t.Title), qLower) ||
				strings.Contains(strings.ToLower(t.Description), qLower)
			if !match {
				for _, tg := range t.Tags {
					if strings.Contains(strings.ToLower(tg), qLower) {
						match = true
						break
					}
				}
			}
			if !match {
				continue
			}
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachTodoSubtasks(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *scheduleStore) GetScheduleTodo(id string) (*ScheduleTodo, error) {
	t, err := scanTodo(s.db().QueryRow(`SELECT `+todoCols+` FROM schedule_todos WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	list := []ScheduleTodo{t}
	if err := s.attachTodoSubtasks(list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

func (s *scheduleStore) validateTodo(t *ScheduleTodo, old *ScheduleTodo) error {
	t.Title = strings.TrimSpace(t.Title)
	if t.Title == "" {
		return errors.New("请填写待办标题")
	}
	if len([]rune(t.Title)) > 300 {
		return errors.New("标题不能超过 300 个字符")
	}
	if len([]rune(t.Description)) > 20000 {
		return errors.New("备注过长")
	}
	if t.Priority < TodoPriorityNone || t.Priority > TodoPriorityHigh {
		t.Priority = TodoPriorityNone
	}
	t.Tags = normalizeTags(t.Tags)
	if t.Repeat == "" {
		t.Repeat = RepeatNone
	}
	if !validRepeat[t.Repeat] {
		return fmt.Errorf("不支持的重复规则: %s", t.Repeat)
	}
	if t.Repeat == RepeatNone {
		t.RepeatUntil = nil
	}
	if err := normalizeRepeat(t.Repeat, &t.RepeatInterval, &t.RepeatDays); err != nil {
		return err
	}
	if t.DueAt == nil {
		t.RemindMinutes = NoReminder
		t.AllDay = true
	} else {
		u := t.DueAt.UTC()
		t.DueAt = &u
		if t.RemindMinutes < NoReminder || t.RemindMinutes > 60*24*30 {
			return errors.New("提醒时间应在 30 天以内")
		}
	}
	if t.RepeatUntil != nil {
		u := t.RepeatUntil.UTC()
		t.RepeatUntil = &u
	}
	if t.ListID != "" && (old == nil || t.ListID != old.ListID) {
		if _, err := s.GetTodoList(t.ListID); err != nil {
			return errors.New("所属清单不存在")
		}
	}
	if t.NoteID != "" && (old == nil || t.NoteID != old.NoteID) && s.checkNote != nil {
		if err := s.checkNote(t.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	if t.ProjectID != "" && (old == nil || t.ProjectID != old.ProjectID) && s.checkProj != nil {
		if err := s.checkProj(t.ProjectID); err != nil {
			return errors.New("关联的项目不存在")
		}
	}
	if t.GoalID != "" && (old == nil || t.GoalID != old.GoalID) {
		if _, err := s.GetGoal(t.GoalID); err != nil {
			return errors.New("关联的目标不存在")
		}
	}
	return nil
}

func (s *scheduleStore) CreateScheduleTodo(t ScheduleTodo) (*ScheduleTodo, error) {
	if err := s.validateTodo(&t, nil); err != nil {
		return nil, err
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if t.SortOrder == 0 {
		if t.ListID == "" {
			_ = tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todos WHERE list_id IS NULL`).Scan(&t.SortOrder)
		} else {
			_ = tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todos WHERE list_id=?`, t.ListID).Scan(&t.SortOrder)
		}
	}
	if strings.TrimSpace(t.ID) == "" {
		t.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	var doneAt *time.Time
	if t.Done {
		doneAt = &now
	}
	if t.Status == "" {
		if t.Done {
			t.Status = TodoStatusDone
		} else {
			t.Status = TodoStatusTodo
		}
	}
	if t.Status == TodoStatusDone {
		t.Done = true
	}
	if t.RepeatMode == "" {
		t.RepeatMode = "fixed"
	}
	if t.InvalidDayPolicy == "" {
		t.InvalidDayPolicy = "clamp"
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_interval, repeat_days, targets_json, status, planned_date, est_minutes, waiting_until, abandon_reason, repeat_mode, invalid_day_policy, repeat_paused, repeat_series_id, reminders_json, deleted_at, delete_batch_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(doneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.Repeat, timeArg(t.RepeatUntil),
		nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, t.SortOrder, t.CreatedAt, now, t.RepeatInterval, formatRepeatDays(t.RepeatDays), marshalTargets(t.Targets),
		t.Status, t.PlannedDate, t.EstMinutes, timeArg(t.WaitingUntil), t.AbandonReason, t.RepeatMode, t.InvalidDayPolicy, t.RepeatPaused, t.RepeatSeriesID, marshalRemindersJSON(t.Reminders), timeArg(t.DeletedAt), t.DeleteBatchID)
	if err != nil {
		return nil, err
	}
	inserted, _ := res.RowsAffected()
	if inserted > 0 {
		for i, st := range t.Subtasks {
			title := strings.TrimSpace(st.Title)
			if title == "" {
				continue
			}
			if len([]rune(title)) > 300 {
				title = string([]rune(title)[:300])
			}
			subID := strings.TrimSpace(st.ID)
			if subID == "" {
				subID = uuid.NewString()
			}
			stStatus := st.Status
			if stStatus == "" {
				if st.Done {
					stStatus = TodoStatusDone
				} else {
					stStatus = TodoStatusTodo
				}
			}
			_, err = tx.Exec(`INSERT OR IGNORE INTO schedule_todo_subtasks (id, todo_id, title, done, status, due_at, planned_date, est_minutes, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				subID, t.ID, title, st.Done, stStatus, timeArg(st.DueAt), st.PlannedDate, st.EstMinutes, i+1, now)
			if err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if inserted > 0 {
		s.recordSync(SyncModSchedule, "todo", t.ID, false)
	}
	return s.GetScheduleTodo(t.ID)
}

func (s *scheduleStore) UpdateScheduleTodo(id string, t ScheduleTodo) (*ScheduleTodo, error) {
	old, err := s.GetScheduleTodo(id)
	if err != nil {
		return nil, err
	}
	if err := s.validateTodo(&t, old); err != nil {
		return nil, err
	}
	repeatDay := old.RepeatDay
	if !sameTime(old.DueAt, t.DueAt) || old.Repeat != t.Repeat {
		repeatDay = 0
	}
	if err := updateTodoRow(s.db(), old, &t, repeatDay, time.Now().UTC()); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "todo", id, false)
	return s.GetScheduleTodo(id)
}

func updateTodoRow(db rowExecer, old, t *ScheduleTodo, repeatDay int, now time.Time) error {
	reminded := old.RemindedAt
	if !sameTime(old.DueAt, t.DueAt) || old.RemindMinutes != t.RemindMinutes {
		reminded = nil
	}
	doneAt := old.DoneAt
	if t.Done && !old.Done {
		doneAt = &now
	} else if !t.Done {
		doneAt = nil
	}
	sortOrder := old.SortOrder
	if t.SortOrder != 0 {
		sortOrder = t.SortOrder
	}
	status := t.Status
	if status == "" {
		if t.Done {
			status = TodoStatusDone
		} else if old.Status != "" && old.Status != TodoStatusDone {
			status = old.Status
		} else {
			status = TodoStatusTodo
		}
	}
	if status == TodoStatusDone {
		t.Done = true
	} else if t.Done {
		status = TodoStatusDone
	}
	repeatMode := t.RepeatMode
	if repeatMode == "" {
		repeatMode = old.RepeatMode
		if repeatMode == "" {
			repeatMode = "fixed"
		}
	}
	invPolicy := t.InvalidDayPolicy
	if invPolicy == "" {
		invPolicy = old.InvalidDayPolicy
		if invPolicy == "" {
			invPolicy = "clamp"
		}
	}
	_, err := db.Exec(`UPDATE schedule_todos SET list_id=?, title=?, description=?, done=?, done_at=?, priority=?, tags_json=?, due_at=?, all_day=?, remind_minutes=?, reminded_at=?, repeat=?, repeat_until=?, note_id=?, project_id=?, goal_id=?, sort_order=?, repeat_day=?, repeat_interval=?, repeat_days=?, targets_json=?, status=?, planned_date=?, est_minutes=?, waiting_until=?, abandon_reason=?, repeat_mode=?, invalid_day_policy=?, repeat_paused=?, repeat_series_id=?, reminders_json=?, updated_at=? WHERE id=?`,
		nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(doneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, timeArg(reminded),
		t.Repeat, timeArg(t.RepeatUntil), nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, sortOrder, repeatDay, t.RepeatInterval, formatRepeatDays(t.RepeatDays), marshalTargets(t.Targets),
		status, t.PlannedDate, t.EstMinutes, timeArg(t.WaitingUntil), t.AbandonReason, repeatMode, invPolicy, t.RepeatPaused, t.RepeatSeriesID, marshalRemindersJSON(t.Reminders), now, old.ID)
	return err
}

// NextRepeatDue calculates the next due date for a repeating todo from base, preserving wall-clock time.
func NextRepeatDue(base time.Time, allDay bool, rule RepeatRule, now time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.Local
	}
	s0 := base.In(loc)
	nowLoc := now.In(loc)
	today := todoStartOfDay(nowLoc, loc)

	repeat, every, anchorDay := rule.Repeat, rule.Step(), rule.AnchorDay
	byDay := repeat == RepeatWeekly && len(rule.Days) > 0
	if anchorDay <= 0 || anchorDay > 31 {
		anchorDay = s0.Day()
	}
	daysInMonth := func(y int, m time.Month) int {
		return time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
	}

	step := func(n int) (time.Time, bool) {
		switch repeat {
		case RepeatDaily:
			return s0.AddDate(0, 0, n*every), true
		case RepeatWeekdays:
			t := s0.AddDate(0, 0, n)
			if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
				return t, false
			}
			return t, true
		case RepeatWorkdays:
			t := s0.AddDate(0, 0, n)
			return t, IsWorkday(t)
		case RepeatWeekly:
			if byDay {
				return rule.WeekdayStep(s0, n)
			}
			return s0.AddDate(0, 0, 7*n*every), true
		case RepeatMonthly:
			totalMonths := (s0.Year()*12 + int(s0.Month()) - 1) + n*every
			y := totalMonths / 12
			m := time.Month(totalMonths%12 + 1)
			day := anchorDay
			if maxD := daysInMonth(y, m); day > maxD {
				day = maxD
			}
			return time.Date(y, m, day, s0.Hour(), s0.Minute(), s0.Second(), 0, loc), true
		case RepeatYearly:
			y := s0.Year() + n*every
			m := s0.Month()
			day := anchorDay
			if maxD := daysInMonth(y, m); day > maxD {
				day = maxD
			}
			return time.Date(y, m, day, s0.Hour(), s0.Minute(), s0.Second(), 0, loc), true
		default:
			return time.Time{}, false
		}
	}

	// A2 固定周期收敛规则：固定周期严格按原期锚点（s0）推进到紧邻的下一有效周期，
	// 不以本机当前完成时刻（now）跨期跳过，确保离线双端跨周完成同一实例时派生完全相同的后继 ID。
	_ = nowLoc
	_ = today
	for n := 1; n <= 20000; n++ {
		cand, ok := step(n)
		if !ok {
			if repeat == RepeatWeekdays || repeat == RepeatWorkdays || byDay {
				continue
			}
			return time.Time{}, false
		}
		if !cand.After(s0) {
			continue
		}
		return cand, true
	}
	return time.Time{}, false
}

func (s *scheduleStore) ToggleScheduleTodo(id string, done bool, now time.Time, loc *time.Location) (*ScheduleTodo, *ScheduleTodo, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if loc == nil {
		loc = time.Local
	}
	old, err := s.GetScheduleTodo(id)
	if err != nil {
		return nil, nil, err
	}
	nowUTC := now.UTC()

	if !done && old.Done {
		if reopened, ok, err := s.undoRepeatCompletion(old, nowUTC, loc); err != nil || ok {
			return reopened, nil, err
		}
	}

	if !done || old.Done || old.Repeat == "" || old.Repeat == RepeatNone || old.RepeatPaused {
		var doneAt *time.Time
		newStatus := TodoStatusTodo
		if done {
			doneAt = &nowUTC
			newStatus = TodoStatusDone
		}
		if _, err := s.db().Exec(`UPDATE schedule_todos SET done=?, status=?, done_at=?, updated_at=? WHERE id=?`,
			done, newStatus, timeArg(doneAt), nowUTC, id); err != nil {
			return nil, nil, err
		}
		s.recordSync(SyncModSchedule, "todo", id, false)
		if done && !old.Done {
			// Q12: 提前完成释放未来执行时间块，保留过去块作为计划历史。
			_, _ = s.ReleaseFutureBlocksForTodo(id, now)
		}
		updated, err := s.GetScheduleTodo(id)
		return updated, nil, err
	}

	tx, err := s.db().Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	nextID, ok, err := completeTodoTx(tx, old, now, loc)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		_ = tx.Rollback()
		cur, err := s.GetScheduleTodo(id)
		return cur, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}

	s.recordSync(SyncModSchedule, "todo", id, false)
	_, _ = s.ReleaseFutureBlocksForTodo(id, now)
	completed, err := s.GetScheduleTodo(id)
	if err != nil {
		return nil, nil, err
	}
	var nextTodo *ScheduleTodo
	if nextID != "" {
		s.recordSync(SyncModSchedule, "todo", nextID, false)
		nextTodo, err = s.GetScheduleTodo(nextID)
		if err != nil {
			return completed, nil, err
		}
	}
	return completed, nextTodo, nil
}

func completeTodoTx(tx *sql.Tx, old *ScheduleTodo, now time.Time, loc *time.Location) (nextID string, ok bool, err error) {
	id, nowUTC := old.ID, now.UTC()
	base := todoStartOfDay(now, loc)
	if old.DueAt != nil {
		base = old.DueAt.In(loc)
	} else if !old.AllDay {
		base = now.In(loc)
	}

	var nextDue time.Time
	hasNext := false
	if old.Repeat != "" && old.Repeat != RepeatNone && !old.RepeatPaused {
		mode := old.RepeatMode
		if mode == "" {
			mode = domain.RepeatModeFixed
		}
		policy := old.InvalidDayPolicy
		if policy == "" {
			policy = domain.InvalidDayClamp
		}
		if mode == domain.RepeatModeFixed && policy == domain.InvalidDayClamp {
			nextDue, hasNext = NextRepeatDue(base, old.AllDay, RepeatRule{Repeat: old.Repeat, Interval: old.RepeatInterval, Days: old.RepeatDays, AnchorDay: old.RepeatDay}, now, loc)
		} else {
			rule := domain.RecurrenceRule{
				Repeat:           old.Repeat,
				Interval:         max(old.RepeatInterval, 1),
				Days:             old.RepeatDays,
				AnchorDay:        old.RepeatDay,
				Mode:             mode,
				InvalidDayPolicy: policy,
				Until:            old.RepeatUntil,
			}
			nextDue, hasNext = domain.NextOccurrence(base, now, rule, loc, IsWorkday)
		}
	}
	if hasNext && old.RepeatUntil != nil && nextDue.After(*old.RepeatUntil) {
		hasNext = false
	}

	res, err := tx.Exec(`UPDATE schedule_todos SET done=1, status='done', done_at=?, repeat='none', repeat_until=NULL, repeat_interval=1, repeat_days='', updated_at=? WHERE id=? AND done=0`,
		nowUTC, nowUTC, id)
	if err != nil {
		return "", false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", false, nil
	}

	if hasNext {
		nextDueUTC := nextDue.UTC().Truncate(time.Second)
		nextID = TodoRepeatNextID(id, nextDueUTC.Unix())
		seriesID := old.RepeatSeriesID
		if seriesID == "" {
			seriesID = old.ID
		}
		resNext, err := tx.Exec(`INSERT OR IGNORE INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, reminded_at, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days, targets_json, status, planned_date, est_minutes, repeat_mode, invalid_day_policy, repeat_paused, repeat_series_id, reminders_json)
VALUES (?, ?, ?, ?, 0, NULL, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'todo', '', ?, ?, ?, 0, ?, ?)`,
			nextID, nullID(old.ListID), old.Title, old.Description, old.Priority,
			marshalTags(old.Tags), nextDueUTC, old.AllDay, old.RemindMinutes,
			old.Repeat, timeArg(old.RepeatUntil), nullID(old.NoteID), nullID(old.ProjectID), old.GoalID,
			old.SortOrder, old.CreatedAt.UTC(), nowUTC, clampedRepeatDay(old.Repeat, repeatAnchorDay(old.RepeatDay, base), nextDue), id, old.RepeatInterval, formatRepeatDays(old.RepeatDays), marshalTargets(old.Targets),
			old.EstMinutes, old.RepeatMode, old.InvalidDayPolicy, seriesID, marshalRemindersJSON(old.Reminders))
		if err != nil {
			return "", false, err
		}
		if n, _ := resNext.RowsAffected(); n > 0 {
			for i, st := range old.Subtasks {
				subID := TodoRepeatSubtaskID(nextID, st.ID, i)
				_, err = tx.Exec(`INSERT OR IGNORE INTO schedule_todo_subtasks (id, todo_id, title, done, status, est_minutes, sort_order, created_at) VALUES (?, ?, ?, 0, 'todo', ?, ?, ?)`,
					subID, nextID, st.Title, st.EstMinutes, i+1, st.CreatedAt.UTC())
				if err != nil {
					return "", false, err
				}
			}
		}
	}
	return nextID, true, nil
}

func repeatAnchorDay(repeatDay int, due time.Time) int {
	if repeatDay > 0 {
		return repeatDay
	}
	return due.Day()
}

func clampedRepeatDay(repeat string, anchor int, due time.Time) int {
	if (repeat != RepeatMonthly && repeat != RepeatYearly) || anchor == due.Day() {
		return 0
	}
	return anchor
}

func (s *scheduleStore) NextTodoOf(id string) (*ScheduleTodo, error) {
	var nextID string
	err := s.db().QueryRow(`SELECT id FROM schedule_todos WHERE repeat_from=? AND done=0 LIMIT 1`, id).Scan(&nextID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.GetScheduleTodo(nextID)
}

func untouchedNext(cur, next *ScheduleTodo) bool {
	if next.DueAt == nil || next.ID != TodoRepeatNextID(cur.ID, next.DueAt.Unix()) ||
		next.Title != cur.Title || next.Description != cur.Description || next.ListID != cur.ListID ||
		next.Priority != cur.Priority || next.AllDay != cur.AllDay || next.RemindMinutes != cur.RemindMinutes ||
		next.NoteID != cur.NoteID || next.ProjectID != cur.ProjectID || next.GoalID != cur.GoalID ||
		next.Repeat == RepeatNone || marshalTags(next.Tags) != marshalTags(cur.Tags) || len(next.Subtasks) != len(cur.Subtasks) {
		return false
	}
	for i, st := range next.Subtasks {
		if st.Done || st.Title != cur.Subtasks[i].Title {
			return false
		}
	}
	return true
}

func (s *scheduleStore) undoRepeatCompletion(cur *ScheduleTodo, nowUTC time.Time, loc *time.Location) (*ScheduleTodo, bool, error) {
	next, err := s.NextTodoOf(cur.ID)
	if err != nil || next == nil || !untouchedNext(cur, next) {
		return nil, false, err
	}
	repeatDay := 0
	if cur.DueAt != nil {
		repeatDay = clampedRepeatDay(next.Repeat, repeatAnchorDay(next.RepeatDay, next.DueAt.In(loc)), cur.DueAt.In(loc))
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM schedule_todos WHERE id=?`, next.ID); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(`UPDATE schedule_todos SET done=0, status='todo', done_at=NULL, repeat=?, repeat_until=?, repeat_day=?, repeat_interval=?, repeat_days=?, updated_at=? WHERE id=?`,
		next.Repeat, timeArg(next.RepeatUntil), repeatDay, next.RepeatInterval, formatRepeatDays(next.RepeatDays), nowUTC, cur.ID); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.recordSync(SyncModSchedule, "todo", next.ID, true)
	s.recordSync(SyncModSchedule, "todo", cur.ID, false)
	reopened, err := s.GetScheduleTodo(cur.ID)
	return reopened, true, err
}

func (s *scheduleStore) DeleteScheduleTodo(id string) error {
	res, err := s.db().Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.recordSync(SyncModSchedule, "todo", id, true)
	return nil
}

func (s *scheduleStore) ReorderScheduleTodos(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	var updated []string
	for i, id := range ids {
		res, err := tx.Exec(`UPDATE schedule_todos SET sort_order=?, updated_at=? WHERE id=?`, i+1, now, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated = append(updated, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range updated {
		s.recordSync(SyncModSchedule, "todo", id, false)
	}
	return nil
}

func (s *scheduleStore) SetTodoReminded(id string, at time.Time) error {
	_, err := s.db().Exec(`UPDATE schedule_todos SET reminded_at=? WHERE id=?`, at.UTC(), id)
	return err
}

// ---------------------------------------------------------------- Subtasks (`schedule_todo_subtasks`)

func (s *scheduleStore) CreateTodoSubtask(todoID, title string) (*TodoSubtask, error) {
	if _, err := s.GetScheduleTodo(todoID); err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("请填写子任务标题")
	}
	if len([]rune(title)) > 300 {
		return nil, errors.New("子任务标题不能超过 300 个字符")
	}
	var order int
	_ = s.db().QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todo_subtasks WHERE todo_id=?`, todoID).Scan(&order)
	now := time.Now().UTC()
	st := TodoSubtask{
		ID:        uuid.NewString(),
		TodoID:    todoID,
		Title:     title,
		Done:      false,
		SortOrder: order,
		CreatedAt: now,
	}
	_, err := s.db().Exec(`INSERT INTO schedule_todo_subtasks (id, todo_id, title, done, sort_order, created_at) VALUES (?, ?, ?, 0, ?, ?)`,
		st.ID, st.TodoID, st.Title, st.SortOrder, st.CreatedAt)
	if err != nil {
		return nil, err
	}
	_, _ = s.db().Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, now, todoID)
	s.recordSync(SyncModSchedule, "todo", todoID, false)
	return &st, nil
}

func (s *scheduleStore) UpdateTodoSubtask(todoID, subtaskID string, title *string, done *bool, sortOrder *int) (*TodoSubtask, error) {
	var cur TodoSubtask
	err := s.db().QueryRow(`SELECT id, todo_id, title, done, sort_order, created_at FROM schedule_todo_subtasks WHERE id=? AND todo_id=?`, subtaskID, todoID).
		Scan(&cur.ID, &cur.TodoID, &cur.Title, &cur.Done, &cur.SortOrder, &cur.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if title != nil {
		v := strings.TrimSpace(*title)
		if v == "" {
			return nil, errors.New("请填写子任务标题")
		}
		if len([]rune(v)) > 300 {
			return nil, errors.New("子任务标题不能超过 300 个字符")
		}
		cur.Title = v
	}
	if done != nil {
		cur.Done = *done
	}
	if sortOrder != nil {
		cur.SortOrder = *sortOrder
	}
	now := time.Now().UTC()
	_, err = s.db().Exec(`UPDATE schedule_todo_subtasks SET title=?, done=?, sort_order=? WHERE id=? AND todo_id=?`,
		cur.Title, cur.Done, cur.SortOrder, subtaskID, todoID)
	if err != nil {
		return nil, err
	}
	_, _ = s.db().Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, now, todoID)
	s.recordSync(SyncModSchedule, "todo", todoID, false)
	return &cur, nil
}

func (s *scheduleStore) DeleteTodoSubtask(todoID, subtaskID string) error {
	res, err := s.db().Exec(`DELETE FROM schedule_todo_subtasks WHERE id=? AND todo_id=?`, subtaskID, todoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db().Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, time.Now().UTC(), todoID)
	s.recordSync(SyncModSchedule, "todo", todoID, false)
	return nil
}

// ---------------------------------------------------------------- Batch Todo Mutations

func keepRepeatAnchor(old, t *ScheduleTodo, loc *time.Location) int {
	if old.DueAt == nil || t.DueAt == nil {
		return 0
	}
	if loc == nil {
		loc = time.Local
	}
	was, due := old.DueAt.In(loc), t.DueAt.In(loc)
	switch t.Repeat {
	case RepeatWeekly:
		if len(t.RepeatDays) == 0 && ISOWeekday(was) != ISOWeekday(due) {
			t.RepeatDays = []int{ISOWeekday(was)}
		}
	case RepeatMonthly, RepeatYearly:
		if was.Year() == due.Year() && was.Month() == due.Month() {
			return clampedRepeatDay(t.Repeat, repeatAnchorDay(old.RepeatDay, was), due)
		}
	}
	return 0
}

func (s *scheduleStore) PatchScheduleTodos(patches []TodoPatch, loc *time.Location) (int, error) {
	type change struct {
		old, next ScheduleTodo
		repeatDay int
	}
	var changes []change
	for _, p := range patches {
		old, err := s.GetScheduleTodo(p.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		t := *old
		if p.AllDay != nil {
			t.AllDay = *p.AllDay
		}
		if p.RemindMinutes != nil {
			t.RemindMinutes = *p.RemindMinutes
		}
		if p.Priority != nil {
			t.Priority = *p.Priority
		}
		if p.ListID != nil {
			t.ListID = *p.ListID
		}
		repeatDay := old.RepeatDay
		if p.SetDue {
			t.DueAt = p.DueAt
			repeatDay = keepRepeatAnchor(old, &t, loc)
		}
		if p.RepeatDays != nil {
			t.RepeatDays = *p.RepeatDays
		}
		if err := s.validateTodo(&t, old); err != nil {
			return 0, err
		}
		changes = append(changes, change{*old, t, repeatDay})
	}
	tx, err := s.db().Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	for i := range changes {
		c := &changes[i]
		if err := updateTodoRow(tx, &c.old, &c.next, c.repeatDay, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, c := range changes {
		s.recordSync(SyncModSchedule, "todo", c.old.ID, false)
	}
	return len(changes), nil
}

func (s *scheduleStore) CompleteScheduleTodos(ids []string, now time.Time, loc *time.Location) ([]string, int, error) {
	var open []*ScheduleTodo
	for _, id := range ids {
		t, err := s.GetScheduleTodo(id)
		if errors.Is(err, ErrNotFound) || (err == nil && t.Done) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		open = append(open, t)
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	done, next := []string{}, []string{}
	for _, t := range open {
		nextID, ok, err := completeTodoTx(tx, t, now, loc)
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			continue
		}
		done = append(done, t.ID)
		if nextID != "" {
			next = append(next, nextID)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	for _, id := range append(append([]string{}, done...), next...) {
		s.recordSync(SyncModSchedule, "todo", id, false)
	}
	return done, len(next), nil
}

func (s *scheduleStore) DeleteScheduleTodos(ids []string) (int, error) {
	tx, err := s.db().Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var deleted []string
	for _, id := range ids {
		res, err := tx.Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted = append(deleted, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range deleted {
		s.recordSync(SyncModSchedule, "todo", id, true)
	}
	return len(deleted), nil
}

// ---------------------------------------------------------------- Sync helpers (no-re-emit)

func (s *scheduleStore) ListAllScheduleTodos() ([]ScheduleTodo, error) {
	rows, err := s.db().Query(`SELECT ` + todoCols + ` FROM schedule_todos ORDER BY done ASC, sort_order ASC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduleTodo{}
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachTodoSubtasks(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *scheduleStore) SyncUpsertTodoList(l TodoList) error {
	return syncUpsertTodoListExec(s.db(), l)
}

func syncUpsertTodoListExec(db rowExecer, l TodoList) error {
	now := time.Now().UTC()
	if l.CreatedAt.IsZero() {
		l.CreatedAt = now
	}
	if l.UpdatedAt.IsZero() {
		l.UpdatedAt = now
	}
	_, err := db.Exec(`
		INSERT INTO schedule_todo_lists (id, name, color, icon, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, color=excluded.color, icon=excluded.icon,
			sort_order=excluded.sort_order, updated_at=excluded.updated_at
	`, l.ID, l.Name, l.Color, l.Icon, l.SortOrder, l.CreatedAt.UTC(), l.UpdatedAt.UTC())
	return err
}

func (s *scheduleStore) SyncDeleteTodoList(id string) error {
	return syncDeleteTodoListExec(s.db(), id)
}

func syncDeleteTodoListExec(db rowExecer, id string) error {
	if _, err := db.Exec(`UPDATE schedule_todos SET list_id=NULL WHERE list_id=?`, id); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM schedule_todo_lists WHERE id=?`, id)
	return err
}

func (s *scheduleStore) SyncUpsertScheduleTodo(t ScheduleTodo) error {
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := syncUpsertScheduleTodoExec(tx, t); err != nil {
		return err
	}
	return tx.Commit()
}

func syncUpsertScheduleTodoExec(db rowExecer, t ScheduleTodo) error {
	if t.Repeat == "" {
		t.Repeat = RepeatNone
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = now
	}

	if t.Status == "" {
		if t.Done {
			t.Status = TodoStatusDone
		} else {
			t.Status = TodoStatusTodo
		}
	}
	if t.RepeatMode == "" {
		t.RepeatMode = "fixed"
	}
	if t.InvalidDayPolicy == "" {
		t.InvalidDayPolicy = "clamp"
	}
	_, err := db.Exec(`
		INSERT INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days, targets_json, status, planned_date, est_minutes, waiting_until, abandon_reason, repeat_mode, invalid_day_policy, repeat_paused, repeat_series_id, reminders_json, deleted_at, delete_batch_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			list_id=excluded.list_id, title=excluded.title, description=excluded.description,
			done=excluded.done, done_at=excluded.done_at, priority=excluded.priority,
			tags_json=excluded.tags_json, due_at=excluded.due_at, all_day=excluded.all_day,
			remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			repeat=excluded.repeat, repeat_until=excluded.repeat_until,
			note_id=excluded.note_id, project_id=excluded.project_id, goal_id=excluded.goal_id, sort_order=excluded.sort_order,
			updated_at=excluded.updated_at, repeat_day=excluded.repeat_day, repeat_from=excluded.repeat_from,
			repeat_interval=excluded.repeat_interval, repeat_days=excluded.repeat_days, targets_json=excluded.targets_json,
			status=excluded.status, planned_date=excluded.planned_date, est_minutes=excluded.est_minutes,
			waiting_until=excluded.waiting_until, abandon_reason=excluded.abandon_reason,
			repeat_mode=excluded.repeat_mode, invalid_day_policy=excluded.invalid_day_policy,
			repeat_paused=excluded.repeat_paused, repeat_series_id=excluded.repeat_series_id,
			reminders_json=excluded.reminders_json, deleted_at=excluded.deleted_at, delete_batch_id=excluded.delete_batch_id
	`, t.ID, nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(t.DoneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.Repeat, timeArg(t.RepeatUntil),
		nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, t.SortOrder, t.CreatedAt.UTC(), t.UpdatedAt.UTC(), t.RepeatDay, t.RepeatFrom, max(t.RepeatInterval, 1), formatRepeatDays(t.RepeatDays), marshalTargets(t.Targets),
		t.Status, t.PlannedDate, t.EstMinutes, timeArg(t.WaitingUntil), t.AbandonReason, t.RepeatMode, t.InvalidDayPolicy, t.RepeatPaused, t.RepeatSeriesID, marshalRemindersJSON(t.Reminders), timeArg(t.DeletedAt), t.DeleteBatchID)
	if err != nil {
		return err
	}
	if _, err := db.Exec(`DELETE FROM schedule_todo_subtasks WHERE todo_id=?`, t.ID); err != nil {
		return err
	}
	for _, st := range t.Subtasks {
		sid := st.ID
		if sid == "" {
			sid = uuid.NewString()
		}
		cat := st.CreatedAt
		if cat.IsZero() {
			cat = now
		}
		stStatus := st.Status
		if stStatus == "" {
			if st.Done {
				stStatus = TodoStatusDone
			} else {
				stStatus = TodoStatusTodo
			}
		}
		_, err = db.Exec(`INSERT INTO schedule_todo_subtasks (id, todo_id, title, done, status, due_at, planned_date, est_minutes, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sid, t.ID, st.Title, st.Done, stStatus, timeArg(st.DueAt), st.PlannedDate, st.EstMinutes, st.SortOrder, cat.UTC())
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *scheduleStore) SyncDeleteScheduleTodo(id string) error {
	return syncDeleteScheduleTodoExec(s.db(), id)
}

func syncDeleteScheduleTodoExec(db rowExecer, id string) error {
	_, err := db.Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
	return err
}
