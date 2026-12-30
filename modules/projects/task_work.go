// 任务明细的存储、父级校验和完成授权。任务和检查项使用同一事务、同步身份和恢复入口。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/board"
)

// 模块升级由内核串行持有事务。父级是弱引用，避免回收、乱序同步或单项恢复触发物理级联。
// 生成列只索引归属，不单独维护版本，父任务改名或回收时不需要批量改写子任务。
const taskWorkSchema = `
ALTER TABLE projects_tasks ADD COLUMN work_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(work_json) AND json_type(work_json)='object');
ALTER TABLE projects_tasks ADD COLUMN parent_task_id TEXT GENERATED ALWAYS AS (json_extract(work_json,'$.parent_task_id')) VIRTUAL;
CREATE INDEX projects_task_children ON projects_tasks(parent_task_id,project_id,id) WHERE parent_task_id IS NOT NULL;`

// details 无参数，返回工作信息或旧任务对应的空值，无异常。调用者只读，修改集合需先构造独立副本。
func (t Task) details() board.Work {
	if t.Work == nil {
		return board.Work{}
	}
	return *t.Work
}

// decodeWork 接收 raw（数据库保存的 JSON），返回结构或版本错误。拒绝损坏的子项，避免空集合覆盖备份。
func (t *Task) decodeWork(raw string) error {
	var work board.Work
	if err := decodePortable(json.RawMessage(raw), &work); err != nil {
		return errors.New("任务计划明细无效")
	}
	if err := work.Validate(t.ID); err != nil {
		return err
	}
	if !work.Empty() {
		t.Work = &work
	}
	return nil
}

// encodeWork 无参数，返回可持久化明细或校验和编码错误。授权清单只针对本次请求，绝不进入同步或备份。
func (t Task) encodeWork() (string, error) {
	work := t.details()
	if err := work.Validate(t.ID); err != nil {
		return "", err
	}
	raw, err := json.Marshal(work)
	return string(raw), err
}

