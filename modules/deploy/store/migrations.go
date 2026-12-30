// 部署主库迁移由模块独占。历史表沿用原名，本机登记进度不属于设备间可携带的业务数据。
package deploystore

import "github.com/tp-life/workbench/module"

// Migrations 无参数，返回按版本排列的部署迁移，不执行数据库操作且无错误。
// 内核在注册时按版本事务串行执行。已有旗舰库从冻结的第一版继续升级。
func Migrations() []module.Migration {
	return []module.Migration{{
		Version:      1,
		LegacyTables: []string{"hosts", "host_local_overrides", "artifacts", "deployments", "releases", "init_scripts"},
		UpSQL: `
CREATE TABLE IF NOT EXISTS hosts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '默认分组',
	host TEXT NOT NULL,
	port INTEGER NOT NULL DEFAULT 22,
	username TEXT NOT NULL,
	auth_type TEXT NOT NULL DEFAULT 'password',
	password_enc TEXT NOT NULL DEFAULT '',
	key_path TEXT NOT NULL DEFAULT '',
	key_content_enc TEXT NOT NULL DEFAULT '',
	sudo_password_enc TEXT NOT NULL DEFAULT '',
	use_ssh_pass_for_sudo INTEGER NOT NULL DEFAULT 1,
	jump_host_id TEXT NOT NULL DEFAULT '',
	host_key_fp TEXT NOT NULL DEFAULT '',
	os_info TEXT NOT NULL DEFAULT '',
	os_family TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT 'amd64',
	last_boot_time TEXT NOT NULL DEFAULT '',
	previous_boot_time TEXT NOT NULL DEFAULT '',
	rebooted_recently INTEGER NOT NULL DEFAULT 0,
	uptime_text TEXT NOT NULL DEFAULT '',
	cpu_usage REAL NOT NULL DEFAULT 0,
	mem_usage REAL NOT NULL DEFAULT 0,
	disk_usage REAL NOT NULL DEFAULT 0,
	installed_tools_json TEXT NOT NULL DEFAULT '{}',
	components_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'unknown',
	last_error TEXT NOT NULL DEFAULT '',
	last_checked_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	via_proxy INTEGER NOT NULL DEFAULT 0,
	tailscale_ips TEXT NOT NULL DEFAULT '',
	ssh_key_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS host_local_overrides (
	host_id        TEXT PRIMARY KEY,
	local_key_path TEXT NOT NULL DEFAULT '',
	updated_at     DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS artifacts (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	version TEXT NOT NULL,
	arch TEXT NOT NULL DEFAULT 'any',
	source_type TEXT NOT NULL DEFAULT 'build',
	file_path TEXT NOT NULL,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	git_commit TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS deployments (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	instance_name TEXT NOT NULL DEFAULT '',
	remote_dir TEXT NOT NULL,
	process_mode TEXT NOT NULL DEFAULT 'systemd',
	service_name TEXT NOT NULL DEFAULT '',
	exec_start TEXT NOT NULL DEFAULT '',
	run_user TEXT NOT NULL DEFAULT '',
	auto_start INTEGER NOT NULL DEFAULT 1,
	env_vars_json TEXT NOT NULL DEFAULT '[]',
	config_files_json TEXT NOT NULL DEFAULT '[]',
	shared_dirs_json TEXT NOT NULL DEFAULT '[]',
	shared_paths_json TEXT NOT NULL DEFAULT '[]',
	docker_config_json TEXT NOT NULL DEFAULT '{}',
	legacy_check_cmd TEXT NOT NULL DEFAULT '',
	legacy_start_cmd TEXT NOT NULL DEFAULT '',
	legacy_stop_cmd TEXT NOT NULL DEFAULT '',
	legacy_log_path TEXT NOT NULL DEFAULT '',
	health_check_type TEXT NOT NULL DEFAULT 'none',
	health_check_target TEXT NOT NULL DEFAULT '',
	health_check_timeout INTEGER NOT NULL DEFAULT 15,
	caddy_enabled INTEGER NOT NULL DEFAULT 0,
	caddy_config_json TEXT NOT NULL DEFAULT '{}',
	local_service_id TEXT NOT NULL DEFAULT '',
	current_release TEXT NOT NULL DEFAULT '',
	runtime_status TEXT NOT NULL DEFAULT 'unknown',
	last_status_msg TEXT NOT NULL DEFAULT '',
	last_deployed_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS releases (
	id TEXT PRIMARY KEY,
	deployment_id TEXT NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
	artifact_id TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL,
	action TEXT NOT NULL DEFAULT 'deploy',
	status TEXT NOT NULL DEFAULT 'running',
	log_output TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE TABLE IF NOT EXISTS init_scripts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'custom',
	script TEXT NOT NULL,
	platforms TEXT NOT NULL DEFAULT '',
	pinned_to_host_menu INTEGER NOT NULL DEFAULT 0,
	exec_mode TEXT NOT NULL DEFAULT 'task',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
`,
	}, {
		Version: 2,
		// 业务删除与待办同时提交。内核账本另行写入，确认完成前禁止同标识插入，
		// 避免恢复或合入在检查之后抢先提交，再被旧墓碑遮蔽。两个数据通道允许使用相同标识。
		UpSQL: `
CREATE TABLE IF NOT EXISTS deploy_pending_removals (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    entity_type TEXT NOT NULL CHECK(entity_type IN ('host','deployment')),
    entity_id TEXT NOT NULL CHECK(length(entity_id)>0),
    changed_at DATETIME NOT NULL,
    UNIQUE(entity_type,entity_id)
);
CREATE TRIGGER deploy_guard_host_removal BEFORE INSERT ON hosts
WHEN EXISTS (SELECT 1 FROM deploy_pending_removals WHERE entity_type='host' AND entity_id=NEW.id)
BEGIN
    SELECT RAISE(ABORT,'机器删除尚未完成同步登记');
END;
CREATE TRIGGER deploy_guard_instance_removal BEFORE INSERT ON deployments
WHEN EXISTS (SELECT 1 FROM deploy_pending_removals WHERE entity_type='deployment' AND entity_id=NEW.id)
BEGIN
    SELECT RAISE(ABORT,'部署删除尚未完成同步登记');
END;
`,
	}, {
		Version: 3,
		// 时间只在远端实例的业务变更中设置。空值表示没有待登记操作，升级不能把旧库整表重新标脏。
		// 部分索引只覆盖短暂待办，便于每次合入和恢复时快速检查，登记完成后同步移出索引。
		UpSQL: `
ALTER TABLE deployments ADD COLUMN sync_pending_at DATETIME;
CREATE INDEX deploy_pending_writes ON deployments(sync_pending_at,id) WHERE sync_pending_at IS NOT NULL;
`,
	}, {
		Version: 4,
		// 回执是当前设备对一次交付意图的防重记录，不跟随实例级联删除。
		// 只保留参数摘要和状态，不能从本表还原发布命令，也不进入同步和整机备份。
		UpSQL: `
CREATE TABLE IF NOT EXISTS deploy_delivery_receipts (
    id TEXT PRIMARY KEY NOT NULL CHECK(length(id)=36),
    digest TEXT NOT NULL CHECK(length(digest)=64),
    kind TEXT NOT NULL CHECK(kind IN ('single','batch')),
    action TEXT NOT NULL CHECK(action IN ('deploy','config_sync','rollback')),
    status TEXT NOT NULL DEFAULT 'accepted' CHECK(status IN ('accepted','success','error','cancelled')),
    started_at DATETIME NOT NULL,
    finished_at DATETIME,
    CHECK((status='accepted')=(finished_at IS NULL))
);
`,
	}, {
		Version: 5,
		// 空值表示历史实例从未分配，空串表示用户主动解除。弱引用允许先收到实例，不能级联删除实例或误认生产。
		// 仅用户编辑过的默认项和新增环境落盘，待登记时间只用于本机崩溃补登，不随便携配置传输。
		UpSQL: `
CREATE TABLE deploy_environments (
 id TEXT PRIMARY KEY NOT NULL,
 project_id TEXT NOT NULL,
 name TEXT NOT NULL,
 risk TEXT NOT NULL CHECK(risk IN ('development','test','staging','production')),
 builtin TEXT NOT NULL DEFAULT '',
 sync_pending_at DATETIME
);
CREATE INDEX deploy_environments_project ON deploy_environments(project_id,id);
ALTER TABLE deployments ADD COLUMN environment_id TEXT;
`,
	}, {
		Version: 6,
		// 构建配置摘要随本机归档保留，不同步路径、命令、归档或清理引用。
		// 只有已确认版本的内容摘要随远端实例同步，换机后仍须取得并校验本机文件。
		UpSQL: `
ALTER TABLE artifacts ADD COLUMN build_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN current_artifact_sha256 TEXT NOT NULL DEFAULT '';
CREATE INDEX deploy_current_digest ON deployments(project_id,current_artifact_sha256);
CREATE INDEX deploy_artifact_release ON releases(artifact_id,status);
CREATE INDEX deploy_instance_release ON releases(deployment_id,status,started_at DESC);
CREATE INDEX deploy_artifact_path ON artifacts(file_path);
`,
	}, {
		Version: 7,
		// 仅本机执行流水保存加密配置。旧回执保持空值，不从当前草稿猜测历史配置。
		// 删除实例时按原有流水归属一并清理，不引入额外外键、同步实体或历史正文索引。
		UpSQL: `
ALTER TABLE releases ADD COLUMN config_snapshot_enc TEXT NOT NULL DEFAULT '';
CREATE INDEX deploy_config_versions ON releases(deployment_id,finished_at DESC,id DESC)
 WHERE status='success' AND action IN ('deploy','config_sync');
`,
	}, {
		Version: 8,
		// 仅索引本机失败和待核实回执，按结束时间限制扫描范围。沿用模块迁移事务，不新增同步实体。
		UpSQL: `
CREATE INDEX deploy_recent_incidents ON releases(finished_at,deployment_id,status)
 WHERE status IN ('failed','unverified');
`,
	}, {
		Version: 9,
		// 批次位置属于本机执行流水，随受理回执长期保留，不同步、不随模块备份或实例删除。
		// 旧任务没有位置证据，不能按现在的实例排序倒推。模块迁移事务串行增加计数及明细表。
		UpSQL: `
ALTER TABLE deploy_delivery_receipts ADD COLUMN slot_count INTEGER NOT NULL DEFAULT 0 CHECK(slot_count>=0);
-- 兼容旧版只识别四种任务状态的约束。单项无法确认时保留异常终态，同时单独标识目标结果未知。
ALTER TABLE deploy_delivery_receipts ADD COLUMN outcome_unknown INTEGER NOT NULL DEFAULT 0
    CHECK(outcome_unknown=0 OR (outcome_unknown=1 AND status='error' AND kind='single'));
CREATE TABLE deploy_delivery_slots (
    request_id TEXT NOT NULL REFERENCES deploy_delivery_receipts(id),
    wave INTEGER NOT NULL CHECK(wave>=1),
    position INTEGER NOT NULL CHECK(position BETWEEN 1 AND 4),
    state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','started','success','failed','unverified')),
    PRIMARY KEY(request_id,wave,position)
) WITHOUT ROWID;
`,
	}, {
		Version: 10,
		// 恢复核对属于本机执行流水，不进入同步、快照或整机模块备份。旧记录留空，不推断恢复结果。
		// 由模块迁移事务串行加列。后续与发布终态在同一个条件更新中提交，不存在独立的写入窗口。
		UpSQL: `ALTER TABLE releases ADD COLUMN recovery_report TEXT NOT NULL DEFAULT '';`,
	}}
}
