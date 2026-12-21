package deploystore

import "github.com/tp-life/dashbord/pkg/workbench/module"

// Migrations returns the standalone schema of the deploy records. The flagship keeps the legacy
// DDL and its incremental migrations in internal/store; the table names predate the module
// namespace rule and are declared as LegacyTables.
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
	}}
}