// validateParent 接收 tx（当前任务事务）、project、id、parent（项目、自身和目标标识），返回读取或层级错误。
// 仅在新建或改变关系时调用。回收的子项仍占用层级，不能通过回收后重新挂接、再恢复来制造第三层。
func validateParent(tx *sql.Tx, project, id, parent string) error {
	if parent == "" {
		return nil
	}
	var available, nested, children bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_live_tasks WHERE project_id=?1 AND id=?2),
 EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=?1 AND id=?2 AND parent_task_id IS NOT NULL),
 EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=?1 AND parent_task_id=?3)`, project, parent, id).Scan(&available, &nested, &children)
	if err != nil {
		return err
	}
	return board.CheckParent(parent, id, available, nested, children)
}

// confirmTaskDone 接收 tx（状态变更事务）及 t（含本次检查项编辑和例外确认的目标任务），返回读取或确认错误。
// 不使用页面缓存。确认到写入期间一旦有其他连接改变子项，SQLite 不能将旧快照升级为写事务。
func confirmTaskDone(tx *sql.Tx, t Task) error {
	rows, err := tx.Query(`SELECT id,title,updated_at FROM projects_live_tasks WHERE project_id=? AND parent_task_id=? AND status<>'done' ORDER BY id`, t.ProjectID, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []board.Pending
	for rows.Next() {
		var item board.Pending
		var at time.Time
		if err = rows.Scan(&item.ID, &item.Text, &at); err != nil {
			return err
		}
		item.Kind = "task"
		item.Version = at.UTC().Format(time.RFC3339Nano)
		pending = append(pending, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return t.details().Checks.Confirm(pending, t.ConfirmUnfinished)
}

// prepareTaskWork 接收 tx（本次写事务）、layout（项目列定义）、t（即将保存的任务）和 prior（可选原版本），返回规范明细或并发、层级与确认错误。
// 已完成任务的普通编辑不触发重复确认。拖动与快捷操作进入完成列时同样受保护。
func prepareTaskWork(tx *sql.Tx, layout board.Layout, t Task, prior *Task) (string, error) {
	// 只验证新增归属，允许既有历史项、回收项和乱序弱引用继续编辑。
	if id := t.details().IterationID; id != "" && (prior == nil || prior.details().IterationID != id) {
		if err := requireOpenIteration(tx, t.ProjectID, id); err != nil {
			return "", err
		}
	}
	parent := t.details().ParentID
	if prior == nil || parent != prior.details().ParentID {
		if err := validateParent(tx, t.ProjectID, t.ID, parent); err != nil {
			return "", err
		}
	}
	// 取消没有交付成果，不应要求确认子项完成或人工越过前置条件。子任务仍各自独立。
	if t.EndReason == "" && t.Status == TaskDone && (prior == nil || prior.Status != TaskDone) {
		if err := confirmTaskDone(tx, t); err != nil {
			return "", err
		}
	}
	var previous board.Constraints
	var from board.Column
	var status, reason string
	if prior != nil {
		previous = prior.details().Constraints
		status = prior.Status
		from = layout.Resolve(prior.ColumnID, status)
	}
	if t.DependencyEdit != nil {
		reason = t.DependencyEdit.Reason
	}
	to := layout.Resolve(t.ColumnID, t.Status)
	return encodeTransition(tx, t, previous, from, to, t.EndReason == "" && board.Advances(from, to, status, t.Status), reason)
}

// prepareWorkResolution 接收 tx（冲突决议事务）、current（当前任务）及 selected（已选择的候选），返回关系或版本错误。
// 决议只覆盖同版本的争议项，保留预览之后新增或版本更高的子项。选择不同内容必须推进版本，防止再次产生相同冲突。
func prepareWorkResolution(tx *sql.Tx, current, selected *planVersion) error {
	if selected.task.ParentID != current.task.ParentID {
		if err := validateParent(tx, current.project, current.id, selected.task.ParentID); err != nil {
			return err
		}
	}
	_, desired, _ := current.task.Checks.Merge(selected.task.Checks)
	checks, err := current.task.Checks.Reapply(desired)
	if err != nil {
		return err
	}
	selected.task.Checks = checks
	if selected.task.Issue == nil {
		selected.task.IssueLabels = current.task.IssueLabels
	}
	selected.task.Issue = current.task.Issue.Merge(selected.task.Issue)
	selected.task.PreviousNumbers = current.task.PreviousNumbers.Merge(selected.task.PreviousNumbers)
	selected.task.Deliveries = current.task.Deliveries.Merge(selected.task.Deliveries)
	selected.task.Development = current.task.Development.Merge(selected.task.Development)
	selected.task.Requires = current.task.Requires.Merge(selected.task.Requires)
	selected.task.History, err = current.task.History.Merge(selected.task.History)
	if err != nil {
		return err
	}
	return nil
}

// validateRestoredHierarchy 接收 tx（恢复写事务）和 id（本次还原的任务），返回归属、层级或读取错误。
// 检查自身、上游与已有下游。允许弱引用暂时缺失或已回收，不允许把已有子任务再次设为父项。
func validateRestoredHierarchy(tx *sql.Tx, id string) error {
	var invalid bool
	err := tx.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM projects_tasks t JOIN projects_tasks p ON p.id=t.parent_task_id
 WHERE t.id=?1 AND (p.project_id<>t.project_id OR p.parent_task_id IS NOT NULL))
 OR EXISTS(
 SELECT 1 FROM projects_tasks p JOIN projects_tasks t ON t.parent_task_id=p.id
 WHERE p.id=?1 AND (p.project_id<>t.project_id OR p.parent_task_id IS NOT NULL))
 OR EXISTS(
 SELECT 1 FROM projects_tasks t JOIN projects_iterations i ON i.id=t.iteration_id
 WHERE t.id=?1 AND i.project_id<>t.project_id)`, id).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return errors.New("恢复后任务关系跨项目或超过一级子任务")
	}
	return nil
}
