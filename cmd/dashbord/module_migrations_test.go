package main

import (
	"errors"
	"testing"

	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/internal/apphost"
)

// migratingMod is a module whose schema moved past the frozen flagship DDL (v1 in the baseline).
type migratingMod struct {
	stubMod
	migs []module.Migration
}

func (m migratingMod) Migrations() []module.Migration { return m.migs }

var demoMigrations = []module.Migration{
	{Version: 1, UpSQL: `CREATE TABLE IF NOT EXISTS demo_items (id TEXT PRIMARY KEY);`},
	{Version: 2, UpSQL: `ALTER TABLE demo_items ADD COLUMN title TEXT NOT NULL DEFAULT '';`, CacheUpSQL: `CREATE TABLE IF NOT EXISTS demo_cache (k TEXT PRIMARY KEY);`},
}

func TestFlagshipRunsModuleMigrationsPastBaseline(t *testing.T) {
	st := openStore(t)
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	// v1 already exists (as the flagship DDL would have built it) and is recorded as such.
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wb.DB().Exec(`CREATE TABLE demo_items (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := st.SetModuleSchemaVersion("demo", 1); err != nil {
		t.Fatal(err)
	}
	srv := apphost.New(st, migratingMod{stubMod{"demo"}, demoMigrations})
	srv.DataDir = t.TempDir()
	t.Cleanup(srv.Close)
	if _, err := srv.App(); err != nil {
		t.Fatalf("App: %v", err)
	}
	var n int
	if err := wb.DB().QueryRow(`SELECT COUNT(*) FROM pragma_table_info('demo_items') WHERE name = 'title'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("v2 did not run on dashbord.db (title column: %d, %v)", n, err)
	}
	if err := wb.CacheDB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'demo_cache'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("v2 cache table not in cache.db (%d, %v)", n, err)
	}
	if v, _ := st.ListModuleSchemaVersions(); v["demo"] != 2 {
		t.Fatalf("demo version = %d, want 2", v["demo"])
	}
}

func TestFlagshipRefusesNewerModuleSchema(t *testing.T) {
	st := openStore(t)
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	if err := st.SetModuleSchemaVersion("demo", 3); err != nil { // migrated by a newer Dashbord
		t.Fatal(err)
	}
	srv := apphost.New(st, migratingMod{stubMod{"demo"}, demoMigrations})
	srv.DataDir = t.TempDir()
	t.Cleanup(srv.Close)
	if _, err := srv.App(); !errors.Is(err, wbstore.ErrModuleSchemaTooNew) {
		t.Fatalf("App error = %v, want ErrModuleSchemaTooNew (main exits with datadir.ExitSchemaTooNew)", err)
	}
}
