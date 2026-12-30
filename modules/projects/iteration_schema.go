// 迭代和任务均由项目模块持有。历史归属不能因回收、离线乱序或单项还原而级联消失。
package projects

// v26 由模块迁移事务独占执行。迭代单独同步，任务的生成列只为按归属查询建立索引，不创建第二份数据源。
// 关闭决议随迭代保留。任务指向另一迭代后，恢复旧迭代只恢复其自身，不会覆盖任务当前归属。
const iterationSchema = `
CREATE TABLE projects_iterations(
 id TEXT NOT NULL PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects_items(id),
 title TEXT NOT NULL,
 cadence TEXT NOT NULL,
 start_date TEXT NOT NULL,
 end_date TEXT NOT NULL,
 ending_json TEXT CHECK(ending_json IS NULL OR (json_valid(ending_json) AND json_type(ending_json)='object')),
 lifecycle_json TEXT NOT NULL DEFAULT '',
 updated_at DATETIME NOT NULL,
 recycle_pending_at DATETIME,
 recycled_at TEXT GENERATED ALWAYS AS (json_extract(NULLIF(lifecycle_json,''),'$.recycled_at')) VIRTUAL
);
CREATE INDEX projects_iterations_project ON projects_iterations(project_id,start_date,id);
CREATE INDEX projects_iterations_pending ON projects_iterations(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
ALTER TABLE projects_tasks ADD COLUMN iteration_id TEXT GENERATED ALWAYS AS (json_extract(work_json,'$.iteration_id')) VIRTUAL;
CREATE INDEX projects_tasks_iteration ON projects_tasks(iteration_id,project_id,id) WHERE iteration_id IS NOT NULL;
CREATE TRIGGER projects_iteration_visibility AFTER UPDATE OF lifecycle_json ON projects_items
 WHEN (OLD.recycled_at IS NULL)<>(NEW.recycled_at IS NULL) BEGIN
 UPDATE projects_iterations SET updated_at=NEW.updated_at WHERE project_id=NEW.id;
END;
-- 三张协议表有类型约束。保留已有登记序号、已发出的最高序号以及全部清理凭证。
-- 临时副本和原表重建在同一事务中完成，其他连接不会看到缺表状态。原有外部触发器继续按原表名工作。
CREATE TEMP TABLE iterations_sequence AS SELECT seq FROM sqlite_sequence WHERE name='projects_pending_removals';
CREATE TEMP TABLE iterations_pending AS SELECT * FROM projects_pending_removals;
DROP TABLE projects_pending_removals;
CREATE TABLE projects_pending_removals(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 entity_type TEXT NOT NULL CHECK(entity_type IN ('project','release_plan','task','milestone','requirement','iteration')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 deleted INTEGER NOT NULL CHECK(deleted=1 OR (deleted=0 AND entity_type='task')),
 changed_at DATETIME NOT NULL,
 UNIQUE(entity_type,entity_id)
);
INSERT INTO projects_pending_removals SELECT * FROM iterations_pending;
DELETE FROM sqlite_sequence WHERE name='projects_pending_removals';
INSERT INTO sqlite_sequence(name,seq) SELECT 'projects_pending_removals',seq FROM iterations_sequence;
DROP TABLE iterations_pending;
DROP TABLE iterations_sequence;
CREATE TRIGGER projects_restore_iteration AFTER INSERT ON projects_iterations BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='iteration' AND entity_id=NEW.id;
END;

CREATE TEMP TABLE iterations_proofs AS SELECT * FROM projects_plan_deletions;
DROP TABLE projects_plan_deletions;
CREATE TABLE projects_plan_deletions(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','requirement','iteration')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 proof TEXT NOT NULL CHECK(json_valid(proof) AND json_extract(proof,'$.entity_id') IS entity_id
   AND json_extract(proof,'$.entity_type') IS entity_type),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_plan_deletions SELECT * FROM iterations_proofs;
DROP TABLE iterations_proofs;
CREATE TRIGGER projects_block_live_proof BEFORE INSERT ON projects_plan_deletions
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='iteration' AND EXISTS(SELECT 1 FROM projects_iterations WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'计划记录与删除基线冲突');
END;

CREATE TEMP TABLE iterations_members AS SELECT * FROM projects_deleted_members;
DROP TABLE projects_deleted_members;
CREATE TABLE projects_deleted_members(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','release_plan','requirement','iteration')),
 entity_id TEXT NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_project_deletions(project_id),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_deleted_members SELECT * FROM iterations_members;
DROP TABLE iterations_members;
CREATE INDEX idx_projects_deleted_members_parent ON projects_deleted_members(project_id);
CREATE TRIGGER projects_block_live_member BEFORE INSERT ON projects_deleted_members
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='iteration' AND EXISTS(SELECT 1 FROM projects_iterations WHERE id=NEW.entity_id))
 OR (NEW.entity_type='release_plan' AND EXISTS(SELECT 1 FROM projects_release_plans WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'项目删除基线包含仍在使用的子项');
END;
CREATE TRIGGER projects_block_deleted_iteration BEFORE INSERT ON projects_iterations
 WHEN EXISTS(SELECT 1 FROM projects_plan_deletions WHERE entity_type='iteration' AND entity_id=NEW.id)
 OR EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='iteration' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此迭代已永久清理');
END;`
