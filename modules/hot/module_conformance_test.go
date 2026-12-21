package hot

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

func openTestHotStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "hot.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("hot", Migrations()); err != nil {
		t.Fatalf("migrate hot: %v", err)
	}
	return wb, NewStore(wb)
}

func TestHotModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "hot",
		SampleGETRoute:       "/api/hot/sources",
		ExpectedCapabilities: []string{"hot.clusters.v1", "hot.to_note.v1"},
	})
}

func TestHotSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("source_config", func(t *testing.T) {
		_, stA := openTestHotStore(t)
		wbB, stB := openTestHotStore(t)
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewHotAdapter(stA),
			DeviceB:       NewHotAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				s, err := stA.UpsertHotSource(HotSourceConfig{
					ID:        "hackernews",
					Enabled:   true,
					Sort:      1,
					IntervalS: 900,
				})
				if err != nil {
					t.Fatalf("UpsertHotSource: %v", err)
				}
				return "source", s.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.UpsertHotSource(HotSourceConfig{
					ID: "hackernews", Enabled: false, Sort: 1, IntervalS: 900,
				}); err != nil {
					t.Fatalf("UpsertHotSource A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.UpsertHotSource(HotSourceConfig{
					ID: "hackernews", Enabled: true, Sort: 5, IntervalS: 1800,
				}); err != nil {
					t.Fatalf("UpsertHotSource B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteHotSource("hackernews"); err != nil {
					t.Fatalf("DeleteHotSource: %v", err)
				}
			},
		})
	})

	t.Run("keyword_rule", func(t *testing.T) {
		_, stA := openTestHotStore(t)
		wbB, stB := openTestHotStore(t)
		var kwID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewHotAdapter(stA),
			DeviceB:       NewHotAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				kw, err := stA.AddHotKeyword("Golang", "watch")
				if err != nil {
					t.Fatalf("AddHotKeyword: %v", err)
				}
				kwID = kw.ID
				return "keyword", kw.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if err := stA.SyncUpsertHotKeyword(HotKeyword{ID: kwID, Word: "GoLang", Kind: "watch"}); err != nil {
					t.Fatalf("mutate A: %v", err)
				}
				stA.RecordSyncChange(SyncModHot, "keyword", kwID, false)
			},
			MutateDeviceB: func(t *testing.T) {
				if err := stB.SyncUpsertHotKeyword(HotKeyword{ID: kwID, Word: "golang", Kind: "watch"}); err != nil {
					t.Fatalf("mutate B: %v", err)
				}
				stB.RecordSyncChange(SyncModHot, "keyword", kwID, false)
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteHotKeyword(kwID); err != nil {
					t.Fatalf("DeleteHotKeyword: %v", err)
				}
			},
		})
	})
}
