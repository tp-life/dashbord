package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	modprojects "github.com/tp-life/dashbord/modules/projects"
)

// MigrateProjectsTablesV27 atomically migrates pre-v27 monolithic projects tables (`projects`,
// `project_milestones`, `project_tasks`, `project_task_commits`) into the standalone
// `modules/projects` namespace (`projects_*`), drops cross-module hard FKs (`REFERENCES projects(id)`)
// on `deployments` and `artifacts` (per AGENTS.md §1.2.3), and records `_module_schema_versions['projects']`.
func MigrateProjectsTablesV27(db *sql.DB) error {
	_, _ = db.Exec(`PRAGMA foreign_keys = OFF`)
	defer func() { _, _ = db.Exec(`PRAGMA foreign_keys = ON`) }()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	hasTable := func(name string) (bool, error) {
		var n int
		err := tx.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
		return n > 0, err
	}
	tableSQL := func(name string) (string, error) {
		var s sql.NullString
		err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&s)
		if err == sql.ErrNoRows {
			return "", nil
		}
		return s.String, err
	}

	renames := []struct {
		oldName     string
		newName     string
		dropIndexes []string
	}{
		{"projects", "projects_items", nil},
		{"project_milestones", "projects_milestones", []string{"idx_milestones_project"}},
		{"project_tasks", "projects_tasks", []string{"idx_tasks_project", "idx_tasks_due"}},
		{"project_task_commits", "projects_task_commits", nil},
	}

	renamedAny := false
	for _, r := range renames {
		oldOK, err := hasTable(r.oldName)
		if err != nil {
			return err
		}
		if !oldOK {
			continue
		}
		newOK, err := hasTable(r.newName)
		if err != nil {
			return err
		}
		if newOK {
			continue
		}
		for _, idx := range r.dropIndexes {
			if _, err := tx.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
				return fmt.Errorf("drop legacy index %s: %w", idx, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, r.oldName, r.newName)); err != nil {
			return fmt.Errorf("rename %s -> %s: %w", r.oldName, r.newName, err)
		}
		renamedAny = true
	}

	// Rebuild artifacts if it still holds a hard FK referencing projects / projects_items.
	if artSQL, err := tableSQL("artifacts"); err == nil && strings.Contains(strings.ToUpper(artSQL), "REFERENCES") {
		if _, err := tx.Exec(`
CREATE TABLE artifacts_v27 (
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
INSERT INTO artifacts_v27 (id, project_id, version, arch, source_type, file_path, size_bytes, sha256, manifest_json, git_commit, notes, pinned, created_at)
SELECT id, project_id, version, arch, source_type, file_path, size_bytes, sha256, manifest_json, git_commit, notes, pinned, created_at FROM artifacts;
DROP TABLE artifacts;
ALTER TABLE artifacts_v27 RENAME TO artifacts;
`); err != nil {
			return fmt.Errorf("weaken artifacts FK: %w", err)
		}
	}

	// Rebuild deployments if it still holds a hard FK referencing projects / projects_items.
	if depSQL, err := tableSQL("deployments"); err == nil && strings.Contains(strings.ToUpper(depSQL), "REFERENCES") {
		if _, err := tx.Exec(`
CREATE TABLE deployments_v27 (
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
INSERT INTO deployments_v27 (
	id, project_id, host_id, instance_name, remote_dir, process_mode,
	service_name, exec_start, run_user, auto_start, env_vars_json, config_files_json,
	shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, local_service_id,
	current_release, runtime_status, last_status_msg, last_deployed_at,
	created_at, updated_at
) SELECT
	id, project_id, host_id, instance_name, remote_dir, process_mode,
	service_name, exec_start, run_user, auto_start, env_vars_json, config_files_json,
	shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, local_service_id,
	current_release, runtime_status, last_status_msg, last_deployed_at,
	created_at, updated_at
FROM deployments;
DROP TABLE deployments;
ALTER TABLE deployments_v27 RENAME TO deployments;
`); err != nil {
			return fmt.Errorf("weaken deployments FK: %w", err)
		}
	}

	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS _module_schema_versions (
	module_id   TEXT PRIMARY KEY,
	version     INTEGER NOT NULL,
	updated_at  DATETIME NOT NULL
);
`); err != nil {
		return err
	}

	for _, mig := range modprojects.Migrations() {
		if mig.UpSQL != "" {
			if _, err := tx.Exec(mig.UpSQL); err != nil {
				return fmt.Errorf("apply projects migration v%d sql: %w", mig.Version, err)
			}
		}
		if mig.UpFunc != nil {
			if err := mig.UpFunc(tx); err != nil {
				return fmt.Errorf("apply projects migration v%d func: %w", mig.Version, err)
			}
		}
	}

	if renamedAny {
		if _, err := tx.Exec(`
INSERT INTO _module_schema_versions(module_id, version, updated_at)
VALUES ('projects', 1, ?)
ON CONFLICT(module_id) DO NOTHING
`, time.Now().UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) migrateProjectsToV27() error {
	return MigrateProjectsTablesV27(s.db)
}
