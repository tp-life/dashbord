package remoteaccess

import "github.com/tp-life/workbench/module"

// Migrations 返回远程访问模块的独立数据库迁移定义。
// 遵循 AGENTS.md §3：全新模块从 v1 建表，不修改宿主旧 DDL、SchemaVersion 或 BuiltinLegacyModuleIDs。
// 可再生探测缓存留在内存，不落盘，避免污染同步库或产生额外清理负担。
func Migrations() []module.Migration {
	return []module.Migration{{
		Version: 1,
		UpSQL: `
CREATE TABLE IF NOT EXISTS remote_access_devices (
	id TEXT PRIMARY KEY,
	control_url TEXT NOT NULL,
	network_id TEXT NOT NULL DEFAULT '',
	account_scope TEXT NOT NULL DEFAULT '',
	target_kind TEXT NOT NULL DEFAULT 'node',
	target_key TEXT NOT NULL,
	alias TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	notes TEXT NOT NULL DEFAULT '',
	subnet_cidr TEXT NOT NULL DEFAULT '',
	os_hint TEXT NOT NULL DEFAULT '',
	version INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE(control_url, network_id, account_scope, target_kind, target_key)
);
CREATE INDEX IF NOT EXISTS idx_remote_access_devices_scope ON remote_access_devices(control_url, network_id, account_scope);

CREATE TABLE IF NOT EXISTS remote_access_profiles (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	purpose TEXT NOT NULL,
	protocol TEXT NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	domain TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 22,
	auth_type TEXT NOT NULL DEFAULT 'tailscale_ssh',
	host_ref_id TEXT NOT NULL DEFAULT '',
	ssh_key_ref_id TEXT NOT NULL DEFAULT '',
	open_mode TEXT NOT NULL DEFAULT 'embedded',
	use_tmux INTEGER NOT NULL DEFAULT 0,
	tmux_session_name TEXT NOT NULL DEFAULT '',
	read_only INTEGER NOT NULL DEFAULT 0,
	save_credential INTEGER NOT NULL DEFAULT 0,
	credential_sealed INTEGER NOT NULL DEFAULT 0,
	preferences_json TEXT NOT NULL DEFAULT '{}',
	version INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_remote_access_profiles_device ON remote_access_profiles(device_id, purpose);

CREATE TABLE IF NOT EXISTS remote_access_defaults (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL,
	purpose TEXT NOT NULL,
	profile_id TEXT NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE(device_id, purpose)
);

CREATE TABLE IF NOT EXISTS remote_access_groups (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'device',
	name TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	version INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS remote_access_members (
	id TEXT PRIMARY KEY,
	group_id TEXT NOT NULL,
	item_type TEXT NOT NULL,
	item_id TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL,
	UNIQUE(group_id, item_type, item_id)
);
CREATE INDEX IF NOT EXISTS idx_remote_access_members_group ON remote_access_members(group_id, sort_order);

CREATE TABLE IF NOT EXISTS remote_access_commands (
	id TEXT PRIMARY KEY,
	builtin_key TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '自定义',
	template TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	os_filter TEXT NOT NULL DEFAULT 'all',
	favorite INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	read_only INTEGER NOT NULL DEFAULT 0,
	sensitive INTEGER NOT NULL DEFAULT 0,
	placeholders_json TEXT NOT NULL DEFAULT '[]',
	version INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS remote_access_profile_secrets (
	profile_id TEXT PRIMARY KEY,
	credential_type TEXT NOT NULL DEFAULT '',
	secret_enc TEXT NOT NULL DEFAULT '',
	explicit_cleared INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

-- 以下为仅本机生效表，明确排除在多端同步与按模块备份之外：
-- ra_policy_local（本机中转授权/凭据开关/配额）、ra_trust_local（指纹与本机密钥路径覆盖）、
-- ra_gateway_local（本机或受管网关配置）、ra_history_local（连接审计流水）、ra_sync_pending（事务外发补偿队列）。
CREATE TABLE IF NOT EXISTS remote_access_policy_local (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	policy_json TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS remote_access_trust_local (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL,
	scope_key TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	fingerprint TEXT NOT NULL DEFAULT '',
	local_key_path_override TEXT NOT NULL DEFAULT '',
	verified_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE(device_id, scope_key, protocol, endpoint)
);

CREATE TABLE IF NOT EXISTS remote_access_gateway_local (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	addr TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '',
	managed INTEGER NOT NULL DEFAULT 0,
	version TEXT NOT NULL DEFAULT '',
	container_name TEXT NOT NULL DEFAULT '',
	idle_stop_minutes INTEGER NOT NULL DEFAULT 0,
	allow_virtual_drive INTEGER NOT NULL DEFAULT 0,
	tls_pin TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS remote_access_history_local (
	session_id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL DEFAULT '',
	device_name TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL,
	purpose TEXT NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	source_path TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	ended_at DATETIME,
	duration_sec INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT 'running',
	error_category TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_remote_access_history_ended ON remote_access_history_local(ended_at DESC, started_at DESC);

CREATE TABLE IF NOT EXISTS remote_access_sync_pending (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	entity_type TEXT NOT NULL,
	entity_id TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
`,
	}}
}
