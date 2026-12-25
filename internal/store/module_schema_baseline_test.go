package store_test

import (
	"testing"

	"dashbord/internal/store"

	wbstore "github.com/tp-life/workbench/store"
)

func TestSyncLegacyModuleSchemaBaselinePreservesInitialFingerprint(t *testing.T) {
	st := openTestStore(t)

	// Before baseline seeding, _module_schema_versions is absent so TestSchemaFingerprint stays untouched.
	initial, err := st.ListModuleSchemaVersions()
	if err != nil {
		t.Fatalf("ListModuleSchemaVersions before init: %v", err)
	}
	if len(initial) != 0 {
		t.Fatalf("expected empty module versions on fresh store.Open(), got %v", initial)
	}

	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatalf("SyncLegacyModuleSchemaBaseline: %v", err)
	}
	versions, err := st.ListModuleSchemaVersions()
	if err != nil {
		t.Fatalf("ListModuleSchemaVersions: %v", err)
	}
	for _, modID := range store.BuiltinLegacyModuleIDs {
		if versions[modID] != 1 {
			t.Fatalf("module %q baseline version = %d, want 1", modID, versions[modID])
		}
	}
	// module_records belongs to the kernel store: its ledger row appears once the kernel wraps the db.
	if _, ok := versions[wbstore.RecordsSchemaModule]; ok {
		t.Fatalf("flagship baseline must not seed %s: %v", wbstore.RecordsSchemaModule, versions)
	}
	if _, err := st.WorkbenchStore(); err != nil {
		t.Fatalf("WorkbenchStore: %v", err)
	}
	if versions, _ = st.ListModuleSchemaVersions(); versions[wbstore.RecordsSchemaModule] != wbstore.RecordsSchemaVersion {
		t.Fatalf("%s version = %d, want %d", wbstore.RecordsSchemaModule, versions[wbstore.RecordsSchemaModule], wbstore.RecordsSchemaVersion)
	}

	// Advancing a module to v2 must never be downgraded by subsequent SyncLegacyModuleSchemaBaseline() runs.
	if err := st.SetModuleSchemaVersion("notes", 2); err != nil {
		t.Fatalf("SetModuleSchemaVersion: %v", err)
	}
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatalf("second SyncLegacyModuleSchemaBaseline: %v", err)
	}
	after, err := st.ListModuleSchemaVersions()
	if err != nil {
		t.Fatalf("ListModuleSchemaVersions after re-sync: %v", err)
	}
	if after["notes"] != 2 {
		t.Fatalf("notes version downgraded to %d, want 2", after["notes"])
	}
}

func TestSyncLegacyModuleSchemaBaselineFixesLocalServicesID(t *testing.T) {
	st := openTestStore(t)
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	// Older builds recorded 本机服务 as "localsvc" (its module ID is "local") and left out push.
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wb.DB().Exec(`DELETE FROM _module_schema_versions WHERE module_id IN ('local', 'push');
		INSERT INTO _module_schema_versions (module_id, version, updated_at) VALUES ('localsvc', 3, CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	v, err := st.ListModuleSchemaVersions()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v["localsvc"]; ok || v["local"] != 3 || v["push"] != 1 {
		t.Fatalf("versions = %v, want local=3 (kept), push=1, no localsvc", v)
	}
}

