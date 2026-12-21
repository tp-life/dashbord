package practice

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

func openTestPracticeStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "practice.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("practice", Migrations()); err != nil {
		t.Fatalf("migrate practice: %v", err)
	}
	return wb, NewStore(wb)
}

func TestPracticeModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, bus, nil, nil, t.TempDir())
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "practice",
		SampleGETRoute:       "/api/practice/today",
		ExpectedCapabilities: []string{"practice.today.v1", "practice.create_cards.v1"},
	})
}

func TestPracticeSyncAdapterCompliance(t *testing.T) {
	t.Run("deck", func(t *testing.T) {
		_, stA := openTestPracticeStore(t)
		wbB, stB := openTestPracticeStore(t)
		const deckID = "deck-go-1"
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewPracticeAdapter(stA),
			DeviceB:       NewPracticeAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				if _, err := stA.SavePracticeDeck(PracticeDeck{ID: deckID, Name: "Go 并发"}); err != nil {
					t.Fatalf("SavePracticeDeck: %v", err)
				}
				return "deck", deckID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.SavePracticeDeck(PracticeDeck{ID: deckID, Name: "Go 并发 A"}); err != nil {
					t.Fatalf("SavePracticeDeck A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.SavePracticeDeck(PracticeDeck{ID: deckID, Name: "Go 并发 B"}); err != nil {
					t.Fatalf("SavePracticeDeck B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeletePracticeDeck(deckID); err != nil {
					t.Fatalf("DeletePracticeDeck: %v", err)
				}
			},
		})
	})

	t.Run("card", func(t *testing.T) {
		_, stA := openTestPracticeStore(t)
		wbB, stB := openTestPracticeStore(t)
		const cardID = "card-1"
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewPracticeAdapter(stA),
			DeviceB:       NewPracticeAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				if _, err := stA.SavePracticeCard(PracticeCard{
					ID:     cardID,
					DeckID: "default",
					Kind:   "qa",
					Front:  "GMP 调度模型中 P 的作用？",
					Back:   "逻辑处理器，持有本地运行队列",
				}); err != nil {
					t.Fatalf("SavePracticeCard: %v", err)
				}
				return "card", cardID
			},
			MutateDeviceA: func(t *testing.T) {
				c, _ := stA.GetPracticeCard(cardID)
				c.Front = "GMP 模型中 P 的核心职责？"
				if _, err := stA.SavePracticeCard(*c); err != nil {
					t.Fatalf("SavePracticeCard A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				c, _ := stB.GetPracticeCard(cardID)
				c.Back = "逻辑处理器，隔离 M 和 G 的锁竞争"
				if _, err := stB.SavePracticeCard(*c); err != nil {
					t.Fatalf("SavePracticeCard B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeletePracticeCard(cardID); err != nil {
					t.Fatalf("DeletePracticeCard: %v", err)
				}
			},
		})
	})
}
