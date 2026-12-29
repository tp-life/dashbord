// 项目计划持久化负责里程碑、任务及设备本地的提交引用。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/lifecycle"

	"github.com/google/uuid"
)

// 看板工作流与回收状态独立，恢复时保留原列。
const (
	TaskTodo  = "todo"
	TaskDoing = "doing"
	TaskDone  = "done"
)

var validTaskStatus = map[string]bool{TaskTodo: true, TaskDoing: true, TaskDone: true}

// Milestone 是项目中有目标日期的里程碑。
type Milestone struct {
	// 只由仓储填充，常规表单不可伪造回收版本。
	life        *lifecycle.State
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	DueAt       *time.Time `json:"due_at,omitempty"` // 本地到期日零点，按协调世界时保存。
	Done        bool       `json:"done"`
	// 到期日之前的提醒分钟数，NoReminder 表示不提醒。
	RemindMinutes int        `json:"remind_minutes"`
	RemindedAt    *time.Time `json:"-"`
	SortOrder     int        `json:"sort_order"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Task 是项目计划中的单项任务，编号在项目内唯一，供提交信息引用。
type Task struct {
	// 只由仓储填充，常规表单不可伪造回收版本。
	life        *lifecycle.State
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	MilestoneID string     `json:"milestone_id"`
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	Priority    int        `json:"priority"` // 0 无优先级，1 低，2 中，3 高。
	DueAt       *time.Time `json:"due_at,omitempty"`
	// 全天任务的到期值表示当地日期，按当地零点解释。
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

// scanMilestone 读取 r（行扫描器）的业务字段和生命周期，返回里程碑或扫描、版本错误。
func scanMilestone(r rowScanner) (Milestone, error) {
	var raw string
	var m Milestone
	var due, reminded sql.NullTime
	err := r.Scan(&m.ID, &m.ProjectID, &m.Title, &m.Description, &due, &m.Done, &m.RemindMinutes, &reminded, &m.SortOrder, &m.CreatedAt, &m.UpdatedAt, &raw)
	if err == nil {
		m.life, err = readLifecycle(raw)
	}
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

// ListMilestones 接收 projectID（项目标识，空为全部），返回按到期日排列的可用里程碑或查询错误。
func (s *Store) ListMilestones(projectID string) ([]Milestone, error) {
	return s.listMilestones(projectID, false)
}

// listMilestones 接收 projectID（项目标识）与 all（是否包含回收数据），返回只读列表或错误。
// 同步须从原表读取，否则内核会把缺失行推断成永久删除。
func (s *Store) listMilestones(projectID string, all bool) ([]Milestone, error) {
	return readMilestones(s.db, projectID, all)
}

// readMilestones 使用 db（连接池或事务）、projectID（可选项目标识）及 all（是否包含回收项）读取里程碑。
// 返回行列表或读取错误。只读当前快照，恢复时须与写入共用事务。
func readMilestones(db projectRows, projectID string, all bool) ([]Milestone, error) {
	q := milestoneSelect(all)
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	rows, err := db.Query(q+` ORDER BY due_at IS NULL, due_at, sort_order, created_at`, args...)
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

// milestoneSelect 接收 all（是否读取回收项），返回固定查询前缀，无外部输入或异常。
func milestoneSelect(all bool) string {
	if all {
		return "SELECT " + milestoneCols + ", lifecycle_json FROM projects_milestones"
	}
	return "SELECT " + milestoneCols + ", lifecycle_json FROM projects_live_milestones"
}

// GetMilestone 接收 id（里程碑标识），返回日常可见的记录或缺失、读取错误。
func (s *Store) GetMilestone(id string) (*Milestone, error) {
	return s.milestoneRow(id, false)
}

// milestoneRow 接收 id（里程碑标识）与 all（是否包含回收项），返回指定行或错误。单条查询不持有额外写锁。
func (s *Store) milestoneRow(id string, all bool) (*Milestone, error) {
	m, err := scanMilestone(s.db.QueryRow(milestoneSelect(all)+" WHERE id=?", id))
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

// CreateMilestone 接收 m（里程碑输入），为没有操作号的本机调用分配新身份，返回记录或校验、登记错误。
// 同名里程碑可以独立存在，不能靠标题猜测两次点击是否属于同一个操作。
func (s *Store) CreateMilestone(m Milestone) (*Milestone, error) {
	saved, _, err := s.saveMilestone(uuid.NewString(), m, true, false)
	return saved, err
}

// UpdateMilestone 接收 id（原里程碑标识）和 m（编辑值），返回已保存记录或版本、存储及登记错误。
// 普通编辑仍拒绝过期版本，仅带操作号的草稿入口支持对完全相同的值补领回执。
func (s *Store) UpdateMilestone(id string, m Milestone) (*Milestone, error) {
	saved, _, err := s.saveMilestone(id, m, false, false)
	return saved, err
}

// sameMilestoneInput 以 a、b（已规范化里程碑）比较用户提交的全部字段，返回是否相同，无错误。
// 位置、上次提醒和生命周期由其他操作维护，补发回执时不能覆盖它们。
func sameMilestoneInput(a, b Milestone) bool {
	return a.ProjectID == b.ProjectID && a.Title == b.Title && a.Description == b.Description &&
		a.Done == b.Done && a.RemindMinutes == b.RemindMinutes && sameTime(a.DueAt, b.DueAt)
}

// saveMilestone 接收 id（已分配的标识）、m（表单）、create（是否创建）和 retry（是否允许补领相同结果）。
// 返回事务内确认的记录、是否真的写入和冲突或存储错误。原版本与父项可见性在同一事务内核对，
// 本机待登记时间随正文一起提交。未完成的登记由该操作重试或启动恢复，不依赖浏览器再次发送正文。
func (s *Store) saveMilestone(id string, m Milestone, create, retry bool) (*Milestone, bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, false, err
	}
	defer s.endProjectWrite()
	if err := validateTitle(&m.Title, "里程碑"); err != nil {
		return nil, false, err
	}
	if err := validRemind(m.RemindMinutes); err != nil {
		return nil, false, err
	}
	// 与回收、清理和补登记共用锁。等待期间不占用数据库连接，事务提交后才调用内核账本。
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	old, err := scanMilestone(tx.QueryRow(milestoneSelect(false)+" WHERE id=?", id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	exists := err == nil
	if !exists && !create {
		return nil, false, ErrNotFound
	}
	if exists && retry && sameMilestoneInput(old, m) {
		// 上次可能在数据库提交后断线。先释放只读快照，再补登记这一行，不把重复请求当作一次编辑。
		if err = tx.Rollback(); err != nil {
			return nil, false, err
		}
		if err = s.recoverEntityReceipt("milestone", id); err != nil {
			return nil, false, errors.Join(errRecyclePending, err)
		}
		return &old, false, nil
	}
	if exists && (create || (!m.UpdatedAt.IsZero() && (old.ProjectID != m.ProjectID || !old.UpdatedAt.Equal(m.UpdatedAt)))) {
		return nil, false, errMilestoneConflict
	}
	now := time.Now().UTC()
	var result sql.Result
	if create {
		if retry {
			// 已回收或已永久清理的身份不在日常视图中，不能借旧草稿复活。数据库触发器仍会阻止并发重建。
			retired, err := retiredPlan(tx, "milestone", id)
			if err != nil {
				return nil, false, err
			}
			if retired {
				return nil, false, errMilestoneConflict
			}
		}
		result, err = tx.Exec(`INSERT INTO projects_milestones (`+milestoneCols+`,recycle_pending_at)
 SELECT ?,?,?,?,?,?,?,NULL,?,?,?,? FROM projects_live_items WHERE id=?
 ON CONFLICT(id) DO NOTHING`, id, m.ProjectID, m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, m.SortOrder, now, now, now, m.ProjectID)
	} else {
		reminded := old.RemindedAt
		if !sameTime(old.DueAt, m.DueAt) || old.RemindMinutes != m.RemindMinutes {
			reminded = nil
		}
		if now.Equal(old.UpdatedAt) {
			now = now.Add(time.Nanosecond)
		}
		result, err = tx.Exec(`UPDATE projects_milestones SET title=?,description=?,due_at=?,done=?,remind_minutes=?,
 reminded_at=?,updated_at=?,recycle_pending_at=? WHERE id=? AND recycled_at IS NULL`,
			m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, timeArg(reminded), now, now, id)
	}
	if err != nil {
		return nil, false, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, false, err
	} else if n != 1 {
		if create && !retry {
			return nil, false, ErrNotFound
		}
		return nil, false, errMilestoneConflict
	}
	saved, err := scanMilestone(tx.QueryRow(milestoneSelect(false)+" WHERE id=?", id))
	if err != nil {
		return nil, false, err
	}
	var raw string
	if err = tx.QueryRow("SELECT lifecycle_json FROM projects_milestones WHERE id=?", id).Scan(&raw); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	if err = s.flushRecycle(recycleReceipt{"milestone", id, raw, now}, nil); err != nil {
		return nil, true, errors.Join(errRecyclePending, err)
	}
	return &saved, true, nil
}

// DeleteMilestone 按 id（里程碑标识）解除任务归属并移除里程碑，返回缺失、提交或待登记错误。
// 任务及其提交记录保留，解绑后的任务使用原标识同步，不能只登记里程碑墓碑。
func (s *Store) DeleteMilestone(id string) error {
	return s.removeOwned("milestone", id, localRemoval)
}

// SetMilestoneReminded 按 id（里程碑标识）和 at（已提醒时间）更新本机水位，返回单条写入错误，回收后忽略迟到回执。
func (s *Store) SetMilestoneReminded(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE projects_milestones SET reminded_at=? WHERE recycled_at IS NULL AND id=?`, at.UTC(), id)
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

