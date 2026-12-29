package store

import (
	"database/sql"
	"fmt"
	"time"

	modnotes "dashbord/modules/notes"
)

// MigrateNotesTablesV26 atomically migrates pre-v26 monolithic notes tables (`notes`,
// `note_publish_targets`, `note_revisions`, `note_sealed_assets`, `note_diagrams`, `note_links`)
// into the standalone `modules/notes` namespace (`notes_*`), drops the cross-module hard FK
// `REFERENCES hosts(id)` on `notes_publish_targets`, and records `_module_schema_versions['notes']`.
// Safe and idempotent to run repeatedly on both legacy and fresh databases.
func MigrateNotesTablesV26(db *sql.DB) error {
	// Temporarily disable foreign key enforcement while renaming referenced parent table `notes`
	// and rebuilding `notes_publish_targets` without the cross-module hosts FK.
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

	renames := []struct {
		oldName     string
		newName     string
		dropIndexes []string
	}{
		{"notes", "notes_pages", []string{"idx_notes_parent", "idx_notes_updated", "idx_notes_deleted", "idx_notes_trash_batch"}},
		{"note_revisions", "notes_revisions", []string{"idx_note_revisions_note"}},
		{"note_sealed_assets", "notes_sealed_assets", nil},
		{"note_diagrams", "notes_diagrams", []string{"idx_note_diagrams_note"}},
		{"note_links", "notes_links", []string{"idx_note_links_dst"}},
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

	// Rebuild note_publish_targets -> notes_publish_targets without cross-module `REFERENCES hosts(id)`.
	oldTargets, err := hasTable("note_publish_targets")
	if err != nil {
		return err
	}
	newTargets, err := hasTable("notes_publish_targets")
	if err != nil {
		return err
	}
	if oldTargets && !newTargets {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_note_targets_note`); err != nil {
			return err
		}
		if _, err := tx.Exec(`
CREATE TABLE notes_publish_targets (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL REFERENCES notes_pages(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	remote_path TEXT NOT NULL,
	format TEXT NOT NULL DEFAULT 'md',
	last_published_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
INSERT INTO notes_publish_targets (id, note_id, host_id, remote_path, format, last_published_at, last_error, created_at)
SELECT id, note_id, host_id, remote_path, format, last_published_at, last_error, created_at FROM note_publish_targets;
DROP TABLE note_publish_targets;
CREATE INDEX IF NOT EXISTS idx_notes_targets_note ON notes_publish_targets(note_id);
`); err != nil {
			return fmt.Errorf("rebuild note_publish_targets: %w", err)
		}
		renamedAny = true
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

	// Ensure every notes_* table, column, and index matches modules/notes v1 baseline exactly
	// (v2+ migrations are applied by the Workbench kernel at module registration).
	for _, mig := range modnotes.Migrations() {
		if mig.Version != 1 {
			continue
		}
		if mig.UpSQL != "" {
			if _, err := tx.Exec(mig.UpSQL); err != nil {
				return fmt.Errorf("apply notes migration v%d sql: %w", mig.Version, err)
			}
		}
		if mig.UpFunc != nil {
			if err := mig.UpFunc(tx); err != nil {
				return fmt.Errorf("apply notes migration v%d func: %w", mig.Version, err)
			}
		}
	}

	if renamedAny {
		if _, err := tx.Exec(`
INSERT INTO _module_schema_versions(module_id, version, updated_at)
VALUES ('notes', 1, ?)
ON CONFLICT(module_id) DO NOTHING
`, time.Now().UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) migrateNotesToV26() error {
	return MigrateNotesTablesV26(s.db)
}
