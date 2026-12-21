package localsvc

import "github.com/tp-life/dashbord/pkg/workbench/module"

// Migrations returns the standalone SQLite schema for local services. The flagship keeps the
// identical legacy DDL (plus its project_id column migration) in internal/store.
func Migrations() []module.Migration {
	return []module.Migration{{
		Version: 1,
		UpSQL: `
CREATE TABLE IF NOT EXISTS local_services (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	ref TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT '',
	spec_json TEXT NOT NULL DEFAULT '{}',
	env_enc TEXT NOT NULL DEFAULT '',
	config_paths_json TEXT NOT NULL DEFAULT '[]',
	notes TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	project_id TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_local_services_ref
	ON local_services(kind, scope, ref) WHERE ref <> '';
`,
	}}
}
