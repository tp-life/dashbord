package store

import (
	"database/sql"
	"fmt"
	"time"

	wbstore "github.com/tp-life/workbench/store"
)

// MigrateScheduleTablesV25 atomically migrates pre-v25 monolithic schedule/planner tables into
// the standalone `modules/schedule` namespace (`schedule_*`) and initializes `_module_schema_versions`.
// It is idempotent and safe to run both during flagship `Store.migrate()` and as a Workbench
// `BeforeMigrate` hook.
func MigrateScheduleTablesV25(db *sql.DB) error {
	renames := []struct {
		oldName     string
		newName     string
		dropIndexes []string
	}{
		{"todo_lists", "schedule_todo_lists", nil},
		{"goals", "schedule_goals", []string{"idx_goals_parent", "idx_goals_status"}},
		{"daily_plans", "schedule_daily_plans", []string{"idx_daily_plans_date"}},
		{"ai_note_digests", "schedule_note_digests", []string{"idx_note_digests_updated"}},
	}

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

	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS _module_schema_versions (
	module_id   TEXT PRIMARY KEY,
	version     INTEGER NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS schedule_kv (
	key        TEXT PRIMARY KEY,
	value_json TEXT NOT NULL DEFAULT '',
	sealed     TEXT NOT NULL DEFAULT '',
	local_only INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);
`); err != nil {
		return err
	}

	if renamedAny {
		if _, err := tx.Exec(`
INSERT INTO _module_schema_versions(module_id, version, updated_at)
VALUES ('schedule', 1, ?)
ON CONFLICT(module_id) DO NOTHING
`, time.Now().UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) migrateScheduleTablesToV25() error {
	return MigrateScheduleTablesV25(s.db)
}

// WorkbenchStore wraps Dashbord's single SQLite connection, cache.db handle, master cipher, and
// sync outbox hook into a standard pkg/workbench/store.Store so compiled Workbench modules
// (such as modules/schedule) run directly against dashbord.db with zero connection locking.
func (s *Store) WorkbenchStore() (*wbstore.Store, error) {
	s.wbMu.Lock()
	defer s.wbMu.Unlock()
	if s.wbCached != nil {
		return s.wbCached, nil
	}
	wb, err := s.newWorkbenchStore()
	if err != nil {
		return nil, err
	}
	s.wbCached = wb
	return wb, nil
}

func (s *Store) newWorkbenchStore() (*wbstore.Store, error) {
	return wbstore.Wrap(
		s.db,
		s.cipher,
		wbstore.WithCacheDB(s.cacheDB),
		wbstore.WithSkipKernelUserVersion(),
		wbstore.WithBeforeMigrate(func(moduleID string, db *sql.DB) error {
			switch moduleID {
			case "schedule":
				return MigrateScheduleTablesV25(db)
			case "notes":
				return MigrateNotesTablesV26(db)
			case "projects":
				return MigrateProjectsTablesV27(db)
			}
			return nil
		}),
		// Kernel writes (structured records) take their HLCs from the flagship sync clock.
		wbstore.WithSyncTables(s.SyncTables),
		wbstore.WithSyncHook(func(mod, entityType, entityID string, deleted bool) error {
			s.RecordSyncChange(mod, entityType, entityID, deleted)
			return nil
		}),
	)
}
