package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/internal/holidays"

	"github.com/google/uuid"
)

// Todo priority levels (matches project task priorities).
const (
	TodoPriorityNone   = 0
	TodoPriorityLow    = 1
	TodoPriorityMedium = 2
	TodoPriorityHigh   = 3
)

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

// TodoSubtask is a checklist item belonging to a ScheduleTodo.
type TodoSubtask struct {
	ID        string    `json:"id"`
	TodoID    string    `json:"todo_id"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// ScheduleTodo is an independent GTD todo item with optional due date, subtasks, tags, repeat rule,
// and weak links to a note or project.
type ScheduleTodo struct {
	ID            string     `json:"id"`
	ListID        string     `json:"list_id"` // "" = Inbox (NULL in DB)
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Done          bool       `json:"done"`
	DoneAt        *time.Time `json:"done_at,omitempty"`
	Priority      int        `json:"priority"` // 0 none | 1 low | 2 medium | 3 high
	Tags          []string   `json:"tags"`
	DueAt         *time.Time `json:"due_at,omitempty"` // UTC; local midnight when AllDay=true
	AllDay        bool       `json:"all_day"`
	RemindMinutes int        `json:"remind_minutes"`
	RemindedAt    *time.Time `json:"-"`
	Repeat        string     `json:"repeat"` // none|daily|weekdays|workdays|weekly|monthly|yearly
	RepeatUntil   *time.Time `json:"repeat_until,omitempty"`
	// RepeatInterval and RepeatDays work as on ScheduleEvent.
	RepeatInterval int   `json:"repeat_interval"`
	RepeatDays     []int `json:"repeat_days"`
	// RepeatDay is the original day of month of a monthly/yearly rule when DueAt was clamped to a
	// shorter month (due 02-28 of a "31st" rule); 0 = DueAt's own day.
	RepeatDay int `json:"-"`
	// RepeatFrom is the completed todo this cycle was generated from ("" = none).
	RepeatFrom string        `json:"-"`
	NoteID     string        `json:"note_id"`
	ProjectID  string        `json:"project_id"`
	GoalID     string        `json:"goal_id"`
	SortOrder  int           `json:"sort_order"`
	Subtasks   []TodoSubtask `json:"subtasks"`
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`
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

// TodoCounts summarizes smart-view counters for sidebar badges.
type TodoCounts struct {
	Inbox    int `json:"inbox"`
	Today    int `json:"today"`
	Overdue  int `json:"overdue"`
	Upcoming int `json:"upcoming"`
	All      int `json:"all"`
	Done     int `json:"done"`
}

func (s *Store) migrateScheduleTodos() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schedule_todo_lists (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	color TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule_todos (
	id TEXT PRIMARY KEY,
	list_id TEXT,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	done INTEGER NOT NULL DEFAULT 0,
	done_at DATETIME,
	priority INTEGER NOT NULL DEFAULT 0,
	tags_json TEXT NOT NULL DEFAULT '[]',
	due_at DATETIME,
	all_day INTEGER NOT NULL DEFAULT 1,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	project_id TEXT,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_due ON schedule_todos(done, due_at);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_list ON schedule_todos(list_id, done, sort_order);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_project ON schedule_todos(project_id, done);

CREATE TABLE IF NOT EXISTS schedule_todo_subtasks (
	id TEXT PRIMARY KEY,
	todo_id TEXT NOT NULL REFERENCES schedule_todos(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	done INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_todo_subtasks_todo ON schedule_todo_subtasks(todo_id, sort_order);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "goal_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_day", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_interval", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_days", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_from", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_schedule_todos_goal ON schedule_todos(goal_id, done)`)
	return err
}

// ---------------------------------------------------------------- todo lists

const todoListCols = `id, name, color, icon, sort_order, created_at, updated_at`

func scanTodoList(r rowScanner) (TodoList, error) {
	var l TodoList
	err := r.Scan(&l.ID, &l.Name, &l.Color, &l.Icon, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

// ListTodoLists returns all custom lists ordered by sort_order, created_at, with open todo counts.
func (s *Store) ListTodoLists() ([]TodoList, error) {
	rows, err := s.db.Query(`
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

func (s *Store) GetTodoList(id string) (*TodoList, error) {
	l, err := scanTodoList(s.db.QueryRow(`SELECT `+todoListCols+` FROM schedule_todo_lists WHERE id=?`, id))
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

func (s *Store) CreateTodoList(l TodoList) (*TodoList, error) {
	if err := validateTodoList(&l); err != nil {
		return nil, err
	}
	l.ID = uuid.NewString()
	now := time.Now().UTC()
	if l.SortOrder == 0 {
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todo_lists`).Scan(&l.SortOrder)
	}
	l.CreatedAt, l.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO schedule_todo_lists (`+todoListCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.Name, l.Color, l.Icon, l.SortOrder, l.CreatedAt, l.UpdatedAt)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "todo_list", l.ID, false)
	return &l, nil
}

func (s *Store) UpdateTodoList(id string, l TodoList) (*TodoList, error) {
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
	_, err = s.db.Exec(`UPDATE schedule_todo_lists SET name=?, color=?, icon=?, sort_order=?, updated_at=? WHERE id=?`,
		l.Name, l.Color, l.Icon, l.SortOrder, l.UpdatedAt, id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "todo_list", id, false)
	return &l, nil
}

// DeleteTodoList removes a list and moves its todos back to Inbox (list_id = NULL) without deleting them.
func (s *Store) DeleteTodoList(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Collect affected todos so sync propagates their fallback to Inbox.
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
	s.RecordSyncChange(SyncModSchedule, "todo_list", id, true)
	for _, tid := range affected {
		s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
	}
	return nil
}

func (s *Store) SyncUpsertTodoList(l TodoList) error {
	now := time.Now().UTC()
	if l.CreatedAt.IsZero() {
		l.CreatedAt = now
	}
	if l.UpdatedAt.IsZero() {
		l.UpdatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO schedule_todo_lists (id, name, color, icon, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, color=excluded.color, icon=excluded.icon,
			sort_order=excluded.sort_order, updated_at=excluded.updated_at
	`, l.ID, l.Name, l.Color, l.Icon, l.SortOrder, l.CreatedAt.UTC(), l.UpdatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteTodoList(id string) error {
	_, err := s.db.Exec(`UPDATE schedule_todos SET list_id=NULL WHERE list_id=?`, id)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM schedule_todo_lists WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- todos

const todoCols = `id, COALESCE(list_id, ''), title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, reminded_at, repeat, repeat_until, COALESCE(note_id, ''), COALESCE(project_id, ''), COALESCE(goal_id, ''), sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days`

func scanTodo(r rowScanner) (ScheduleTodo, error) {
	var t ScheduleTodo
	var doneAt, dueAt, remindedAt, repeatUntil sql.NullTime
	var tagsJSON, days string
	err := r.Scan(
		&t.ID, &t.ListID, &t.Title, &t.Description, &t.Done, &doneAt, &t.Priority,
		&tagsJSON, &dueAt, &t.AllDay, &t.RemindMinutes, &remindedAt, &t.Repeat, &repeatUntil,
		&t.NoteID, &t.ProjectID, &t.GoalID, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt, &t.RepeatDay, &t.RepeatFrom,
		&t.RepeatInterval, &days,
	)
	if err != nil {
		return t, err
	}
	t.DoneAt = sqlNullTime(doneAt)
	t.DueAt = sqlNullTime(dueAt)
	t.RemindedAt = sqlNullTime(remindedAt)
	t.RepeatUntil = sqlNullTime(repeatUntil)
	t.Tags = parseTagsJSON(tagsJSON)
	t.RepeatDays = parseRepeatDays(days)
	t.Subtasks = []TodoSubtask{}
	return t, nil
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

func (s *Store) attachTodoSubtasks(todos []ScheduleTodo) error {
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
	rows, err := s.db.Query(
		`SELECT id, todo_id, title, done, sort_order, created_at FROM schedule_todo_subtasks WHERE todo_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY sort_order, created_at`,
		ids...,
	)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var st TodoSubtask
		if err := rows.Scan(&st.ID, &st.TodoID, &st.Title, &st.Done, &st.SortOrder, &st.CreatedAt); err != nil {
			return err
		}
		if i, ok := idx[st.TodoID]; ok {
			todos[i].Subtasks = append(todos[i].Subtasks, st)
		}
	}
	return rows.Err()
}

// IsTodoOverdue reports whether an undone todo is past its due time.
// All-day todos are overdue once the day after due_at starts; timed todos once due_at <= now.
func IsTodoOverdue(t *ScheduleTodo, now time.Time, loc *time.Location) bool {
	if t.Done || t.DueAt == nil {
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

// ListAllScheduleTodos returns every todo with subtasks (for sync and background loops).
func (s *Store) ListAllScheduleTodos() ([]ScheduleTodo, error) {
	rows, err := s.db.Query(`SELECT ` + todoCols + ` FROM schedule_todos ORDER BY done ASC, sort_order ASC, created_at DESC`)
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

// ListDatedScheduleTodos returns todos that have a due_at set (for calendar occurrences and reminders).
func (s *Store) ListDatedScheduleTodos() ([]ScheduleTodo, error) {
	rows, err := s.db.Query(`SELECT ` + todoCols + ` FROM schedule_todos WHERE due_at IS NOT NULL ORDER BY due_at ASC`)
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

// TodoSmartCounts computes the counters for Inbox / Today / Overdue / Upcoming / All / Done.
func (s *Store) TodoSmartCounts(now time.Time, loc *time.Location) (TodoCounts, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if loc == nil {
		loc = time.Local
	}
	today := todoStartOfDay(now, loc)
	tomorrow := today.AddDate(0, 0, 1)
	next7 := today.AddDate(0, 0, 7)

	rows, err := s.db.Query(`SELECT list_id, done, due_at, all_day FROM schedule_todos`)
	if err != nil {
		return TodoCounts{}, err
	}
	defer rows.Close()
	var c TodoCounts
	for rows.Next() {
		var listID sql.NullString
		var done, allDay bool
		var due sql.NullTime
		if err := rows.Scan(&listID, &done, &due, &allDay); err != nil {
			return TodoCounts{}, err
		}
		if done {
			c.Done++
			continue
		}
		c.All++
		if !listID.Valid || listID.String == "" {
			c.Inbox++
		}
		if due.Valid {
			t := ScheduleTodo{Done: false, DueAt: &due.Time, AllDay: allDay}
			overdue := IsTodoOverdue(&t, now, loc)
			if overdue {
				c.Overdue++
			}
			d := due.Time.In(loc)
			if d.Before(tomorrow) {
				c.Today++
			}
			if d.Before(next7) {
				c.Upcoming++
			}
		}
	}
	return c, rows.Err()
}

// ListScheduleTodos returns todos matching f with their subtasks attached.
func (s *Store) ListScheduleTodos(f TodoFilter) ([]ScheduleTodo, error) {
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	loc := f.Loc
	if loc == nil {
		loc = time.Local
	}
	today := todoStartOfDay(now, loc)
	tomorrow := today.AddDate(0, 0, 1)
	next7 := today.AddDate(0, 0, 7)

	q := `SELECT ` + todoCols + ` FROM schedule_todos WHERE 1=1`
	args := []any{}

	switch f.View {
	case "done":
		q += ` AND done = 1`
	case "inbox":
		q += ` AND done = 0 AND (list_id IS NULL OR list_id = '')`
	case "today":
		q += ` AND done = 0 AND due_at IS NOT NULL AND due_at < ?`
		args = append(args, tomorrow.UTC())
	case "upcoming":
		q += ` AND done = 0 AND due_at IS NOT NULL AND due_at < ?`
		args = append(args, next7.UTC())
	case "all":
		if !f.IncludeDone {
			q += ` AND done = 0`
		}
	default:
		if !f.IncludeDone {
			q += ` AND done = 0`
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

	rows, err := s.db.Query(q+orderBy, args...)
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

func (s *Store) GetScheduleTodo(id string) (*ScheduleTodo, error) {
	t, err := scanTodo(s.db.QueryRow(`SELECT `+todoCols+` FROM schedule_todos WHERE id=?`, id))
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

func (s *Store) validateTodo(t *ScheduleTodo, old *ScheduleTodo) error {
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
	// Weak cross-module references: validate when newly assigned or changed, while allowing
	// existing synced/dangling IDs to remain untouched on update.
	if t.ListID != "" && (old == nil || t.ListID != old.ListID) {
		if _, err := s.GetTodoList(t.ListID); err != nil {
			return errors.New("所属清单不存在")
		}
	}
	if t.NoteID != "" && (old == nil || t.NoteID != old.NoteID) {
		if _, err := s.GetNote(t.NoteID); err != nil {
			return errors.New("关联的笔记不存在")
		}
	}
	if t.ProjectID != "" && (old == nil || t.ProjectID != old.ProjectID) {
		if _, err := s.GetProject(t.ProjectID); err != nil {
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

// CreateScheduleTodo stores a new todo along with any initial subtasks.
func (s *Store) CreateScheduleTodo(t ScheduleTodo) (*ScheduleTodo, error) {
	if err := s.validateTodo(&t, nil); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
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
	t.ID = uuid.NewString()
	now := time.Now().UTC()
	t.CreatedAt, t.UpdatedAt = now, now
	var doneAt *time.Time
	if t.Done {
		doneAt = &now
	}
	_, err = tx.Exec(`INSERT INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_interval, repeat_days)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(doneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.Repeat, timeArg(t.RepeatUntil),
		nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, t.SortOrder, now, now, t.RepeatInterval, formatRepeatDays(t.RepeatDays))
	if err != nil {
		return nil, err
	}
	for i, st := range t.Subtasks {
		title := strings.TrimSpace(st.Title)
		if title == "" {
			continue
		}
		if len([]rune(title)) > 300 {
			title = string([]rune(title)[:300])
		}
		_, err = tx.Exec(`INSERT INTO schedule_todo_subtasks (id, todo_id, title, done, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), t.ID, title, st.Done, i+1, now)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "todo", t.ID, false)
	return s.GetScheduleTodo(t.ID)
}

// UpdateScheduleTodo updates editable fields of a todo. Changing due_at or remind_minutes re-arms reminders.
func (s *Store) UpdateScheduleTodo(id string, t ScheduleTodo) (*ScheduleTodo, error) {
	old, err := s.GetScheduleTodo(id)
	if err != nil {
		return nil, err
	}
	if err := s.validateTodo(&t, old); err != nil {
		return nil, err
	}
	// A new due date or rule starts counting from its own day again.
	repeatDay := old.RepeatDay
	if !sameTime(old.DueAt, t.DueAt) || old.Repeat != t.Repeat {
		repeatDay = 0
	}
	if err := updateTodoRow(s.db, old, &t, repeatDay, time.Now().UTC()); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "todo", id, false)
	return s.GetScheduleTodo(id)
}

// updateTodoRow writes the validated todo t over old.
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
	_, err := db.Exec(`UPDATE schedule_todos SET list_id=?, title=?, description=?, done=?, done_at=?, priority=?, tags_json=?, due_at=?, all_day=?, remind_minutes=?, reminded_at=?, repeat=?, repeat_until=?, note_id=?, project_id=?, goal_id=?, sort_order=?, repeat_day=?, repeat_interval=?, repeat_days=?, updated_at=? WHERE id=?`,
		nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(doneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, timeArg(reminded),
		t.Repeat, timeArg(t.RepeatUntil), nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, sortOrder, repeatDay, t.RepeatInterval, formatRepeatDays(t.RepeatDays), now, old.ID)
	return err
}

// NextRepeatDue calculates the next due date for a repeating todo from base, preserving wall-clock
// time and anchoring on base's weekday/day-of-month. If base is in the past, it advances until the
// candidate is not earlier than today (for all-day todos) or strictly after now (for timed todos),
// preventing overdue history buildup or spawning an already-overdue instance.
// rule.AnchorDay makes a "31st" rule return to the 31st after a short month.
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
			return t, holidays.IsWorkday(t)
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

	// Fast-forward start step when base is far in the past.
	n0 := 1
	if s0.Before(today) {
		days := int(today.Sub(s0).Hours() / 24)
		unit := 1 // days per step, rounded up
		switch {
		case repeat == RepeatWeekly && !byDay:
			unit = 7
		case repeat == RepeatMonthly:
			unit = 31
		case repeat == RepeatYearly:
			unit = 366
		}
		if !byDay {
			unit *= every
		}
		n0 = max(days/unit-1, 1)
	}

	for n, steps := n0, 0; steps < 20000; n, steps = n+1, steps+1 {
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
		if allDay {
			if !todoStartOfDay(cand, loc).Before(today) {
				return cand, true
			}
		} else {
			if cand.After(nowLoc) {
				return cand, true
			}
		}
	}
	return time.Time{}, false
}

// ToggleScheduleTodo sets a todo's done state. When completing a repeating todo, the original row
// is locked into completed history (repeat='none', keeping its subtask snapshot) and a fresh open
// todo for the next cycle is created (with subtasks reset to undone and reminder re-armed) as long
// as nextDue does not exceed repeat_until.
func (s *Store) ToggleScheduleTodo(id string, done bool, now time.Time, loc *time.Location) (*ScheduleTodo, *ScheduleTodo, error) {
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

	// Non-repeating or uncompleting or already done: simple state update.
	if !done || old.Done || old.Repeat == "" || old.Repeat == RepeatNone {
		var doneAt *time.Time
		if done {
			doneAt = &nowUTC
		}
		if _, err := s.db.Exec(`UPDATE schedule_todos SET done=?, done_at=?, updated_at=? WHERE id=?`,
			done, timeArg(doneAt), nowUTC, id); err != nil {
			return nil, nil, err
		}
		s.RecordSyncChange(SyncModSchedule, "todo", id, false)
		updated, err := s.GetScheduleTodo(id)
		return updated, nil, err
	}

	tx, err := s.db.Begin()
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

	s.RecordSyncChange(SyncModSchedule, "todo", id, false)
	completed, err := s.GetScheduleTodo(id)
	if err != nil {
		return nil, nil, err
	}
	var nextTodo *ScheduleTodo
	if nextID != "" {
		s.RecordSyncChange(SyncModSchedule, "todo", nextID, false)
		nextTodo, err = s.GetScheduleTodo(nextID)
		if err != nil {
			return completed, nil, err
		}
	}
	return completed, nextTodo, nil
}

// completeTodoTx completes the open todo old and starts the next cycle of a repeating one, guarded
// by WHERE done=0 against duplicate spawns. ok is false when it was already completed.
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
	if old.Repeat != "" && old.Repeat != RepeatNone {
		nextDue, hasNext = NextRepeatDue(base, old.AllDay, RepeatRule{Repeat: old.Repeat, Interval: old.RepeatInterval, Days: old.RepeatDays, AnchorDay: old.RepeatDay}, now, loc)
	}
	if hasNext && old.RepeatUntil != nil && nextDue.After(*old.RepeatUntil) {
		hasNext = false
	}

	// 1. Atomically lock the original row as completed history (only if still open).
	res, err := tx.Exec(`UPDATE schedule_todos SET done=1, done_at=?, repeat='none', repeat_until=NULL, repeat_interval=1, repeat_days='', updated_at=? WHERE id=? AND done=0`,
		nowUTC, nowUTC, id)
	if err != nil {
		return "", false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", false, nil // another concurrent request already completed it
	}

	// 2. Insert the next cycle row if within repeat_until, using deterministic UUIDv5 IDs and
	// deterministic content (created_at inherited from the completed row) so two offline devices
	// completing the same cycle produce byte-identical next todos and converge without ping-pong.
	if hasNext {
		nextDueUTC := nextDue.UTC().Truncate(time.Second)
		nextID = TodoRepeatNextID(id, nextDueUTC.Unix())
		resNext, err := tx.Exec(`INSERT OR IGNORE INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, reminded_at, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days)
VALUES (?, ?, ?, ?, 0, NULL, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			nextID, nullID(old.ListID), old.Title, old.Description, old.Priority,
			marshalTags(old.Tags), nextDueUTC, old.AllDay, old.RemindMinutes,
			old.Repeat, timeArg(old.RepeatUntil), nullID(old.NoteID), nullID(old.ProjectID), old.GoalID,
			old.SortOrder, old.CreatedAt.UTC(), nowUTC, clampedRepeatDay(old.Repeat, repeatAnchorDay(old.RepeatDay, base), nextDue), id, old.RepeatInterval, formatRepeatDays(old.RepeatDays))
		if err != nil {
			return "", false, err
		}
		if n, _ := resNext.RowsAffected(); n > 0 {
			for i, st := range old.Subtasks {
				subID := TodoRepeatSubtaskID(nextID, st.ID, i)
				_, err = tx.Exec(`INSERT OR IGNORE INTO schedule_todo_subtasks (id, todo_id, title, done, sort_order, created_at) VALUES (?, ?, ?, 0, ?, ?)`,
					subID, nextID, st.Title, i+1, st.CreatedAt.UTC())
				if err != nil {
					return "", false, err
				}
			}
		}
	}
	return nextID, true, nil
}

// repeatAnchorDay is the original day of month of a rule whose current due date is due.
func repeatAnchorDay(repeatDay int, due time.Time) int {
	if repeatDay > 0 {
		return repeatDay
	}
	return due.Day()
}

// clampedRepeatDay is the repeat_day to store with due: only set when a short month moved due away
// from the rule's original day, so ordinary rows keep the zero value.
func clampedRepeatDay(repeat string, anchor int, due time.Time) int {
	if (repeat != RepeatMonthly && repeat != RepeatYearly) || anchor == due.Day() {
		return 0
	}
	return anchor
}

// NextTodoOf returns the open todo generated when id was completed (nil = none).
func (s *Store) NextTodoOf(id string) (*ScheduleTodo, error) {
	var nextID string
	err := s.db.QueryRow(`SELECT id FROM schedule_todos WHERE repeat_from=? AND done=0 LIMIT 1`, id).Scan(&nextID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.GetScheduleTodo(nextID)
}

// untouchedNext reports whether next still is exactly what completing cur generated.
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

// undoRepeatCompletion reopens a completed cycle of a repeating todo: the generated next cycle is
// removed and the rule moves back to cur. ok is false when there is no next cycle or the user
// already worked on it; the caller then only reopens cur.
func (s *Store) undoRepeatCompletion(cur *ScheduleTodo, nowUTC time.Time, loc *time.Location) (*ScheduleTodo, bool, error) {
	next, err := s.NextTodoOf(cur.ID)
	if err != nil || next == nil || !untouchedNext(cur, next) {
		return nil, false, err
	}
	repeatDay := 0
	if cur.DueAt != nil {
		repeatDay = clampedRepeatDay(next.Repeat, repeatAnchorDay(next.RepeatDay, next.DueAt.In(loc)), cur.DueAt.In(loc))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM schedule_todos WHERE id=?`, next.ID); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(`UPDATE schedule_todos SET done=0, done_at=NULL, repeat=?, repeat_until=?, repeat_day=?, repeat_interval=?, repeat_days=?, updated_at=? WHERE id=?`,
		next.Repeat, timeArg(next.RepeatUntil), repeatDay, next.RepeatInterval, formatRepeatDays(next.RepeatDays), nowUTC, cur.ID); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.RecordSyncChange(SyncModSchedule, "todo", next.ID, true)
	s.RecordSyncChange(SyncModSchedule, "todo", cur.ID, false)
	reopened, err := s.GetScheduleTodo(cur.ID)
	return reopened, true, err
}

func (s *Store) DeleteScheduleTodo(id string) error {
	res, err := s.db.Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModSchedule, "todo", id, true)
	return nil
}

// ReorderScheduleTodos updates sort_order for the given todo IDs in sequence.
func (s *Store) ReorderScheduleTodos(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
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
		s.RecordSyncChange(SyncModSchedule, "todo", id, false)
	}
	return nil
}

func (s *Store) SetTodoReminded(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE schedule_todos SET reminded_at=? WHERE id=?`, at.UTC(), id)
	return err
}

// ---------------------------------------------------------------- subtasks

func (s *Store) CreateTodoSubtask(todoID, title string) (*TodoSubtask, error) {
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
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM schedule_todo_subtasks WHERE todo_id=?`, todoID).Scan(&order)
	now := time.Now().UTC()
	st := TodoSubtask{
		ID:        uuid.NewString(),
		TodoID:    todoID,
		Title:     title,
		Done:      false,
		SortOrder: order,
		CreatedAt: now,
	}
	_, err := s.db.Exec(`INSERT INTO schedule_todo_subtasks (id, todo_id, title, done, sort_order, created_at) VALUES (?, ?, ?, 0, ?, ?)`,
		st.ID, st.TodoID, st.Title, st.SortOrder, st.CreatedAt)
	if err != nil {
		return nil, err
	}
	_, _ = s.db.Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, now, todoID)
	s.RecordSyncChange(SyncModSchedule, "todo", todoID, false)
	return &st, nil
}

func (s *Store) UpdateTodoSubtask(todoID, subtaskID string, title *string, done *bool, sortOrder *int) (*TodoSubtask, error) {
	var cur TodoSubtask
	err := s.db.QueryRow(`SELECT id, todo_id, title, done, sort_order, created_at FROM schedule_todo_subtasks WHERE id=? AND todo_id=?`, subtaskID, todoID).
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
	_, err = s.db.Exec(`UPDATE schedule_todo_subtasks SET title=?, done=?, sort_order=? WHERE id=? AND todo_id=?`,
		cur.Title, cur.Done, cur.SortOrder, subtaskID, todoID)
	if err != nil {
		return nil, err
	}
	_, _ = s.db.Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, now, todoID)
	s.RecordSyncChange(SyncModSchedule, "todo", todoID, false)
	return &cur, nil
}

func (s *Store) DeleteTodoSubtask(todoID, subtaskID string) error {
	res, err := s.db.Exec(`DELETE FROM schedule_todo_subtasks WHERE id=? AND todo_id=?`, subtaskID, todoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE schedule_todos SET updated_at=? WHERE id=?`, time.Now().UTC(), todoID)
	s.RecordSyncChange(SyncModSchedule, "todo", todoID, false)
	return nil
}

// ---------------------------------------------------------------- sync helpers

// SyncUpsertScheduleTodo upserts a todo and replaces its subtasks atomically without emitting to outbox
// and without checking cross-module weak references (list_id, note_id, project_id).
func (s *Store) SyncUpsertScheduleTodo(t ScheduleTodo) error {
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
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(`
		INSERT INTO schedule_todos (id, list_id, title, description, done, done_at, priority, tags_json, due_at, all_day, remind_minutes, repeat, repeat_until, note_id, project_id, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_from, repeat_interval, repeat_days)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			list_id=excluded.list_id, title=excluded.title, description=excluded.description,
			done=excluded.done, done_at=excluded.done_at, priority=excluded.priority,
			tags_json=excluded.tags_json, due_at=excluded.due_at, all_day=excluded.all_day,
			remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			repeat=excluded.repeat, repeat_until=excluded.repeat_until,
			note_id=excluded.note_id, project_id=excluded.project_id, goal_id=excluded.goal_id, sort_order=excluded.sort_order,
			updated_at=excluded.updated_at, repeat_day=excluded.repeat_day, repeat_from=excluded.repeat_from,
			repeat_interval=excluded.repeat_interval, repeat_days=excluded.repeat_days
	`, t.ID, nullID(t.ListID), t.Title, t.Description, t.Done, timeArg(t.DoneAt), t.Priority,
		marshalTags(t.Tags), timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.Repeat, timeArg(t.RepeatUntil),
		nullID(t.NoteID), nullID(t.ProjectID), t.GoalID, t.SortOrder, t.CreatedAt.UTC(), t.UpdatedAt.UTC(), t.RepeatDay, t.RepeatFrom, max(t.RepeatInterval, 1), formatRepeatDays(t.RepeatDays))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM schedule_todo_subtasks WHERE todo_id=?`, t.ID); err != nil {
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
		_, err = tx.Exec(`INSERT INTO schedule_todo_subtasks (id, todo_id, title, done, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			sid, t.ID, st.Title, st.Done, st.SortOrder, cat.UTC())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SyncDeleteScheduleTodo(id string) error {
	_, err := s.db.Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
	return err
}
