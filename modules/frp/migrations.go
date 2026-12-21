package frp

import "github.com/tp-life/dashbord/pkg/workbench/module"

// Migrations returns the standalone SQLite schema of the frp module. The flagship keeps the
// legacy DDL (with its incremental column migrations) in internal/store/frp.go.
func Migrations() []module.Migration {
	return []module.Migration{{
		Version: 1,
		UpSQL: `
CREATE TABLE IF NOT EXISTS frp_servers (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL UNIQUE,
	addr TEXT NOT NULL,
	bind_port INTEGER NOT NULL,
	subdomain_host TEXT NOT NULL DEFAULT '',
	vhost_http_port INTEGER NOT NULL DEFAULT 8080,
	allow_ports TEXT NOT NULL DEFAULT '',
	dashboard_port INTEGER NOT NULL DEFAULT 7500,
	dashboard_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	managed INTEGER NOT NULL DEFAULT 1,
	dashboard_addr TEXT NOT NULL DEFAULT '127.0.0.1',
	config_path TEXT NOT NULL DEFAULT '/etc/frp/frps.toml',
	service TEXT NOT NULL DEFAULT 'systemd:frps.service',
	options_json TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS frp_clients (
	id TEXT PRIMARY KEY,
	server_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	name TEXT NOT NULL,
	admin_port INTEGER NOT NULL DEFAULT 7400,
	admin_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	bin_path TEXT NOT NULL DEFAULT '',
	extra_toml TEXT NOT NULL DEFAULT '',
	options_json TEXT NOT NULL DEFAULT '',
	instance_key TEXT NOT NULL DEFAULT '',
	UNIQUE(host_id, server_id, name)
);
CREATE TABLE IF NOT EXISTS frp_proxies (
	id TEXT PRIMARY KEY,
	client_id TEXT NOT NULL,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	local_ip TEXT NOT NULL,
	local_port INTEGER NOT NULL,
	remote_port INTEGER NOT NULL DEFAULT 0,
	subdomain TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	secrets_enc TEXT NOT NULL DEFAULT '',
	target_id TEXT NOT NULL DEFAULT '',
	bind_port INTEGER NOT NULL DEFAULT 0,
	options_json TEXT NOT NULL DEFAULT '',
	fallback_to TEXT NOT NULL DEFAULT '',
	UNIQUE(client_id, name)
);
CREATE INDEX IF NOT EXISTS idx_frp_proxies_client ON frp_proxies(client_id);
`,
	}}
}
