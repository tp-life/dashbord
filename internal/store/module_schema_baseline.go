package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// BuiltinLegacyModuleIDs lists the 17 first-party modules whose relational tables were created by
// the legacy `SchemaVersion = 21` kernel migration in `store.Open()`.
//
// Per Architecture Plan §3.2.2 & §9 Phase 4:
//   - `store.Open()` MUST NOT eagerly create `_module_schema_versions` so `TestSchemaFingerprint`
//     (`internal/store/testdata/schema_fingerprint.txt`) remains 100% unchanged;
//   - At host startup (`cmd/dashbord/main.go`), `SyncLegacyModuleSchemaBaseline()` idempotently
//     seeds `version = 1` into `_module_schema_versions` for every legacy module once `user_version >= 21`,
//     allowing subsequent per-module migrations (`version >= 2`) to evolve independently without
//     bumping the global kernel `SchemaVersion`.
var BuiltinLegacyModuleIDs = []string{
	"projects",
	"deploy",
	"localsvc",
	"frp",
	"schedule",
	"notes",
	"rss",
	"books",
	"market",
	"hot",
	"practice",
	"codelab",
	"devtools",
	"github",
	"collect",
	"assets",
	"warnings",
}

// SyncLegacyModuleSchemaBaseline idempotently records baseline `version = 1` in
// `_module_schema_versions` for all 17 builtin modules when `PRAGMA user_version >= SchemaVersion`.
// Existing module rows (including modules already migrated to `version >= 2`) are never overwritten.
func (s *Store) SyncLegacyModuleSchemaBaseline() error {
	if s == nil || s.db == nil {
		return errors.New("store is nil")
	}
	uv, err := userVersion(s.db)
	if err != nil {
		return fmt.Errorf("read user_version for module baseline: %w", err)
	}
	if uv < SchemaVersion {
		return nil
	}
	if err := s.ensureModuleSchemaVersions(); err != nil {
		return err
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT INTO _module_schema_versions (module_id, version, updated_at)
		VALUES (?, 1, ?)
		ON CONFLICT(module_id) DO NOTHING
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, modID := range BuiltinLegacyModuleIDs {
		if _, err := stmt.Exec(modID, now); err != nil {
			return fmt.Errorf("seed module schema baseline (%s): %w", modID, err)
		}
	}
	return tx.Commit()
}

// SetModuleSchemaVersion advances `_module_schema_versions` for `moduleID` to `version` (monotonic).
func (s *Store) SetModuleSchemaVersion(moduleID string, version int) error {
	if s == nil || s.db == nil {
		return errors.New("store is nil")
	}
	if !modOwnerRe.MatchString(moduleID) || version < 1 {
		return errors.New("invalid module schema version arguments")
	}
	if err := s.ensureModuleSchemaVersions(); err != nil {
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO _module_schema_versions (module_id, version, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(module_id) DO UPDATE SET
			version    = CASE WHEN excluded.version > _module_schema_versions.version THEN excluded.version ELSE _module_schema_versions.version END,
			updated_at = excluded.updated_at
	`, moduleID, version, time.Now().UTC())
	return err
}

// ListModuleSchemaVersions returns all recorded `(module_id -> version)` entries without mutating
// the database schema if `_module_schema_versions` has not been initialized yet.
func (s *Store) ListModuleSchemaVersions() (map[string]int, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is nil")
	}
	var tableName string
	err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = '_module_schema_versions'`).Scan(&tableName)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]int{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT module_id, version FROM _module_schema_versions ORDER BY module_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var ver int
		if err := rows.Scan(&id, &ver); err != nil {
			return nil, err
		}
		out[id] = ver
	}
	return out, rows.Err()
}

// modOwnerRe validates a module ID (the kernel applies the same rule to structured records).
var modOwnerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// ensureModuleSchemaVersions creates the per-module migration ledger. The kernel store creates it
// too when it wraps this database; module_records and its siblings belong to the kernel.
func (s *Store) ensureModuleSchemaVersions() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS _module_schema_versions (
	module_id  TEXT PRIMARY KEY,
	version    INTEGER NOT NULL,
	updated_at DATETIME NOT NULL
)`)
	return err
}
