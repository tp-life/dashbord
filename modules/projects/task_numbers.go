// 编号分配与碰撞处理始终使用任务已有的写事务。展示号不能单独授权交付，永久清理不释放旧号。
package projects

import (
	"database/sql"
	"errors"
	"time"

	"dashbord/modules/projects/domain/tasknumber"
)

// 编号索引只加速查询，不承担同步身份。正常任务没有改号历史，部分索引避开对每条提交扫描整个项目。
const taskNumberSchema = `
CREATE INDEX projects_retired_task_numbers ON projects_plan_deletions(
 json_extract(proof,'$.project_id'),json_extract(proof,'$.task_numbers[#-1]')) WHERE entity_type='task';
CREATE INDEX projects_previous_task_numbers ON projects_tasks(
 project_id,json_extract(work_json,'$.previous_numbers[#-1]')) WHERE json_type(work_json,'$.previous_numbers')='array';`

// nextTaskNumber 接收 tx（现有写事务）和 project（项目标识），返回可分配的新号或数据库、整数越界错误。
// 三个编号上界与随后的写入共享快照。并发写冲突交给 SQLite 和唯一约束裁决，不在旧快照上重试。
func nextTaskNumber(tx *sql.Tx, project string) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT max(
 COALESCE((SELECT MAX(number) FROM projects_tasks WHERE project_id=?1),0),
 COALESCE((SELECT MAX(json_extract(work_json,'$.previous_numbers[#-1]')) FROM projects_tasks
 WHERE project_id=?1 AND json_type(work_json,'$.previous_numbers')='array'),0),
 COALESCE((SELECT MAX(json_extract(proof,'$.task_numbers[#-1]')) FROM projects_plan_deletions
 WHERE entity_type='task' AND json_extract(proof,'$.project_id')=?1),0))+1`, project).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, tasknumber.History{n}.Validate()
}

// uniqueTaskNumber 用于读候选和实际写扫描缓存，两次均拒绝有历史歧义的编号。
// 参数 ?1、?2 分别是项目与编号。即使另一方已回收或清理，也不能把它的旧提交交给当前占号者。
const uniqueTaskNumber = `SELECT t.id FROM projects_live_tasks t WHERE t.project_id=?1 AND t.number=?2
 AND NOT EXISTS(SELECT 1 FROM projects_tasks h JOIN json_each(h.work_json,'$.previous_numbers') n
 WHERE h.project_id=?1 AND json_type(h.work_json,'$.previous_numbers')='array' AND h.id<>t.id AND n.value=?2)
 AND NOT EXISTS(SELECT 1 FROM projects_plan_deletions d JOIN json_each(d.proof,'$.task_numbers') r
 WHERE d.entity_type='task' AND json_extract(d.proof,'$.project_id')=?1 AND r.value=?2)`

// reserveTaskNumber 接收 tx（同步或恢复事务）、t（待写任务）、now（变更时刻）和 current（同一事务中已读的原任务，可空）。
// 返回来项是否改号及读取或冲突错误。先合并同一任务的已知历史，再按稳定标识处理不同任务碰撞。
func reserveTaskNumber(tx *sql.Tx, t *Task, now time.Time, current *Task) (bool, error) {
	requested := t.Number
	if err := (tasknumber.History{requested}).Validate(); err != nil {
		return false, err
	}
	if current == nil {
		// 直接恢复和没有已知旧行的同步都按主键确认。不能用事务外的缓存推断任务不存在。
		row, err := scanTask(tx.QueryRow(taskSelect(true)+" WHERE id=?", t.ID))
		if err == nil {
			current = &row
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	work := t.details()
	if current != nil {
		if current.ID != t.ID || current.ProjectID != t.ProjectID {
			return false, errTaskConflict
		}
		work.PreviousNumbers = work.PreviousNumbers.Merge(current.details().PreviousNumbers)
		if current.Number != requested {
			// 只允许向更高号迁移，保留较小编号及其来源。重放当前设备已经处理过的重号时保持已有编号。
			work.PreviousNumbers = work.PreviousNumbers.Merge(tasknumber.History{min(current.Number, requested)})
			t.Number = max(current.Number, requested)
		}
		// 当前事务已确认此编号属于同一任务，项目与编号的唯一约束覆盖回收项。
		// 同号更新和旧号重放都无需再次查找占用者。并发变更由事务升级和写入约束裁决，不在旧快照重试。
		if t.Number == current.Number {
			t.Work = &work
			return t.Number != requested, nil
		}
	}
	other, err := scanTask(tx.QueryRow(taskSelect(true)+" WHERE project_id=? AND number=? AND id<>?", t.ProjectID, t.Number, t.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil {
		next, err := nextTaskNumber(tx, t.ProjectID)
		if err != nil {
			return false, err
		}
		// 发现歧义前可能已按旧号建立本机候选。只清可再生的扫描结果，人工确认的引用和历史关闭记录保留。
		if _, err = tx.Exec("DELETE FROM projects_task_commits WHERE task_id IN (?,?) AND closes=0", t.ID, other.ID); err != nil {
			return false, err
		}
		if t.ID < other.ID {
			// 同步写入不登记本机出站。两端都按 ID 选择保留者，先让出唯一索引位置，再由调用者写入来项。
			previous := other.details()
			previous.PreviousNumbers = previous.PreviousNumbers.Merge(tasknumber.History{other.Number})
			other.Work = &previous
			raw, err := other.encodeWork()
			if err != nil {
				return false, err
			}
			if _, err = tx.Exec("UPDATE projects_tasks SET number=?,work_json=?,updated_at=? WHERE id=?", next, raw, now, other.ID); err != nil {
				return false, err
			}
		} else {
			work.PreviousNumbers = work.PreviousNumbers.Merge(tasknumber.History{t.Number})
			t.Number = next
		}
	}
	t.Work = &work
	return t.Number != requested, nil
}

// linkScannedCommit 接收 project（项目标识）、number（消息编号）、id（之前读取的任务）和 c（本机提交），返回是否新增及数据库错误。
// 单条条件写入在相同快照中再次判定归属，防止查询和缓存写入之间的回收、改号或碰撞将提交挂错任务。
func (s *Store) linkScannedCommit(project string, number int, id string, c TaskCommit) (bool, error) {
	result, err := s.db.Exec(`INSERT INTO projects_task_commits(task_id,sha,subject,author,at,closes)
 SELECT ?3,?4,?5,?6,?7,0 WHERE ?3=(`+uniqueTaskNumber+`) ON CONFLICT(task_id,sha) DO NOTHING`,
		project, number, id, c.SHA, c.Subject, c.Author, c.At.UTC())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
