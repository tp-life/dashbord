package collect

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

func openTestCollectStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "collect.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("collect", Migrations()); err != nil {
		t.Fatalf("migrate collect: %v", err)
	}
	return wb, NewStore(wb)
}

func TestCollectModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, t.TempDir())
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "collect",
		SampleGETRoute:       "/api/collect/items",
		ExpectedCapabilities: []string{"collect.quick_save.v1", "collect.lookup_sources.v1", "collect.get_card.v1", "collect.search.v1"},
	})
}

func TestCollectSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("tag", func(t *testing.T) {
		_, stA := openTestCollectStore(t)
		wbB, stB := openTestCollectStore(t)
		var tagID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewCollectAdapter(stA),
			DeviceB:       NewCollectAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				tg, err := stA.CreateCollectTag("架构设计", "#3b82f6")
				if err != nil {
					t.Fatalf("CreateCollectTag: %v", err)
				}
				tagID = tg.ID
				return "tag", tg.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.UpdateCollectTag(tagID, CollectTagPatch{Color: strPtr("#10b981")}); err != nil {
					t.Fatalf("UpdateCollectTag A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.UpdateCollectTag(tagID, CollectTagPatch{Color: strPtr("#f59e0b")}); err != nil {
					t.Fatalf("UpdateCollectTag B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteCollectTag(tagID); err != nil {
					t.Fatalf("DeleteCollectTag: %v", err)
				}
			},
		})
	})

	t.Run("item", func(t *testing.T) {
		_, stA := openTestCollectStore(t)
		wbB, stB := openTestCollectStore(t)
		var itemID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewCollectAdapter(stA),
			DeviceB:       NewCollectAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				it, _, err := stA.CreateCollectItem(CollectItemInput{
					Kind:  CollectKindLink,
					Title: "Workbench Spec",
					URL:   "https://example.com/spec",
					Note:  "初始备注",
				})
				if err != nil {
					t.Fatalf("CreateCollectItem: %v", err)
				}
				itemID = it.ID
				return "item", it.ID
			},
			MutateDeviceA: func(t *testing.T) {
				note := "设备 A 备注"
				if _, err := stA.UpdateCollectItem(itemID, CollectItemPatch{Note: &note}); err != nil {
					t.Fatalf("UpdateCollectItem A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				title := "设备 B 标题"
				if _, err := stB.UpdateCollectItem(itemID, CollectItemPatch{Title: &title}); err != nil {
					t.Fatalf("UpdateCollectItem B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteCollectItem(itemID); err != nil {
					t.Fatalf("DeleteCollectItem: %v", err)
				}
				if err := stA.PurgeCollectItem(itemID); err != nil {
					t.Fatalf("PurgeCollectItem: %v", err)
				}
			},
		})
	})
}

func strPtr(s string) *string { return &s }
