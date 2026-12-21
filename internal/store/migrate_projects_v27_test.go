package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrateProjectsTablesV27LosslessAndWeakensDeployFK(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy_v26.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	now := time.Now().UTC().Truncate(time.Second)
	_, err = db.Exec(`
PRAGMA foreign_keys = ON;
CREATE TABLE projects (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	service_type TEXT NOT NULL DEFAULT 'binary',
	description TEXT NOT NULL DEFAULT '',
	local_dir TEXT NOT NULL DEFAULT '',
	build_command TEXT NOT NULL DEFAULT '',
	artifact_mappings_json TEXT NOT NULL DEFAULT '[]',
	ignore_patterns_json TEXT NOT NULL DEFAULT '[]',
	shared_paths_json TEXT NOT NULL DEFAULT '[]',
	default_remote_dir TEXT NOT NULL DEFAULT '',
	default_exec_start TEXT NOT NULL DEFAULT '',
	post_extract_cmd TEXT NOT NULL DEFAULT '',
	keep_releases INTEGER NOT NULL DEFAULT 5,
	default_env_vars_json TEXT NOT NULL DEFAULT '[]',
	default_docker_config_json TEXT NOT NULL DEFAULT '{}',
	kind TEXT NOT NULL DEFAULT 'deploy',
	repo_remote TEXT NOT NULL DEFAULT '',
	github_repo TEXT NOT NULL DEFAULT '',
	default_branch TEXT NOT NULL DEFAULT '',
	git_account_id TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	note_id TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	pinned INTEGER NOT NULL DEFAULT 0,
	links_json TEXT NOT NULL DEFAULT '[]',
	git_cache_json TEXT NOT NULL DEFAULT '{}',
	scripts_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE project_milestones (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	due_at DATETIME,
	done INTEGER NOT NULL DEFAULT 0,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE project_tasks (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	milestone_id TEXT REFERENCES project_milestones(id) ON DELETE SET NULL,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'todo',
	priority INTEGER NOT NULL DEFAULT 0,
	due_at DATETIME,
	all_day INTEGER NOT NULL DEFAULT 1,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	closed_by_commit TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	done_at DATETIME,
	UNIQUE(project_id, number)
);
CREATE TABLE project_task_commits (
	task_id TEXT NOT NULL REFERENCES project_tasks(id) ON DELETE CASCADE,
	sha TEXT NOT NULL,
	subject TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	at DATETIME NOT NULL,
	closes INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (task_id, sha)
);
CREATE TABLE artifacts (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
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
CREATE TABLE deployments (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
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

INSERT INTO projects(id, name, slug, created_at, updated_at) VALUES ('p1', 'Dashbord', 'dashbord', ?, ?);
INSERT INTO project_milestones(id, project_id, title, created_at, updated_at) VALUES ('m1', 'p1', 'v1.0', ?, ?);
INSERT INTO project_tasks(id, project_id, milestone_id, number, title, created_at, updated_at) VALUES ('t1', 'p1', 'm1', 1, 'Task 1', ?, ?);
INSERT INTO project_task_commits(task_id, sha, subject, at) VALUES ('t1', 'deadbeef', 'fix #1', ?);
INSERT INTO artifacts(id, project_id, version, file_path, created_at) VALUES ('a1', 'p1', '1.0', '/tmp/a1.tar.gz', ?);
INSERT INTO deployments(id, project_id, host_id, remote_dir, created_at, updated_at) VALUES ('d1', 'p1', 'h1', '/opt/app', ?, ?);
PRAGMA user_version = 26;
`, now, now, now, now, now, now, now, now, now, now)
	if err != nil {
		t.Fatalf("seed legacy v26 tables: %v", err)
	}

	if err := MigrateProjectsTablesV27(db); err != nil {
		t.Fatalf("MigrateProjectsTablesV27 #1: %v", err)
	}
	if err := MigrateProjectsTablesV27(db); err != nil {
		t.Fatalf("MigrateProjectsTablesV27 #2: %v", err)
	}

	var count int
	for _, tbl := range []string{"projects_items", "projects_milestones", "projects_tasks", "projects_task_commits", "artifacts", "deployments"} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&count); err != nil || count != 1 {
			t.Fatalf("table %s: got count=%d err=%v, want 1", tbl, count, err)
		}
	}

	for _, tbl := range []string{"artifacts", "deployments"} {
		var ddl string
		if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&ddl); err != nil {
			t.Fatalf("read ddl for %s: %v", tbl, err)
		}
		if strings.Contains(strings.ToUpper(ddl), "REFERENCES") {
			t.Fatalf("expected %s to drop cross-module FK, got DDL: %s", tbl, ddl)
		}
	}
}
