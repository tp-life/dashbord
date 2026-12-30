// 项目模块 v30 在同一迁移事务中增加便携工作流与仅本机可用的执行检查点。
package projects

// 工作流绑定所属项目，引用的同组配置可能尚未到达，不以外键阻止离线合入。
// 检查点只记录状态、摘要及本机进程标识。永久清理所属项目时一并删除，不参与模块恢复或同步。
const workflowSchema = `
CREATE TABLE projects_workflows(
 id TEXT NOT NULL PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects_items(id),
 workflow_id TEXT NOT NULL,
 payload TEXT NOT NULL CHECK(json_valid(payload) AND json_extract(payload,'$.project_id') IS project_id AND json_extract(payload,'$.workflow_id') IS workflow_id),
 needs_outbox INTEGER NOT NULL DEFAULT 0 CHECK(needs_outbox IN(0,1))
);
CREATE INDEX projects_workflows_owner ON projects_workflows(project_id,workflow_id,id);
CREATE TABLE projects_workflow_runs(
 id TEXT NOT NULL PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
 workflow_id TEXT NOT NULL,
 state TEXT NOT NULL,
 payload TEXT NOT NULL CHECK(json_valid(payload)),
 updated_at DATETIME NOT NULL
);
CREATE INDEX projects_flow_history ON projects_workflow_runs(project_id,updated_at DESC);
-- 只扩充清理协议的允许类型，保留旧序号、挂起墓碑和所有项目批次。
CREATE TEMP TABLE flow_sequence AS SELECT seq FROM sqlite_sequence WHERE name='projects_pending_removals';
CREATE TEMP TABLE flow_pending AS SELECT * FROM projects_pending_removals;
DROP TABLE projects_pending_removals;
CREATE TABLE projects_pending_removals(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 entity_type TEXT NOT NULL CHECK(entity_type IN ('project','release_plan','task','milestone','requirement','iteration','run_profile','workflow')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 deleted INTEGER NOT NULL CHECK(deleted=1 OR (deleted=0 AND entity_type='task')),
 changed_at DATETIME NOT NULL,
 UNIQUE(entity_type,entity_id)
);
INSERT INTO projects_pending_removals SELECT * FROM flow_pending;
DELETE FROM sqlite_sequence WHERE name='projects_pending_removals';
INSERT INTO sqlite_sequence(name,seq) SELECT 'projects_pending_removals',seq FROM flow_sequence;
DROP TABLE flow_pending;
DROP TABLE flow_sequence;
CREATE TEMP TABLE flow_members AS SELECT * FROM projects_deleted_members;
DROP TABLE projects_deleted_members;
CREATE TABLE projects_deleted_members(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','release_plan','requirement','iteration','run_profile','workflow')),
 entity_id TEXT NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_project_deletions(project_id),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_deleted_members SELECT * FROM flow_members;
DROP TABLE flow_members;
CREATE INDEX idx_projects_deleted_members_parent ON projects_deleted_members(project_id);
CREATE TRIGGER projects_block_live_member BEFORE INSERT ON projects_deleted_members
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='iteration' AND EXISTS(SELECT 1 FROM projects_iterations WHERE id=NEW.entity_id))
 OR (NEW.entity_type='run_profile' AND EXISTS(SELECT 1 FROM projects_run_profiles WHERE id=NEW.entity_id))
 OR (NEW.entity_type='workflow' AND EXISTS(SELECT 1 FROM projects_workflows WHERE id=NEW.entity_id))
 OR (NEW.entity_type='release_plan' AND EXISTS(SELECT 1 FROM projects_release_plans WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'项目删除基线包含仍在使用的子项');
END;
CREATE TRIGGER projects_restore_workflow AFTER INSERT ON projects_workflows BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='workflow' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_block_deleted_workflow BEFORE INSERT ON projects_workflows
 WHEN EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='workflow' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此工作流版本已永久清理');
END;`
