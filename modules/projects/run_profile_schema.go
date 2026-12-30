// 模块 v29 在独占迁移事务中创建运行配置的不可变版本，保留历史移除队列序号和项目清理基线。
package projects

// 配置与项目同属一个模块。禁止删除父项目时静默级联，清理必须逐条登记版本墓碑。
// 本机授权、变量值、输出与执行回执不进入此表。待登记标记仅供本机在出站失败后重试。
const runProfileSchema = `
CREATE TABLE projects_run_profiles(
 id TEXT PRIMARY KEY NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_items(id),
 profile_id TEXT NOT NULL,
 payload TEXT NOT NULL CHECK(json_valid(payload) AND json_extract(payload,'$.project_id') IS project_id AND json_extract(payload,'$.profile_id') IS profile_id),
 needs_outbox INTEGER NOT NULL DEFAULT 0 CHECK(needs_outbox IN(0,1))
);
CREATE INDEX projects_profiles_owner ON projects_run_profiles(project_id,profile_id,id);
-- 扩充受类型约束的两张账本。重建与回填处于同一事务，其他连接不会看到空账本。
CREATE TEMP TABLE profile_sequence AS SELECT seq FROM sqlite_sequence WHERE name='projects_pending_removals';
CREATE TEMP TABLE profile_pending AS SELECT * FROM projects_pending_removals;
DROP TABLE projects_pending_removals;
CREATE TABLE projects_pending_removals(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 entity_type TEXT NOT NULL CHECK(entity_type IN ('project','release_plan','task','milestone','requirement','iteration','run_profile')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 deleted INTEGER NOT NULL CHECK(deleted=1 OR (deleted=0 AND entity_type='task')),
 changed_at DATETIME NOT NULL,
 UNIQUE(entity_type,entity_id)
);
INSERT INTO projects_pending_removals SELECT * FROM profile_pending;
DELETE FROM sqlite_sequence WHERE name='projects_pending_removals';
INSERT INTO sqlite_sequence(name,seq) SELECT 'projects_pending_removals',seq FROM profile_sequence;
DROP TABLE profile_pending;
DROP TABLE profile_sequence;
CREATE TEMP TABLE profile_members AS SELECT * FROM projects_deleted_members;
DROP TABLE projects_deleted_members;
CREATE TABLE projects_deleted_members(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','release_plan','requirement','iteration','run_profile')),
 entity_id TEXT NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_project_deletions(project_id),
 PRIMARY KEY(entity_type,entity_id)
);
INSERT INTO projects_deleted_members SELECT * FROM profile_members;
DROP TABLE profile_members;
CREATE INDEX idx_projects_deleted_members_parent ON projects_deleted_members(project_id);
CREATE TRIGGER projects_block_live_member BEFORE INSERT ON projects_deleted_members
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id))
 OR (NEW.entity_type='requirement' AND EXISTS(SELECT 1 FROM projects_requirements WHERE id=NEW.entity_id))
 OR (NEW.entity_type='iteration' AND EXISTS(SELECT 1 FROM projects_iterations WHERE id=NEW.entity_id))
 OR (NEW.entity_type='run_profile' AND EXISTS(SELECT 1 FROM projects_run_profiles WHERE id=NEW.entity_id))
 OR (NEW.entity_type='release_plan' AND EXISTS(SELECT 1 FROM projects_release_plans WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'项目删除基线包含仍在使用的子项');
END;
CREATE TRIGGER projects_restore_run_profile AFTER INSERT ON projects_run_profiles BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='run_profile' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_block_deleted_profile BEFORE INSERT ON projects_run_profiles
 WHEN EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='run_profile' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此运行配置版本已永久清理');
END;`
