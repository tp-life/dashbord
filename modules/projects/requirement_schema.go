// 需求及其任务关联归项目模块独占。同步按需求稳定标识导出，索引和待登记水位仅在本机维护。
package projects

// 迁移由内核事务串行执行。子项必须先经过项目清理预检并显式删除，父项不能通过级联绕过账本。
// 关联保留在需求正文中，不设置任务外键，允许乱序同步、单项还原和暂时不可见的任务。
const requirementSchema = `
CREATE TABLE projects_requirements(
 id TEXT NOT NULL PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects_items(id),
 title TEXT NOT NULL,
 background TEXT NOT NULL,
 proposal TEXT NOT NULL,
 criteria TEXT NOT NULL,
 conclusion TEXT NOT NULL,
 links_json TEXT NOT NULL CHECK(json_valid(links_json) AND json_type(links_json)='object'),
 lifecycle_json TEXT NOT NULL DEFAULT '',
 updated_at DATETIME NOT NULL,
 recycle_pending_at DATETIME,
 recycled_at TEXT GENERATED ALWAYS AS (json_extract(NULLIF(lifecycle_json,''),'$.recycled_at')) VIRTUAL
);
CREATE INDEX projects_requirements_project ON projects_requirements(project_id,updated_at DESC,id);
CREATE INDEX projects_requirements_pending ON projects_requirements(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
CREATE TRIGGER projects_requirement_visibility AFTER UPDATE OF lifecycle_json ON projects_items
 WHEN (OLD.recycled_at IS NULL)<>(NEW.recycled_at IS NULL) BEGIN
 UPDATE projects_requirements SET updated_at=NEW.updated_at WHERE project_id=NEW.id;
END;

-- 三张协议表有类型约束。保留已有登记序号、已发出的最高序号以及全部清理凭证。
-- 临时副本和原表重建在同一事务中完成，其他连接不会看到缺表状态。原有外部触发器继续按原表名工作。
CREATE TEMP TABLE requirements_sequence AS SELECT seq FROM sqlite_sequence WHERE name='projects_pending_removals';
CREATE TEMP TABLE requirements_pending AS SELECT * FROM projects_pending_removals;
DROP TABLE projects_pending_removals;
CREATE TABLE projects_pending_removals(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 entity_type TEXT NOT NULL CHECK(entity_type IN ('project','release_plan','task','milestone','requirement')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 deleted INTEGER NOT NULL CHECK(deleted=1 OR (deleted=0 AND entity_type='task')),
 changed_at DATETIME NOT NULL,
 UNIQUE(entity_type,entity_id)
);
INSERT INTO projects_pending_removals SELECT * FROM requirements_pending;
DELETE FROM sqlite_sequence WHERE name='projects_pending_removals';
INSERT INTO sqlite_sequence(name,seq) SELECT 'projects_pending_removals',seq FROM requirements_sequence;
DROP TABLE requirements_pending;
DROP TABLE requirements_sequence;
CREATE TRIGGER projects_restore_requirement AFTER INSERT ON projects_requirements BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='requirement' AND entity_id=NEW.id;
END;

CREATE TEMP TABLE requirements_proofs AS SELECT * FROM projects_plan_deletions;
DROP TABLE projects_plan_deletions;
CREATE TABLE projects_plan_deletions(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','requirement')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 proof TEXT NOT NULL CHECK(json_valid(proof) AND json_extract(proof,'$.entity_id') IS entity_id
   AND json_extract(proof,'$.entity_type') IS entity_type),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_plan_deletions SELECT * FROM requirements_proofs;
DROP TABLE requirements_proofs;
CREATE TRIGGER projects_block_live_proof BEFORE INSERT ON projects_plan_deletions
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'计划记录与删除基线冲突');
END;

CREATE TEMP TABLE requirements_members AS SELECT * FROM projects_deleted_members;
DROP TABLE projects_deleted_members;
CREATE TABLE projects_deleted_members(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','release_plan','requirement')),
 entity_id TEXT NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_project_deletions(project_id),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_deleted_members SELECT * FROM requirements_members;
DROP TABLE requirements_members;
CREATE INDEX idx_projects_deleted_members_parent ON projects_deleted_members(project_id);
CREATE TRIGGER projects_block_live_member BEFORE INSERT ON projects_deleted_members
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='release_plan' AND EXISTS(SELECT 1 FROM projects_release_plans WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'项目删除基线包含仍在使用的子项');
END;
CREATE TRIGGER projects_block_deleted_requirement BEFORE INSERT ON projects_requirements
 WHEN EXISTS(SELECT 1 FROM projects_plan_deletions WHERE entity_type='requirement' AND entity_id=NEW.id)
 OR EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='requirement' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此需求已永久清理');
END;`
