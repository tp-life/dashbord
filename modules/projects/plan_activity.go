// 本机计划活动随原操作原子提交。事件属于设备活动流水，排除在项目同步、快照及模块备份之外。
package projects

import (
	"database/sql"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/google/uuid"
)

// v36 由内核独占迁移事务执行。只关联项目模块自己的任务或里程碑，物理清理时删除流水，回收时由可见视图隐藏。
// 迭代只保留当时稳定标识，关闭和清理不级联到任务。旧库没有可信历史，迁移不得补造事件。
const planActivitySchema = `
CREATE TABLE projects_plan_activity(
 id TEXT PRIMARY KEY NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
 task_id TEXT REFERENCES projects_tasks(id) ON DELETE CASCADE,
 milestone_id TEXT REFERENCES projects_milestones(id) ON DELETE CASCADE,
 previous_iteration TEXT NOT NULL DEFAULT '',
 current_iteration TEXT NOT NULL DEFAULT '',
 summary TEXT NOT NULL CHECK(length(summary)>0),
 risk_delta INTEGER NOT NULL DEFAULT 0 CHECK(risk_delta IN (-1,0,1)),
 at DATETIME NOT NULL,
 CHECK((task_id IS NULL)<>(milestone_id IS NULL))
);
CREATE INDEX projects_plan_activity_time ON projects_plan_activity(at DESC,project_id,id);
CREATE INDEX projects_plan_activity_owner ON projects_plan_activity(project_id,at DESC,id);
CREATE INDEX projects_plan_activity_tasks ON projects_plan_activity(task_id,at) WHERE task_id IS NOT NULL;
CREATE INDEX projects_plan_activity_milestones ON projects_plan_activity(milestone_id) WHERE milestone_id IS NOT NULL;`

// observedTask 接收 task（已校验任务），返回领域比较需要的状态，无错误。不能把整份任务明细序列化进设备历史。
func observedTask(task Task) board.TaskState {
	work := task.details()
	return board.TaskState{Status: task.Status, EndReason: task.EndReason, Iteration: work.IterationID, Blocked: work.Blocked, Waiting: work.Waiting}
}

// recordPlanChange 接收 tx（业务写事务）、project、task、milestone（归属及互斥的目标标识）、
// previous、current（前后迭代标识）、at（原操作时间）和 change（领域变更）。返回插入错误，无变化直接成功。
// 所有重放检查都在调用前完成。若正文或出站登记回滚，活动一同回滚，避免在刷新通知、远端合入或恢复时重复记账。
func recordPlanChange(tx *sql.Tx, project, task, milestone, previous, current string, at time.Time, change board.PlanChange) error {
	if change.Summary == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO projects_plan_activity
 (id,project_id,task_id,milestone_id,previous_iteration,current_iteration,summary,risk_delta,at)
 VALUES(?,?,?,?,?,?,?,?,?)`, uuid.NewString(), project, nullID(task), nullID(milestone), previous, current, change.Summary, change.Risk, at.UTC())
	return err
}
