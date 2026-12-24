package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// SchemaVersion is the dashbord.db schema this binary migrates to, recorded in PRAGMA user_version.
//
// Bump it whenever migrate() changes the schema (new table, column, index or trigger). A binary
// refuses to open a database whose user_version is higher than its own SchemaVersion: an older
// Dashbord (a desktop-bundled backend, or a CLI install that was not upgraded) must not write a
// database a newer one already migrated. TestSchemaFingerprint fails when the schema changes
// without a bump.
//
// 16 belongs to the notes diagram tables developed in parallel; codelab_quizzes came with 17.
//
// The version lives in the SQLite file header, not in app_settings: it describes this file's
// migration state, so it is never synced (AGENTS.md §1.1, option 3).
// 19: collect_items.deleted_at (收藏回收站).
// 20: collect_snapshot_text (+ FTS) and collect_link_checks.
// 21: github_star_meta, devtools_http_requests.kind/ws_json and devtools_http_history.kind.
// 22: deployments local host support (drop hosts FK, add local_service_id).
// 23: deployments.shared_dirs_json for persistent runtime directories across releases.
// 24: projects.shared_paths_json and deployments.shared_paths_json for seed-once & protected-config file lifecycle.
// 25: migrate legacy schedule/planner tables (todo_lists, goals, daily_plans, ai_note_digests) into schedule_* namespace for standalone modules/schedule.
// 26: migrate legacy notes tables (notes, note_publish_targets, note_revisions, note_sealed_assets, note_diagrams, note_links) into notes_* namespace for standalone modules/notes and drop cross-module hosts FK on notes_publish_targets.
// 27: migrate legacy projects tables (projects, project_milestones, project_tasks, project_task_commits) into projects_* namespace for standalone modules/projects and drop cross-module projects FK on deployments & artifacts.
// 28: managed connectors (workbench-managed-v1): dynamic_connectors.runtime_mode / install_source / source_repo / installed_version and dynamic_connector_local.managed_json.
// 29: idx_todo_subtasks_todo renamed idx_schedule_todo_subtasks_todo (the schedule module's name). The
// last change through this legacy DDL path for module tables: from here on module tables change only
// in the modules' own Migrations() (v2+), which the kernel runs (docs/plans/host-assembly.md B5.1).
const SchemaVersion = 29

// ErrSchemaTooNew is returned by Open when the database was migrated by a newer Dashbord.
var ErrSchemaTooNew = errors.New("数据库由更新版本的 Dashbord 迁移过")

func userVersion(db *sql.DB) (int, error) {
	var v int
	err := db.QueryRow(`PRAGMA user_version`).Scan(&v)
	return v, err
}

// checkSchemaVersion runs before migrate: it refuses databases newer than this binary.
func checkSchemaVersion(db *sql.DB) error {
	v, err := userVersion(db)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v > SchemaVersion {
		return fmt.Errorf("%w（数据库版本 %d，本程序支持 %d），请升级 Dashbord", ErrSchemaTooNew, v, SchemaVersion)
	}
	return nil
}

// recordSchemaVersion runs after a successful migrate.
func recordSchemaVersion(db *sql.DB) error {
	v, err := userVersion(db)
	if err != nil {
		return err
	}
	if v >= SchemaVersion {
		return nil
	}
	_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion))
	return err
}

// SchemaFingerprint hashes the schema (sqlite_master) of the database. Tests use it to catch
// schema changes that forgot to bump SchemaVersion.
func (s *Store) SchemaFingerprint() (string, error) {
	rows, err := s.db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var typ, name, def string
		if err := rows.Scan(&typ, &name, &def); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", typ, name, def)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
