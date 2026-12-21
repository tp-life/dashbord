package assets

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

func openTestAssetsStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "assets.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("assets", Migrations()); err != nil {
		t.Fatalf("migrate assets: %v", err)
	}
	return wb, NewStore(wb)
}

func TestAssetsModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, t.TempDir())
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "assets",
		SampleGETRoute:       "/api/assets/sources",
		ExpectedCapabilities: []string{"assets.search.v1", "assets.collections.v1"},
	})
}

func TestAssetsSyncAdapterCompliance(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		_, stA := openTestAssetsStore(t)
		wbB, stB := openTestAssetsStore(t)
		var srcID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewAssetsAdapter(stA),
			DeviceB:       NewAssetsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				s, err := stA.CreateAssetSource(AssetSource{
					Name:   "R2 主库",
					Kind:   AssetSourceS3,
					Bucket: "media-bucket",
				})
				if err != nil {
					t.Fatalf("CreateAssetSource: %v", err)
				}
				srcID = s.ID
				return "source", s.ID
			},
			MutateDeviceA: func(t *testing.T) {
				s, _ := stA.GetAssetSource(srcID, false)
				s.Name = "R2 主库 A"
				if _, err := stA.UpdateAssetSource(srcID, s); err != nil {
					t.Fatalf("UpdateAssetSource A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				s, _ := stB.GetAssetSource(srcID, false)
				s.Name = "R2 主库 B"
				if _, err := stB.UpdateAssetSource(srcID, s); err != nil {
					t.Fatalf("UpdateAssetSource B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteAssetSource(srcID, false); err != nil {
					t.Fatalf("DeleteAssetSource: %v", err)
				}
			},
		})
	})

	t.Run("asset", func(t *testing.T) {
		_, stA := openTestAssetsStore(t)
		wbB, stB := openTestAssetsStore(t)
		var assetID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewAssetsAdapter(stA),
			DeviceB:       NewAssetsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				a, _, err := stA.UpsertAsset(Asset{
					SourceID:  "src-1",
					ObjectKey: "photos/hero.png",
					Kind:      AssetKindImage,
					Title:     "封面图",
					Filename:  "hero.png",
				}, nil)
				if err != nil {
					t.Fatalf("UpsertAsset: %v", err)
				}
				assetID = a.ID
				return "asset", a.ID
			},
			MutateDeviceA: func(t *testing.T) {
				note := "A 备注"
				if _, err := stA.UpdateAsset(assetID, AssetPatch{Note: &note}); err != nil {
					t.Fatalf("UpdateAsset A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				title := "B 标题"
				if _, err := stB.UpdateAsset(assetID, AssetPatch{Title: &title}); err != nil {
					t.Fatalf("UpdateAsset B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.HardDeleteAsset(assetID); err != nil {
					t.Fatalf("HardDeleteAsset: %v", err)
				}
			},
		})
	})

	t.Run("collection", func(t *testing.T) {
		_, stA := openTestAssetsStore(t)
		wbB, stB := openTestAssetsStore(t)
		var collID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewAssetsAdapter(stA),
			DeviceB:       NewAssetsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				c, err := stA.CreateAssetCollection(AssetCollection{Name: "宣传片素材包"})
				if err != nil {
					t.Fatalf("CreateAssetCollection: %v", err)
				}
				collID = c.ID
				return "collection", c.ID
			},
			MutateDeviceA: func(t *testing.T) {
				c, _ := stA.GetAssetCollection(collID)
				c.Description = "A 描述"
				if _, err := stA.UpdateAssetCollection(collID, c); err != nil {
					t.Fatalf("UpdateAssetCollection A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				c, _ := stB.GetAssetCollection(collID)
				c.Description = "B 描述"
				if _, err := stB.UpdateAssetCollection(collID, c); err != nil {
					t.Fatalf("UpdateAssetCollection B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteAssetCollection(collID); err != nil {
					t.Fatalf("DeleteAssetCollection: %v", err)
				}
			},
		})
	})
}
