package warnings

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
)

func openTestWarningsStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "warnings.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("warnings", Migrations()); err != nil {
		t.Fatalf("migrate warnings: %v", err)
	}
	return wb, NewStore(wb)
}

func TestWarningsModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "warnings",
		SampleGETRoute:       "/api/warnings",
		ExpectedCapabilities: []string{"warnings.get_summary.v1", "warnings.detach_note.v1"},
	})
}

func TestWarningsSyncAdapterCompliance(t *testing.T) {
	_, stA := openTestWarningsStore(t)
	wbB, stB := openTestWarningsStore(t)
	var id string
	synctest.VerifySyncAdapter(t, synctest.SyncHarness{
		DeviceA:       NewWarningsAdapter(stA),
		DeviceB:       NewWarningsAdapter(stB),
		DeviceBOutbox: wbB,
		SeedDeviceA: func(t *testing.T) (string, string) {
			w, err := stA.CreateWarning(Warning{Text: "上线前先跑数据库迁移", Level: WarningLevelCritical, Scenes: []string{"deploy"}})
			if err != nil {
				t.Fatalf("CreateWarning: %v", err)
			}
			id = w.ID
			return "warning", w.ID
		},
		MutateDeviceA: func(t *testing.T) {
			txt := "上线前先跑迁移并备份"
			if _, err := stA.UpdateWarning(id, WarningPatch{Text: &txt}); err != nil {
				t.Fatalf("UpdateWarning A: %v", err)
			}
		},
		MutateDeviceB: func(t *testing.T) {
			lvl := WarningLevelNotice
			if _, err := stB.UpdateWarning(id, WarningPatch{Level: &lvl}); err != nil {
				t.Fatalf("UpdateWarning B: %v", err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if err := stA.DeleteWarning(id); err != nil {
				t.Fatalf("DeleteWarning A: %v", err)
			}
		},
	})
}
