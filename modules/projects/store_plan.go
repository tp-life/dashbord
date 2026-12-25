package projects

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Task states of the project plan board.
const (
	TaskTodo  = "todo"
	TaskDoing = "doing"
	TaskDone  = "done"
)

var validTaskStatus = map[string]bool{TaskTodo: true, TaskDoing: true, TaskDone: true}

// Milestone is a dated goal of a project.
type Milestone struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	DueAt       *time.Time `json:"due_at,omitempty"` // local midnight of the due day, stored in UTC
	Done        bool       `json:"done"`
	// RemindMinutes before the due day starts (NoReminder = never).
	RemindMinutes int        `json:"remind_minutes"`
	RemindedAt    *time.Time `json:"-"`
	SortOrder     int        `json:"sort_order"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Task is one item of a project plan. Number is unique per project (#12 in commit messages).
type Task struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	MilestoneID string     `json:"milestone_id"`
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	Priority    int        `json:"priority"` // 0 none, 1 low, 2 medium, 3 high
	DueAt       *time.Time `json:"due_at,omitempty"`
	// AllDay: DueAt is a day (local midnight), not a moment.
	AllDay         bool         `json:"all_day"`
	RemindMinutes  int          `json:"remind_minutes"`
	RemindedAt     *time.Time   `json:"-"`
	SortOrder      int          `json:"sort_order"`
	ClosedByCommit string       `json:"closed_by_commit,omitempty"`
	Commits        []TaskCommit `json:"commits,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	DoneAt         *time.Time   `json:"done_at,omitempty"`
}

// TaskCommit is a commit whose message referenced a task.
type TaskCommit struct {
	SHA     string    `json:"sha"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	At      time.Time `json:"at"`
	Closes  bool      `json:"closes"`
}

func (s *Store) migrateProjectPlan() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS projects_milestones (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	due_at DATETIME,
	done INTEGER NOT NULL DEFAULT 0,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_milestones_project ON projects_milestones(project_id);
CREATE TABLE IF NOT EXISTS projects_tasks (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
	milestone_id TEXT REFERENCES projects_milestones(id) ON DELETE SET NULL,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'todo',
	priority INTEGER NOT NULL DEFAULT 0,
	due_at DATETIME,
	all_day INTEGER NOT NULL DEFAULT 1,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	closed_by_commit TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	done_at DATETIME,
	UNIQUE(project_id, number)
);
CREATE INDEX IF NOT EXISTS idx_tasks_project ON projects_tasks(project_id);
CREATE INDEX IF NOT EXISTS idx_tasks_due ON projects_tasks(due_at);
CREATE TABLE IF NOT EXISTS projects_task_commits (
	task_id TEXT NOT NULL REFERENCES projects_tasks(id) ON DELETE CASCADE,
	sha TEXT NOT NULL,
	subject TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	at DATETIME NOT NULL,
	closes INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (task_id, sha)
);
`)
	return err
}

// ---------------------------------------------------------------- milestones

const milestoneCols = `id, project_id, title, description, due_at, done, remind_minutes, reminded_at, sort_order, created_at, updated_at`

func scanMilestone(r rowScanner) (Milestone, error) {
	var m Milestone
	var due, reminded sql.NullTime
	err := r.Scan(&m.ID, &m.ProjectID, &m.Title, &m.Description, &due, &m.Done, &m.RemindMinutes, &reminded, &m.SortOrder, &m.CreatedAt, &m.UpdatedAt)
	m.DueAt, m.RemindedAt = sqlNullTime(due), sqlNullTime(reminded)
	return m, err
}

func sqlNullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// ListMilestones returns a project's milestones ("" = all projects) by due date.
func (s *Store) ListMilestones(projectID string) ([]Milestone, error) {
	q := `SELECT ` + milestoneCols + ` FROM projects_milestones`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	rows, err := s.db.Query(q+` ORDER BY due_at IS NULL, due_at, sort_order, created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Milestone{}
	for rows.Next() {
		m, err := scanMilestone(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetMilestone(id string) (*Milestone, error) {
	m, err := scanMilestone(s.db.QueryRow(`SELECT `+milestoneCols+` FROM projects_milestones WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func validateTitle(t *string, what string) error {
	*t = strings.TrimSpace(*t)
	if *t == "" {
		return errors.New("请填写" + what + "标题")
	}
	if len([]rune(*t)) > 300 {
		return errors.New("标题不能超过 300 个字符")
	}
	return nil
}

func validRemind(n int) error {
	if n < NoReminder || n > 60*24*30 {
		return errors.New("提醒时间应在 30 天以内")
	}
	return nil
}

func (s *Store) CreateMilestone(m Milestone) (*Milestone, error) {
	if err := validateTitle(&m.Title, "里程碑"); err != nil {
		return nil, err
	}
	if err := validRemind(m.RemindMinutes); err != nil {
		return nil, err
	}
	if _, err := s.GetProject(m.ProjectID); err != nil {
		return nil, err
	}
	m.ID = uuid.NewString()
	now := time.Now().UTC()
	m.CreatedAt, m.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO projects_milestones (`+milestoneCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
		m.ID, m.ProjectID, m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, m.SortOrder, now, now)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "milestone", m.ID, false)
	return s.GetMilestone(m.ID)
}

func (s *Store) UpdateMilestone(id string, m Milestone) (*Milestone, error) {
	old, err := s.GetMilestone(id)
	if err != nil {
		return nil, err
	}
	if err := validateTitle(&m.Title, "里程碑"); err != nil {
		return nil, err
	}
	if err := validRemind(m.RemindMinutes); err != nil {
		return nil, err
	}
	reminded := old.RemindedAt
	if !sameTime(old.DueAt, m.DueAt) || old.RemindMinutes != m.RemindMinutes {
		reminded = nil
	}
	_, err = s.db.Exec(`UPDATE projects_milestones SET title=?, description=?, due_at=?, done=?, remind_minutes=?, reminded_at=?, updated_at=? WHERE id=?`,
		m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, timeArg(reminded), time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "milestone", id, false)
	return s.GetMilestone(id)
}

func (s *Store) DeleteMilestone(id string) error {
	var affectedTasks []string
	if rows, err := s.db.Query(`SELECT id FROM projects_tasks WHERE milestone_id=?`, id); err == nil {
		for rows.Next() {
			var tid string
			if rows.Scan(&tid) == nil {
				affectedTasks = append(affectedTasks, tid)
			}
		}
		_ = rows.Close()
	}
	res, err := s.db.Exec(`DELETE FROM projects_milestones WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModProjects, "milestone", id, true)
	for _, tid := range affectedTasks {
		s.RecordSyncChange(SyncModProjects, "task", tid, false)
	}
	return nil
}

func (s *Store) SetMilestoneReminded(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE projects_milestones SET reminded_at=? WHERE id=?`, at.UTC(), id)
	return err
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// ---------------------------------------------------------------- tasks

const taskCols = `id, project_id, COALESCE(milestone_id, ''), number, title, description, status, priority, due_at, all_day, remind_minutes, reminded_at, sort_order, closed_by_commit, created_at, updated_at, done_at`

func scanTask(r rowScanner) (Task, error) {
	var t Task
	var due, reminded, done sql.NullTime
	err := r.Scan(&t.ID, &t.ProjectID, &t.MilestoneID, &t.Number, &t.Title, &t.Description, &t.Status, &t.Priority, &due, &t.AllDay,
		&t.RemindMinutes, &reminded, &t.SortOrder, &t.ClosedByCommit, &t.CreatedAt, &t.UpdatedAt, &done)
	t.DueAt, t.RemindedAt, t.DoneAt = sqlNullTime(due), sqlNullTime(reminded), sqlNullTime(done)
	return t, err
}

// TaskFilter selects tasks; zero values mean "any".
type TaskFilter struct {
	ProjectID string
	// Dated: only tasks with a due date.
	Dated bool
	// Open: only tasks that are not done.
	Open bool
	// DoneOnly: only tasks with status == 'done'.
	DoneOnly bool
}

// ListTasks returns tasks in board order (status, sort_order, number).
func (s *Store) ListTasks(f TaskFilter) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM projects_tasks WHERE 1=1`
	args := []any{}
	if f.ProjectID != "" {
		q += ` AND project_id=?`
		args = append(args, f.ProjectID)
	}
	if f.Dated {
		q += ` AND due_at IS NOT NULL`
	}
	if f.Open {
		q += ` AND status != 'done'`
	}
	if f.DoneOnly {
		q += ` AND status = 'done'`
	}
	rows, err := s.db.Query(q+` ORDER BY sort_order, number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if f.ProjectID != "" && len(out) > 0 {
		if err := s.attachTaskCommits(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) attachTaskCommits(tasks []Task) error {
	idx := map[string]int{}
	ids := make([]any, 0, len(tasks))
	for i, t := range tasks {
		idx[t.ID] = i
		ids = append(ids, t.ID)
	}
	rows, err := s.db.Query(`SELECT task_id, sha, subject, author, at, closes FROM projects_task_commits WHERE task_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY at`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var c TaskCommit
		if err := rows.Scan(&id, &c.SHA, &c.Subject, &c.Author, &c.At, &c.Closes); err != nil {
			return err
		}
		t := &tasks[idx[id]]
		t.Commits = append(t.Commits, c)
	}
	return rows.Err()
}

func (s *Store) GetTask(id string) (*Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM projects_tasks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	list := []Task{t}
	if err := s.attachTaskCommits(list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

// GetTaskByNumber finds task #n of a project.
func (s *Store) GetTaskByNumber(projectID string, n int) (*Task, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM projects_tasks WHERE project_id=? AND number=?`, projectID, n).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

func (s *Store) validateTask(t *Task, old *Task) error {
	if err := validateTitle(&t.Title, "任务"); err != nil {
		return err
	}
	if len([]rune(t.Description)) > 20000 {
		return errors.New("说明过长")
	}
	if t.Status == "" {
		t.Status = TaskTodo
	}
	if !validTaskStatus[t.Status] {
		return errors.New("无效的任务状态")
	}
	if t.Priority < 0 || t.Priority > 3 {
		t.Priority = 0
	}
	if t.DueAt == nil {
		t.RemindMinutes = NoReminder
	}
	if err := validRemind(t.RemindMinutes); err != nil {
		return err
	}
	if t.MilestoneID != "" && (old == nil || t.MilestoneID != old.MilestoneID) {
		m, err := s.GetMilestone(t.MilestoneID)
		if err != nil || m.ProjectID != t.ProjectID {
			return errors.New("里程碑不属于该项目")
		}
	}
	return nil
}

func (s *Store) CreateTask(t Task) (*Task, error) {
	if _, err := s.GetProject(t.ProjectID); err != nil {
		return nil, err
	}
	if err := s.validateTask(&t, nil); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var num, order int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM projects_tasks WHERE project_id=?`, t.ProjectID).Scan(&num); err != nil {
		return nil, err
	}
	// New tasks go to the end of their column.
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM projects_tasks WHERE project_id=? AND status=?`, t.ProjectID, t.Status).Scan(&order); err != nil {
		return nil, err
	}
	t.ID, t.Number, t.SortOrder = uuid.NewString(), num, order
	now := time.Now().UTC()
	var done *time.Time
	if t.Status == TaskDone {
		done = &now
	}
	_, err = tx.Exec(`INSERT INTO projects_tasks (id, project_id, milestone_id, number, title, description, status, priority, due_at, all_day, remind_minutes, sort_order, created_at, updated_at, done_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.ProjectID, nullID(t.MilestoneID), t.Number, t.Title, t.Description, t.Status, t.Priority, timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.SortOrder, now, now, timeArg(done))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "task", t.ID, false)
	return s.GetTask(t.ID)
}

// UpdateTask replaces the editable fields. Moving a task to done stamps done_at; changing the
// due date or reminder re-arms the reminder.
func (s *Store) UpdateTask(id string, t Task) (*Task, error) {
	old, err := s.GetTask(id)
	if err != nil {
		return nil, err
	}
	t.ProjectID = old.ProjectID
	if err := s.validateTask(&t, old); err != nil {
		return nil, err
	}
	reminded := old.RemindedAt
	if !sameTime(old.DueAt, t.DueAt) || old.RemindMinutes != t.RemindMinutes {
		reminded = nil
	}
	doneAt, closedBy, order := old.DoneAt, old.ClosedByCommit, old.SortOrder
	if t.Status == TaskDone && old.Status != TaskDone {
		now := time.Now().UTC()
		doneAt = &now
	}
	if t.Status != TaskDone {
		doneAt, closedBy = nil, ""
	}
	if t.Status != old.Status {
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM projects_tasks WHERE project_id=? AND status=?`, old.ProjectID, t.Status).Scan(&order); err != nil {
			return nil, err
		}
	}
	_, err = s.db.Exec(`UPDATE projects_tasks SET milestone_id=?, title=?, description=?, status=?, priority=?, due_at=?, all_day=?, remind_minutes=?, reminded_at=?, sort_order=?, closed_by_commit=?, done_at=?, updated_at=? WHERE id=?`,
		nullID(t.MilestoneID), t.Title, t.Description, t.Status, t.Priority, timeArg(t.DueAt), t.AllDay, t.RemindMinutes, timeArg(reminded), order, closedBy, timeArg(doneAt), time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "task", id, false)
	return s.GetTask(id)
}

func (s *Store) DeleteTask(id string) error {
	res, err := s.db.Exec(`DELETE FROM projects_tasks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModProjects, "task", id, true)
	return nil
}

// MoveTasks sets status and order of the listed tasks of one project column (board drag and drop).
func (s *Store) MoveTasks(projectID, status string, ids []string) error {
	if !validTaskStatus[status] {
		return errors.New("无效的任务状态")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	for i, id := range ids {
		var cur string
		if err := tx.QueryRow(`SELECT status FROM projects_tasks WHERE id=? AND project_id=?`, id, projectID).Scan(&cur); err != nil {
			return ErrNotFound
		}
		switch {
		case cur == status:
			_, err = tx.Exec(`UPDATE projects_tasks SET sort_order=? WHERE id=?`, i+1, id)
		case status == TaskDone:
			_, err = tx.Exec(`UPDATE projects_tasks SET status=?, sort_order=?, done_at=?, updated_at=? WHERE id=?`, status, i+1, now, now, id)
		default:
			_, err = tx.Exec(`UPDATE projects_tasks SET status=?, sort_order=?, done_at=NULL, closed_by_commit='', updated_at=? WHERE id=?`, status, i+1, now, id)
		}
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range ids {
		s.RecordSyncChange(SyncModProjects, "task", id, false)
	}
	return nil
}

func (s *Store) SetTaskReminded(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE projects_tasks SET reminded_at=? WHERE id=?`, at.UTC(), id)
	return err
}

// LinkTaskCommit records that a commit referenced a task; closes also marks the task done.
// It reports whether the link is new.
func (s *Store) LinkTaskCommit(taskID string, c TaskCommit) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO projects_task_commits (task_id, sha, subject, author, at, closes) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, c.SHA, c.Subject, c.Author, c.At.UTC(), c.Closes)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if c.Closes {
		now := time.Now().UTC()
		var order int
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM projects_tasks WHERE project_id=(SELECT project_id FROM projects_tasks WHERE id=?) AND status='done'`, taskID).Scan(&order)
		uRes, err := s.db.Exec(`UPDATE projects_tasks SET status='done', closed_by_commit=?, done_at=COALESCE(done_at, ?), sort_order=?, updated_at=? WHERE id=? AND status != 'done'`,
			c.SHA, now, order, now, taskID)
		if err != nil {
			return true, err
		}
		if closedN, _ := uRes.RowsAffected(); closedN > 0 {
			s.RecordSyncChange(SyncModProjects, "task", taskID, false)
		}
	}
	return true, nil
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// SyncUpsertMilestone upserts a project milestone from sync/restore without emitting to outbox.
// Returns ErrNotFound if parent project_id does not exist locally.
func (s *Store) SyncUpsertMilestone(m Milestone) error {
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE id=?`, m.ProjectID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	now := time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO projects_milestones (id, project_id, title, description, due_at, done, remind_minutes, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, title=excluded.title, description=excluded.description,
			due_at=excluded.due_at, done=excluded.done, remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			sort_order=excluded.sort_order, updated_at=excluded.updated_at
	`, m.ID, m.ProjectID, m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, m.SortOrder, m.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteMilestone deletes a project milestone from sync without emitting to outbox.
func (s *Store) SyncDeleteMilestone(id string) error {
	_, err := s.db.Exec(`DELETE FROM projects_milestones WHERE id=?`, id)
	return err
}

// SyncUpsertTask upserts a project task from sync/restore without emitting to outbox.
// Resolves UNIQUE(project_id, number) collisions deterministically (smaller task ID keeps the number;
// larger task ID moves to MAX(number)+1) so offline task creation on two devices never fails FK/UNIQUE checks.
func (s *Store) SyncUpsertTask(t Task) (renumbered bool, err error) {
	if t.Status == "" {
		t.Status = TaskTodo
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var projExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE id=?`, t.ProjectID).Scan(&projExists); err != nil {
		return false, err
	}
	if projExists == 0 {
		return false, ErrNotFound
	}

	// Clear milestone_id if the milestone doesn't exist locally (e.g., deleted concurrently).
	if t.MilestoneID != "" {
		var mExists int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM projects_milestones WHERE id=? AND project_id=?`, t.MilestoneID, t.ProjectID).Scan(&mExists)
		if mExists == 0 {
			t.MilestoneID = ""
		}
	}

	// Deterministically resolve (project_id, number) uniqueness collision.
	var otherID string
	err = tx.QueryRow(`SELECT id FROM projects_tasks WHERE project_id=? AND number=? AND id<>?`, t.ProjectID, t.Number, t.ID).Scan(&otherID)
	if err == nil && otherID != "" {
		var nextNum int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM projects_tasks WHERE project_id=?`, t.ProjectID).Scan(&nextNum); err != nil {
			return false, err
		}
		if t.ID < otherID {
			// Incoming task keeps t.Number; bump the existing colliding task to nextNum.
			if _, err := tx.Exec(`UPDATE projects_tasks SET number=?, updated_at=? WHERE id=?`, nextNum, now, otherID); err != nil {
				return false, err
			}
		} else {
			// Existing task keeps its number; move incoming task to nextNum.
			t.Number = nextNum
			renumbered = true
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	_, err = tx.Exec(`
		INSERT INTO projects_tasks (id, project_id, milestone_id, number, title, description, status, priority, due_at, all_day, remind_minutes, sort_order, closed_by_commit, created_at, updated_at, done_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, milestone_id=excluded.milestone_id, number=excluded.number,
			title=excluded.title, description=excluded.description, status=excluded.status,
			priority=excluded.priority, due_at=excluded.due_at, all_day=excluded.all_day,
			remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			sort_order=excluded.sort_order, closed_by_commit=excluded.closed_by_commit,
			updated_at=excluded.updated_at, done_at=excluded.done_at
	`, t.ID, t.ProjectID, nullID(t.MilestoneID), t.Number, t.Title, t.Description, t.Status, t.Priority,
		timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.SortOrder, t.ClosedByCommit, t.CreatedAt.UTC(), now, timeArg(t.DoneAt))
	if err != nil {
		return false, err
	}
	return renumbered, tx.Commit()
}

// SyncDeleteTask deletes a project task from sync without emitting to outbox.
func (s *Store) SyncDeleteTask(id string) error {
	_, err := s.db.Exec(`DELETE FROM projects_tasks WHERE id=?`, id)
	return err
}
