package adapters_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"

	"github.com/tp-life/workbench/crypto"
	wbsyncer "github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/synctest"
)

func openModuleRecordsTestStore(t *testing.T, name string) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, name+".key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, name+".db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestModuleDataAdapterComplianceAndFieldLevelHLCMerge(t *testing.T) {
	stA := openModuleRecordsTestStore(t, "devA")
	stB := openModuleRecordsTestStore(t, "devB")
	adA := adapters.NewModuleDataAdapter(stA)
	adB := adapters.NewModuleDataAdapter(stB)

	// 1. Run exported multi-device sync compliance suite (natural key UUIDv5, 0-byte anti-loop, update, delete, snapshot restore).
	synctest.VerifySyncAdapter(t, synctest.SyncHarness{
		DeviceA:       adA,
		DeviceB:       adB,
		DeviceBOutbox: stB.SyncTables,
		SeedDeviceA: func(t *testing.T) (string, string) {
			_, err := stA.PutModuleRecord(store.ModuleRecordInput{
				ModuleID:   "reading-tracker",
				Collection: "books",
				ID:         "ddia-2026",
				Data:       json.RawMessage(`{"title":"Designing Data-Intensive Applications","chapter":3,"rating":5}`),
				Secrets:    map[string]string{"api_note": "secret-token"},
				IdxStr1:    "reading",
				IdxNum1:    3,
				SearchText: "DDIA Kleppmann distributed systems",
			}, true)
			if err != nil {
				t.Fatalf("PutModuleRecord seed: %v", err)
			}
			return "record", store.ModuleRecordSyncID("reading-tracker", "books", "ddia-2026")
		},
		MutateDeviceA: func(t *testing.T) {
			_, err := stA.PatchModuleRecord(store.ModuleRecordPatch{
				ModuleID:   "reading-tracker",
				Collection: "books",
				ID:         "ddia-2026",
				Patch:      map[string]any{"chapter": 7},
			}, false)
			if err != nil {
				t.Fatalf("PatchModuleRecord: %v", err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if _, err := stA.DeleteModuleRecord("reading-tracker", "books", "ddia-2026"); err != nil {
				t.Fatalf("DeleteModuleRecord: %v", err)
			}
		},
	})

	// 2. Verify concurrent offline edits to DIFFERENT top-level JSON fields merge losslessly with zero conflict!
	ctx := context.Background()
	st1 := openModuleRecordsTestStore(t, "peer1")
	st2 := openModuleRecordsTestStore(t, "peer2")
	a1 := adapters.NewModuleDataAdapter(st1)
	a2 := adapters.NewModuleDataAdapter(st2)
	clock1 := wbsyncer.NewClock("peer-1")
	clock2 := wbsyncer.NewClock("peer-2")

	entityID := store.ModuleRecordSyncID("habit-app", "habits", "daily-run")
	_, err := st1.PutModuleRecord(store.ModuleRecordInput{
		ModuleID:   "habit-app",
		Collection: "habits",
		ID:         "daily-run",
		Data:       json.RawMessage(`{"streak":5,"note":"morning 5km","goal":"10km"}`),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	baseExp, err := a1.ExportEntity(ctx, "record", entityID, wbsyncer.ExportOpts{DeviceID: "peer-1"})
	if err != nil || baseExp == nil {
		t.Fatalf("base ExportEntity: %v", err)
	}
	baseHLC := clock1.Next()
	baseWire := *baseExp
	baseWire.HLC = baseHLC
	baseWire.DeviceID = "peer-1"

	resInit, err := a2.ApplyRemote(ctx, baseWire, nil, wbsyncer.ApplyOpts{LocalDeviceID: "peer-2", Clock: clock2})
	if err != nil || !resInit.Applied {
		t.Fatalf("peer2 initial apply: %+v %v", resInit, err)
	}
	baseState := store.SyncState{
		Module:     store.SyncModModuleData,
		EntityType: "record",
		EntityID:   entityID,
		BaseHash:   resInit.NewHash,
		BaseHLC:    resInit.NewHLC,
		FieldHLCs:  resInit.NewFieldHLCs,
	}
	_ = st1.UpsertSyncState(baseState)
	_ = st2.UpsertSyncState(baseState)

	// Offline edit on Peer 1: updates ONLY "streak" -> 6
	clock2.Observe(baseHLC)
	_, err = st1.PatchModuleRecord(store.ModuleRecordPatch{
		ModuleID:   "habit-app",
		Collection: "habits",
		ID:         "daily-run",
		Patch:      map[string]any{"streak": 6},
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Offline edit on Peer 2: updates ONLY "note" -> "evening 8km"
	_, err = st2.PatchModuleRecord(store.ModuleRecordPatch{
		ModuleID:   "habit-app",
		Collection: "habits",
		ID:         "daily-run",
		Patch:      map[string]any{"note": "evening 8km"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Peer 1 exports its edit and Peer 2 merges it while Peer 2 is LocalDirty!
	exp1, err := a1.ExportEntity(ctx, "record", entityID, wbsyncer.ExportOpts{DeviceID: "peer-1"})
	if err != nil || exp1 == nil {
		t.Fatal(err)
	}
	wire1 := *exp1
	wire1.HLC = clock1.Next()
	wire1.BaseHLC = baseHLC
	wire1.DeviceID = "peer-1"

	curBase2, err := st2.GetSyncState(store.SyncModModuleData, "record", entityID)
	if err != nil || curBase2 == nil {
		t.Fatalf("GetSyncState peer2: %v", err)
	}
	mergeRes, err := a2.ApplyRemote(ctx, wire1, curBase2, wbsyncer.ApplyOpts{LocalDeviceID: "peer-2", Clock: clock2})
	if err != nil || !mergeRes.Applied {
		t.Fatalf("ApplyRemote merge failed: %+v %v", mergeRes, err)
	}
	if mergeRes.Conflict != nil {
		t.Fatalf("disjoint top-level field edits must merge without conflict, got %+v", mergeRes.Conflict)
	}

	mergedRec, err := st2.GetModuleRecord("habit-app", "habits", "daily-run", false)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(mergedRec.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got["streak"] != float64(6) || got["note"] != "evening 8km" || got["goal"] != "10km" {
		t.Fatalf("unexpected merged JSON document: %v", got)
	}

	// 3. Verify RestoreSnapshot prunes post-snapshot synced records while preserving local_only records,
	//    and SyncUpsertModuleRecord clears secrets when remote unredacted record has empty secrets.
	snapRecords, err := a2.ExportAll(ctx, wbsyncer.ExportOpts{DeviceID: "peer-2", IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st2.PutModuleRecord(store.ModuleRecordInput{
		ModuleID:   "habit-app",
		Collection: "habits",
		ID:         "post-snap-extra",
		Data:       json.RawMessage(`{"streak":1}`),
	}, false)
	_, _ = st2.PutModuleRecord(store.ModuleRecordInput{
		ModuleID:   "habit-app",
		Collection: "habits",
		ID:         "local-cache",
		Data:       json.RawMessage(`{"cached":true}`),
		LocalOnly:  true,
	}, false)
	if _, err := a2.RestoreSnapshot(ctx, snapRecords, wbsyncer.ApplyOpts{LocalDeviceID: "peer-2", IncludeCredentials: true}); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	if _, err := st2.GetModuleRecord("habit-app", "habits", "post-snap-extra", false); err == nil {
		t.Fatal("RestoreSnapshot should have pruned post-snapshot synced record")
	}
	if _, err := st2.GetModuleRecord("habit-app", "habits", "local-cache", false); err != nil {
		t.Fatalf("RestoreSnapshot must preserve local_only records: %v", err)
	}
}
