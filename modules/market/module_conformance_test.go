package market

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

func openTestMarketStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "market.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("market", Migrations()); err != nil {
		t.Fatalf("migrate market: %v", err)
	}
	return wb, NewStore(wb)
}

func TestMarketModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, nil)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "market",
		SampleGETRoute:       "/api/market/watchlist",
		ExpectedCapabilities: []string{"market.note_snapshot.v1", "market.watchlist.v1"},
	})
}

func TestMarketSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("watchlist", func(t *testing.T) {
		_, stA := openTestMarketStore(t)
		wbB, stB := openTestMarketStore(t)
		const ref = "bn:spot:BTCUSDT"
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewMarketAdapter(stA),
			DeviceB:       NewMarketAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				if _, err := stA.AddMarketWatch(MarketWatch{Ref: ref, Board: MarketBoardCrypto, Name: "BTC/USDT"}); err != nil {
					t.Fatalf("AddMarketWatch: %v", err)
				}
				return "watch", ref
			},
			MutateDeviceA: func(t *testing.T) {
				if err := stA.SetMarketWatchGroup(ref, "核心"); err != nil {
					t.Fatalf("SetMarketWatchGroup A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if err := stB.SetMarketWatchGroup(ref, "观察"); err != nil {
					t.Fatalf("SetMarketWatchGroup B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.RemoveMarketWatch(ref); err != nil {
					t.Fatalf("RemoveMarketWatch: %v", err)
				}
			},
		})
	})

	t.Run("price_alert", func(t *testing.T) {
		_, stA := openTestMarketStore(t)
		wbB, stB := openTestMarketStore(t)
		var alertID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewMarketAdapter(stA),
			DeviceB:       NewMarketAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				al, err := stA.SaveMarketAlert(MarketAlert{
					Ref: "us:NVDA", Name: "NVDA", Kind: AlertPriceAbove, Value: 150, Note: "突破前高",
				})
				if err != nil {
					t.Fatalf("SaveMarketAlert: %v", err)
				}
				alertID = al.ID
				return "alert", al.ID
			},
			MutateDeviceA: func(t *testing.T) {
				al, _ := stA.GetMarketAlert(alertID)
				al.Value = 160
				if _, err := stA.SaveMarketAlert(*al); err != nil {
					t.Fatalf("SaveMarketAlert A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				al, _ := stB.GetMarketAlert(alertID)
				al.Value = 170
				if _, err := stB.SaveMarketAlert(*al); err != nil {
					t.Fatalf("SaveMarketAlert B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteMarketAlert(alertID); err != nil {
					t.Fatalf("DeleteMarketAlert: %v", err)
				}
			},
		})
	})
}