// scanTask 接收 r（行扫描器），返回含生命周期的任务及扫描或版本错误，校验失败不交给同步引擎。
func scanTask(r rowScanner) (Task, error) {
	var raw string
	var t Task
	var due, reminded, done sql.NullTime
	err := r.Scan(&t.ID, &t.ProjectID, &t.MilestoneID, &t.Number, &t.Title, &t.Description, &t.Status, &t.Priority, &due, &t.AllDay,
		&t.RemindMinutes, &reminded, &t.SortOrder, &t.ClosedByCommit, &t.CreatedAt, &t.UpdatedAt, &done, &raw)
	if err == nil {
		t.life, err = readLifecycle(raw)
	}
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

// ListTasks 接收 f（任务过滤条件），返回按看板排序的可见任务或查询错误。
func (s *Store) ListTasks(f TaskFilter) ([]Task, error) {
	return s.listTasks(f, false)
}

// taskSelect 接收 all（是否导出全部），返回只读列和表的固定组合，无错误。
// 回收里程碑暂时隐藏关联，任务原始归属仍需导出。保留原始行的编号，避免恢复时误认其他任务。
func taskSelect(all bool) string {
	if all {
		return "SELECT " + taskCols + ", lifecycle_json FROM projects_tasks"
	}
	return "SELECT " + strings.Replace(taskCols, "milestone_id", "active_milestone_id", 1) + ", lifecycle_json FROM projects_live_tasks"
}

// listTasks 按 f（任务过滤条件）及 all（是否包含回收项）查询，返回任务列表或读取错误。
// 在一次主查询内取得生命周期与内容，避免把两次变更拼接成无效备份。
func (s *Store) listTasks(f TaskFilter, all bool) ([]Task, error) {
	out, err := readTasks(s.db, f, all)
	if err != nil {
		return nil, err
	}
	if f.ProjectID != "" && len(out) > 0 {
		if err := s.attachTaskCommits(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readTasks 使用 db（连接池或事务）、f（任务过滤条件）及 all（是否包含回收项）读取任务。
// 返回行列表或查询错误。排除本机提交缓存，使保护和恢复事务采用一致的便携字段。
func readTasks(db projectRows, f TaskFilter, all bool) ([]Task, error) {
	q := taskSelect(all) + " WHERE 1=1"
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
	rows, err := db.Query(q+` ORDER BY sort_order, number`, args...)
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

// taskRow 按 id（string，任务标识）读取单条 *Task，不加载本机提交缓存。
// 只读主键查询不需额外事务；不存在时返回 ErrNotFound，其他数据库错误原样返回。
func (s *Store) taskRow(id string) (*Task, error) {
	return s.readTaskRow(id, false)
}

// readTaskRow 接收 id（任务标识）与 all（是否包含回收项），返回任务或缺失、读取错误，单条导出不加载本机提交。
func (s *Store) readTaskRow(id string, all bool) (*Task, error) {
	t, err := scanTask(s.db.QueryRow(taskSelect(all)+" WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// GetTask 按 id（string，任务标识）读取含本机提交引用的 *Task，缺失或数据库故障时返回 error。
// 提交是可再生缓存，允许与任务详情有短暂时间差，两个查询不持有跨语句读锁。
func (s *Store) GetTask(id string) (*Task, error) {
	t, err := s.taskRow(id)
	if err != nil {
		return nil, err
	}
	list := []Task{*t}
	if err := s.attachTaskCommits(list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

// GetTaskByNumber 接收 projectID（项目标识）、n（任务编号），返回活动任务或缺失、查询错误。回收项不参与提交关联。
func (s *Store) GetTaskByNumber(projectID string, n int) (*Task, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM projects_live_tasks WHERE project_id=? AND number=?`, projectID, n).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

// liveMilestone 在 tx（业务写事务）内核对 t（任务）选择的归属是否仍有效，返回冲突或查询错误。
func liveMilestone(tx *sql.Tx, t Task) error {
	if t.MilestoneID == "" {
		return nil
	}
	var ok bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_live_milestones WHERE id=? AND project_id=?)", t.MilestoneID, t.ProjectID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errTaskConflict
	}
	return nil
}

// validateTask 校验 t（新任务）与 old（可选旧任务）的业务字段，返回标题、状态、提醒或归属错误。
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

// CreateTask 以 t（Task）创建普通任务，返回已保存的 *Task、校验或数据库错误。
// 兼容内部调用者。只有明确提供操作 ID 的请求可以重放，不能根据标题推测重复。
func (s *Store) CreateTask(t Task) (*Task, error) {
	task, _, err := s.createTaskOnce(t, "")
	return task, err
}

var errMilestoneConflict = errors.New("里程碑已变化，请刷新后重新编辑")
var errTaskConflict = errors.New("任务或位置已变化，请核对最新看板后再操作")

// createTaskOnce 接受 t（Task）和 operation（string，可选客户端 UUID）。
// 返回 *Task、是否新建及校验、冲突或存储错误。任务主键是项目与操作的稳定映射，不额外同步请求上下文。
func (s *Store) createTaskOnce(t Task, operation string) (*Task, bool, error) {
	t.ID = uuid.NewString()
	if operation != "" {
		op, err := uuid.Parse(operation)
		if err != nil || op == uuid.Nil {
			return nil, false, errors.New("无效的任务操作标识")
		}
		t.ID = uuid.NewSHA1(op, []byte("projects.task.v1/"+t.ProjectID)).String()
		return s.insertTask(t, taskCreateMode{retry: true})
	}
	return s.insertTask(t, taskCreateMode{})
}

// taskCreateMode 仅供项目内部选择幂等语义，客户端不能通过任务字段指定来源。
type taskCreateMode struct {
	retry               bool
	issueProjectVersion *time.Time
}

// insertTask 在事务中以 t（Task，已分配稳定 ID）创建任务。mode（taskCreateMode）标明普通创建、重试或已核验的议题。
// 返回保存的任务、是否新建和校验或存储错误。重复导入不能用远端正文覆盖本地编辑，普通重试仍须核对载荷。
func (s *Store) insertTask(t Task, mode taskCreateMode) (*Task, bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, false, err
	}
	defer s.endProjectWrite()
	if _, err := s.GetProject(t.ProjectID); err != nil {
		return nil, false, err
	}
	if err := s.validateTask(&t, nil); err != nil {
		return nil, false, err
	}
	// 与删除和启动补登记共用锁，避免旧更新在新墓碑之后才进入出站队列。等待锁时不持有数据库连接。
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	// 选择归属与创建任务之间可能穿插回收操作，写事务必须重新核对目标仍可见。
	if err := liveMilestone(tx, t); err != nil {
		return nil, false, err
	}
	// 不能在项目回收后继续创建任务。普通创建也在写事务内复核父项，议题导入额外比对平台调用前的版本。
	var version time.Time
	if err := tx.QueryRow("SELECT updated_at FROM projects_live_items WHERE id=?", t.ProjectID).Scan(&version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, errTaskConflict
		}
		return nil, false, err
	}
	if mode.issueProjectVersion != nil && !version.Equal(*mode.issueProjectVersion) {
		return nil, false, errTaskConflict
	}
	if mode.retry || mode.issueProjectVersion != nil {
		prior, err := scanTask(tx.QueryRow(taskSelect(true)+" WHERE id=?", t.ID))
		if err == nil {
			if prior.ProjectID != t.ProjectID || (prior.life != nil && prior.life.RecycledAt != nil) {
				return nil, false, errTaskConflict
			}
			if mode.issueProjectVersion != nil {
				return &prior, false, nil
			}
			if !sameTaskInput(prior, t) {
				return nil, false, errTaskConflict
			}
			return &prior, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}
	var num, order int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM projects_tasks WHERE project_id=?`, t.ProjectID).Scan(&num); err != nil {
		return nil, false, err
	}
	// 新建任务排到末尾，预留间隙让后续拖动通常只更新移动项。
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + ? FROM projects_tasks WHERE project_id=? AND status=?`, board.Step, t.ProjectID, t.Status).Scan(&order); err != nil {
		return nil, false, err
	}
	t.Number, t.SortOrder = num, order
	now := time.Now().UTC()
	var done *time.Time
	if t.Status == TaskDone {
		done = &now
	}
	_, err = tx.Exec(`INSERT INTO projects_tasks (id, project_id, milestone_id, number, title, description, status, priority, due_at, all_day, remind_minutes, sort_order, created_at, updated_at, done_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.ProjectID, nullID(t.MilestoneID), t.Number, t.Title, t.Description, t.Status, t.Priority, timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.SortOrder, now, now, timeArg(done))
	if err != nil {
		return nil, false, err
	}
	// 任务与本机登记意图一起提交。进程中断时可按同一稳定标识补登记，不靠浏览器重试猜测是否已写入。
	pending := []removalChange{{kind: "task", id: t.ID, at: now}}
	if err := stageRemovals(tx, pending); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	if err := s.flushRemovals(pending, nil); err != nil {
		return nil, true, errors.New("任务已创建，但同步登记失败，请核对同步状态")
	}
	saved, err := s.GetTask(t.ID)
	return saved, true, err
}

// UpdateTask 按 id（string）更新 t（Task）的可编辑字段，返回 *Task 和校验或存储错误。
// 兼容未传入基线的内部调用，仍核对读取后到实际写入之间的并发改动。
func (s *Store) UpdateTask(id string, t Task) (*Task, error) {
	return s.updateTask(id, t, nil)
}

// updateTask 按 id（string）、t（Task）及 expected（*time.Time，可选基线）保存草稿。
// 返回已保存的 *Task 或版本、归属、校验及存储错误。在短事务内再次核对时间，再提交修改。
func (s *Store) updateTask(id string, t Task, expected *time.Time) (*Task, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	old, err := s.taskRow(id)
	if err != nil {
		return nil, err
	}
	if expected != nil && (!old.UpdatedAt.Equal(*expected) || old.ProjectID != t.ProjectID) {
		return nil, errTaskConflict
	}
	t.ProjectID = old.ProjectID
	if err := s.validateTask(&t, old); err != nil {
		return nil, err
	}
	// 旧库可能使用无时区后缀的时间文本，SQL 直接比较绑定时间会拒绝等价的旧记录。
	// 在同一个 SQLite 快照中按时刻比较，再读取最新提醒水位。升级写锁失败时中止，不自动重试。
	// 与删除和启动补登记共用锁，避免旧更新在新墓碑之后才进入出站队列。等待锁时不持有数据库连接。
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version time.Time
	var sent sql.NullTime
	if err := tx.QueryRow("SELECT updated_at, reminded_at FROM projects_live_tasks WHERE id=? AND project_id=?", id, old.ProjectID).Scan(&version, &sent); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errTaskConflict
		}
		return nil, err
	}
	if err := liveMilestone(tx, t); err != nil {
		return nil, err
	}
	if !version.Equal(old.UpdatedAt) {
		return nil, errTaskConflict
	}
	reminded := sqlNullTime(sent)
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
		if err := tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + ? FROM projects_tasks WHERE project_id=? AND status=?`, board.Step, old.ProjectID, t.Status).Scan(&order); err != nil {
			return nil, err
		}
	}
	// 编辑时界面看不到已回收的里程碑。仅修改标题等字段时保留隐藏的归属，显式改绑则以新值为准。
	if t.MilestoneID == "" && old.MilestoneID == "" {
		if err = tx.QueryRow(`SELECT COALESCE(milestone_id,'') FROM projects_tasks WHERE id=?`, id).Scan(&t.MilestoneID); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	res, err := tx.Exec(`UPDATE projects_tasks SET milestone_id=?, title=?, description=?, status=?, priority=?, due_at=?, all_day=?, remind_minutes=?, reminded_at=?, sort_order=?, closed_by_commit=?, done_at=?, updated_at=? WHERE id=?`,
		nullID(t.MilestoneID), t.Title, t.Description, t.Status, t.Priority, timeArg(t.DueAt), t.AllDay, t.RemindMinutes, timeArg(reminded), order, closedBy, timeArg(doneAt), now, id)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errTaskConflict
	}
	// 使用与任务版本相同的时刻识别出站回执。更新里程碑会撤销旧待办，必须在正文写完后登记新意图。
	pending := []removalChange{{kind: "task", id: id, at: now}}
	if err := stageRemovals(tx, pending); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := s.flushRemovals(pending, nil); err != nil {
		return nil, errors.New("任务已保存，但同步登记失败，请核对同步状态")
	}
	return s.GetTask(id)
}

// DeleteTask 按 id（任务标识）在事务内删除并记录待办，返回缺失、事务或出站错误。
// 任务提交关联属于可再生索引，随本机删除清除，不单独发出墓碑。
func (s *Store) DeleteTask(id string) error {
	return s.removeOwned("task", id, localRemoval)
}

// MoveTasks 为旧入口保留单任务切换状态，接收 projectID、status（string）及 ids（[]string）。
// 返回项目归属、版本或写入错误。旧版多项请求缺少锚点和版本，不能判断是否来自过滤列表。
// 单项操作读取基线后复用事务定位，重复切换到相同状态不产生修改或出站。
func (s *Store) MoveTasks(projectID, status string, ids []string) error {
	if !validTaskStatus[status] || len(ids) != 1 || ids[0] == "" {
		return errors.New("旧版接口仅支持单任务切换状态，请更新客户端后重新拖动")
	}
	task, err := s.taskRow(ids[0])
	if err != nil {
		return err
	}
	if task.ProjectID != projectID {
		return ErrNotFound
	}
	if task.Status == status {
		return nil
	}
	_, err = s.positionTask(context.Background(), projectID, taskPositionRequest{
		ID: task.ID, UpdatedAt: task.UpdatedAt, From: task.Status, To: status,
	})
	return err
}

// SetTaskReminded 按 id（任务标识）和 at（已提醒时间）更新本机水位，返回单条写入错误，回收后忽略迟到回执。
func (s *Store) SetTaskReminded(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE projects_tasks SET reminded_at=? WHERE recycled_at IS NULL AND id=?`, at.UTC(), id)
	return err
}

// LinkTaskCommit 将 c（TaskCommit，提交信息）关联到 taskID（string，稳定任务标识）。
// 返回是否首次插入及数据库错误。唯一键使并发重复扫描幂等，单条写入无需额外事务。
// 旧记录的 Closes 仅用于历史展示；新扫描只写本机缓存，不改任务或登记同步。
func (s *Store) LinkTaskCommit(taskID string, c TaskCommit) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO projects_task_commits (task_id, sha, subject, author, at, closes)
		VALUES (?, ?, ?, ?, ?, 0) ON CONFLICT(task_id, sha) DO NOTHING`,
		taskID, c.SHA, c.Subject, c.Author, c.At.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// SyncUpsertMilestone 合入 m（Milestone，远端里程碑），不登记出站。
// 返回父项目缺失或数据库错误。单次写入由外键约束防止并发删除留下孤儿。
func (s *Store) SyncUpsertMilestone(m Milestone) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = upsertMilestone(tx, m); err != nil {
		return err
	}
	return tx.Commit()
}

// upsertMilestone 使用 db（projectSyncDB，连接或恢复事务）校验并保存 m（Milestone）。
// 返回 error，父项目不存在时为 ErrNotFound。恢复时查询与写入均复用调用方事务。
func upsertMilestone(db projectSyncDB, m Milestone) error {
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE id=?`, m.ProjectID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	now := time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	raw, err := lifecycleJSON(m.life)
	if err != nil {
		return err
	}
	_, err = db.Exec(`
		INSERT INTO projects_milestones (id, project_id, title, description, due_at, done, remind_minutes, sort_order, created_at, updated_at,lifecycle_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, title=excluded.title, description=excluded.description,
			due_at=excluded.due_at, done=excluded.done, remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			sort_order=excluded.sort_order, updated_at=excluded.updated_at,lifecycle_json=excluded.lifecycle_json,recycle_pending_at=NULL
	`, m.ID, m.ProjectID, m.Title, m.Description, timeArg(m.DueAt), m.Done, m.RemindMinutes, m.SortOrder, m.CreatedAt.UTC(), now, raw)
	return err
}

// SyncDeleteMilestone 接收 id（远端里程碑标识），返回关联校验与事务错误。
// 与本机删除共用事务边界。重复投递不重复发布事件，也不写入本机待办或出站。
func (s *Store) SyncDeleteMilestone(id string) error {
	return s.removeOwned("milestone", id, remoteRemoval)
}

// SyncUpsertTask 合入 t（Task，远端任务），返回是否修改传入编号与数据库错误。
// 离线编号碰撞可能同时更改两条记录，因此在同一事务中完成，不触发出站。
func (s *Store) SyncUpsertTask(t Task) (bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	renumbered, err := upsertTask(tx, t, false)
	if err != nil {
		return false, err
	}
	return renumbered, tx.Commit()
}

// upsertTask 在 tx（*sql.Tx）内校验并写入 t（Task），strict（bool）表示快照必须保留所有里程碑引用。
// 返回传入任务是否重新编号及 error。由调用方统一提交，禁止在恢复过程中开启嵌套事务。
func upsertTask(tx *sql.Tx, t Task, strict bool) (renumbered bool, err error) {
	if t.Status == "" {
		t.Status = TaskTodo
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}

	var projExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE id=?`, t.ProjectID).Scan(&projExists); err != nil {
		return false, err
	}
	if projExists == 0 {
		return false, ErrNotFound
	}

	// 增量合入可能遇到并发删除，沿用解绑规则。快照恢复遇到缺项应中止，不能静默丢失关联。
	if t.MilestoneID != "" {
		var mExists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM projects_milestones WHERE id=? AND project_id=?`, t.MilestoneID, t.ProjectID).Scan(&mExists); err != nil {
			return false, err
		}
		if strict && mExists == 0 {
			return false, errors.New("缺少所属里程碑")
		}
		// 带批次的任务可能先于所属里程碑到达。暂缓合入，不能让回收中的原始归属永久丢失。
		if mExists == 0 && t.life != nil {
			return false, ErrNotFound
		}
		if mExists == 0 {
			t.MilestoneID = ""
		}
	}

	// 离线创建可能分到同号，用稳定 ID 决定保留者，避免设备因合入顺序不同而选出不同结果。
	var otherID string
	err = tx.QueryRow(`SELECT id FROM projects_tasks WHERE project_id=? AND number=? AND id<>?`, t.ProjectID, t.Number, t.ID).Scan(&otherID)
	if err == nil && otherID != "" {
		var nextNum int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM projects_tasks WHERE project_id=?`, t.ProjectID).Scan(&nextNum); err != nil {
			return false, err
		}
		if t.ID < otherID {
			// 传入任务 ID 较小，先移动原任务再写入，以满足唯一约束。
			if _, err := tx.Exec(`UPDATE projects_tasks SET number=?, updated_at=? WHERE id=?`, nextNum, now, otherID); err != nil {
				return false, err
			}
		} else {
			// 原任务 ID 较小，只调整传入任务。
			t.Number = nextNum
			renumbered = true
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	raw, err := lifecycleJSON(t.life)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(`
		INSERT INTO projects_tasks (id, project_id, milestone_id, number, title, description, status, priority, due_at, all_day, remind_minutes, sort_order, closed_by_commit, created_at, updated_at, done_at,lifecycle_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, milestone_id=excluded.milestone_id, number=excluded.number,
			title=excluded.title, description=excluded.description, status=excluded.status,
			priority=excluded.priority, due_at=excluded.due_at, all_day=excluded.all_day,
			remind_minutes=excluded.remind_minutes,
			reminded_at=CASE WHEN due_at IS NOT excluded.due_at OR remind_minutes != excluded.remind_minutes THEN NULL ELSE reminded_at END,
			sort_order=excluded.sort_order, closed_by_commit=excluded.closed_by_commit,
			updated_at=excluded.updated_at, done_at=excluded.done_at,lifecycle_json=excluded.lifecycle_json,recycle_pending_at=NULL
	`, t.ID, t.ProjectID, nullID(t.MilestoneID), t.Number, t.Title, t.Description, t.Status, t.Priority,
		timeArg(t.DueAt), t.AllDay, t.RemindMinutes, t.SortOrder, t.ClosedByCommit, t.CreatedAt.UTC(), now, timeArg(t.DoneAt), raw)
	if err != nil {
		return false, err
	}
	return renumbered, nil
}

// SyncDeleteTask 接收 id（远端任务标识），返回关联校验与事务错误。
// 与本机删除共用事务边界。重复投递不重复发布事件，也不写入本机待办或出站。
func (s *Store) SyncDeleteTask(id string) error {
	return s.removeOwned("task", id, remoteRemoval)
}
