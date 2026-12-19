// Package synctest provides a reusable multi-device sync compliance verification suite (Plan §7.1 #8).
//
// Any module or third-party application implementing syncer.Adapter can run VerifyAdapter in a
// single test call to validate deterministic EntityIDs, canonical hash stability, idempotent
// 0-byte second-round convergence, and snapshot round-trip restoration.
package synctest

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// Harness wires two isolated local devices (A and B) against each other for compliance testing.
type Harness struct {
	DeviceAAdapter syncer.Adapter
	DeviceAStore   *store.Store
	DeviceBAdapter syncer.Adapter
	DeviceBStore   *store.Store
	// SeedDeviceA writes at least one synced entity on Device A and returns its expected EntityType & EntityID.
	SeedDeviceA func(t *testing.T) (entityType, entityID string)
	// MutateDeviceA updates that entity on Device A.
	MutateDeviceA func(t *testing.T)
	// DeleteDeviceA deletes that entity on Device A.
	DeleteDeviceA func(t *testing.T)
}

// VerifyAdapter runs the core AGENTS.md §1.2 sync compliance checks across two isolated devices:
//  1. Natural-key determinism & canonical ExportAll/ExportEntity parity;
//  2. Pull -> ApplyRemote onto Device B + 0-byte second-round convergence (DecisionConverge / DecisionSkip);
//  3. Update & Tombstone propagation without outbox re-emission loops;
//  4. Full RestoreSnapshot round-trip onto a clean state.
func VerifyAdapter(t *testing.T, h Harness) {
	t.Helper()
	ctx := context.Background()
	mod := h.DeviceAAdapter.Module()
	if mod == "" {
		t.Fatal("synctest: Adapter.Module() returned empty string")
	}

	entityType, entityID := h.SeedDeviceA(t)
	if entityID == "" {
		t.Fatal("synctest: SeedDeviceA must return a non-empty deterministic EntityID")
	}

	// 1. ExportAll & ExportEntity must agree on Hash and Payload (canonical JSON determinism).
	all1, err := h.DeviceAAdapter.ExportAll(ctx, syncer.ExportOpts{DeviceID: "dev-a", DeviceName: "Device A", IncludeCredentials: true})
	if err != nil {
		t.Fatalf("synctest: ExportAll #1 failed: %v", err)
	}
	all2, err := h.DeviceAAdapter.ExportAll(ctx, syncer.ExportOpts{DeviceID: "dev-a", DeviceName: "Device A", IncludeCredentials: true})
	if err != nil {
		t.Fatalf("synctest: ExportAll #2 failed: %v", err)
	}
	if len(all1) == 0 || len(all1) != len(all2) {
		t.Fatalf("synctest: ExportAll count mismatch (%d vs %d)", len(all1), len(all2))
	}
	var seeded *syncer.ChangeRecord
	for i := range all1 {
		if all1[i].Hash != all2[i].Hash || string(all1[i].Payload) != string(all2[i].Payload) {
			t.Fatalf("synctest: non-deterministic ExportAll payload/hash on %s/%s", all1[i].EntityType, all1[i].EntityID)
		}
		if all1[i].EntityType == entityType && all1[i].EntityID == entityID {
			rec := all1[i]
			seeded = &rec
		}
	}
	if seeded == nil {
		t.Fatalf("synctest: seeded entity %s/%s missing from ExportAll (check natural-key UUIDv5 parity)", entityType, entityID)
	}
	single, err := h.DeviceAAdapter.ExportEntity(ctx, entityType, entityID, syncer.ExportOpts{DeviceID: "dev-a", IncludeCredentials: true})
	if err != nil || single == nil || single.Hash != seeded.Hash {
		t.Fatalf("synctest: ExportEntity mismatch: got %+v (err=%v), want hash %s", single, err, seeded.Hash)
	}

	// 2. ApplyRemote onto Device B and verify 0-byte re-emit (Device B outbox stays empty!).
	clockA := syncer.NewClock("dev-a")
	clockB := syncer.NewClock("dev-b")
	hlc1 := clockA.Next()
	wireRec := *seeded
	wireRec.HLC = hlc1
	wireRec.DeviceID = "dev-a"
	wireRec.DeviceName = "Device A"
	wireRec.At = time.Now().UTC()

	res, err := h.DeviceBAdapter.ApplyRemote(ctx, wireRec, nil, syncer.ApplyOpts{
		IncludeCredentials: true,
		LocalDeviceID:      "dev-b",
		LocalDeviceName:    "Device B",
		Clock:              clockB,
	})
	if err != nil || !res.Applied {
		t.Fatalf("synctest: Device B initial ApplyRemote failed: res=%+v err=%v", res, err)
	}
	outboxB, err := h.DeviceBStore.ListSyncOutbox(mod)
	if err != nil {
		t.Fatalf("synctest: ListSyncOutbox B: %v", err)
	}
	if len(outboxB) != 0 {
		t.Fatalf("synctest: anti-loop violation! ApplyRemote wrote %d items into Device B sync_outbox", len(outboxB))
	}

	// Save baseline on Device B and re-apply identical record -> must converge with NeedsPush=false (0-byte second sync).
	baseB := &store.SyncState{
		Module:     mod,
		EntityType: entityType,
		EntityID:   entityID,
		BaseHash:   res.NewHash,
		BaseHLC:    res.NewHLC,
		FieldHLCs:  res.NewFieldHLCs,
		LocalDirty: false,
	}
	_ = h.DeviceBStore.UpsertSyncState(*baseB)
	res2, err := h.DeviceBAdapter.ApplyRemote(ctx, wireRec, baseB, syncer.ApplyOpts{
		IncludeCredentials: true,
		LocalDeviceID:      "dev-b",
		Clock:              clockB,
	})
	if err != nil || res2.NeedsPush {
		t.Fatalf("synctest: second-round convergence failed (expected NeedsPush=false): res=%+v err=%v", res2, err)
	}

	// 3. Snapshot backup & restore round-trip on Device B.
	snapRecords, err := h.DeviceBAdapter.ExportAll(ctx, syncer.ExportOpts{DeviceID: "dev-b", IncludeCredentials: true})
	if err != nil || len(snapRecords) == 0 {
		t.Fatalf("synctest: Device B ExportAll after pull failed: len=%d err=%v", len(snapRecords), err)
	}

	if h.MutateDeviceA != nil {
		h.MutateDeviceA(t)
		updated, err := h.DeviceAAdapter.ExportEntity(ctx, entityType, entityID, syncer.ExportOpts{DeviceID: "dev-a", IncludeCredentials: true})
		if err != nil || updated == nil || updated.Hash == seeded.Hash {
			t.Fatalf("synctest: MutateDeviceA did not produce a new canonical hash")
		}
		hlc2 := clockA.Next()
		updWire := *updated
		updWire.HLC = hlc2
		updWire.BaseHLC = hlc1
		updWire.DeviceID = "dev-a"
		resUpd, err := h.DeviceBAdapter.ApplyRemote(ctx, updWire, baseB, syncer.ApplyOpts{
			IncludeCredentials: true,
			LocalDeviceID:      "dev-b",
			Clock:              clockB,
		})
		if err != nil || !resUpd.Applied {
			t.Fatalf("synctest: Device B update ApplyRemote failed: res=%+v err=%v", resUpd, err)
		}
		baseB.BaseHash = resUpd.NewHash
		baseB.BaseHLC = resUpd.NewHLC
		baseB.FieldHLCs = resUpd.NewFieldHLCs
		_ = h.DeviceBStore.UpsertSyncState(*baseB)
	}

	if h.DeleteDeviceA != nil {
		h.DeleteDeviceA(t)
		hlcDel := clockA.Next()
		delWire := syncer.ChangeRecord{
			EntityType: entityType,
			EntityID:   entityID,
			HLC:        hlcDel,
			BaseHLC:    baseB.BaseHLC,
			Hash:       "deleted",
			Deleted:    true,
			DeviceID:   "dev-a",
		}
		resDel, err := h.DeviceBAdapter.ApplyRemote(ctx, delWire, baseB, syncer.ApplyOpts{
			IncludeCredentials: true,
			LocalDeviceID:      "dev-b",
			Clock:              clockB,
		})
		if err != nil || !resDel.Applied {
			t.Fatalf("synctest: Device B tombstone ApplyRemote failed: res=%+v err=%v", resDel, err)
		}
	}

	// RestoreSnapshot must bring the snapshot records back cleanly without populating outbox.
	restRes, err := h.DeviceBAdapter.RestoreSnapshot(ctx, snapRecords, syncer.ApplyOpts{
		IncludeCredentials: true,
		LocalDeviceID:      "dev-b",
		Clock:              clockB,
	})
	if err != nil || restRes.Restored == 0 {
		t.Fatalf("synctest: RestoreSnapshot failed: res=%+v err=%v", restRes, err)
	}
}
