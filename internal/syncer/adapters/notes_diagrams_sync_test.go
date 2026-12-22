package adapters_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	"github.com/tp-life/workbench/syncer"
)

func assertZeroSecondNotesSync(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for i, d := range devs {
		res, err := d.eng.RunSync(context.Background(), nil)
		if err != nil {
			t.Fatalf("second sync dev[%d]: %v", i, err)
		}
		if m := res.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
			t.Fatalf("expected 0 pushed/pulled on converged sync for dev[%d], got pushed=%d pulled=%d", i, m.Pushed, m.Pulled)
		}
	}
}

func TestNoteDiagramsBidirectionalSyncAndZeroLoop(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "dev-A", mods)
	devB := newTestDevice(t, be, "dev-B", mods)

	// Weak reference: diagram can even reference a note ID created separately or out-of-order.
	n, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "架构文档", Content: "初稿"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:     n.ID,
		Title:      "订单系统架构图",
		Kind:       "x6",
		SceneJSON:  `{"schemaVersion":1,"cells":[{"id":"n1","shape":"arch-node"}]}`,
		PreviewSVG: `<svg viewBox="0 0 120 60"><rect width="120" height="60"/></svg>`,
		Width:      120,
		Height:     60,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Also test weak reference to a non-existent note ID (simulating out-of-order sync).
	orphanRef, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:     "missing-note-id-weak-ref",
		Title:      "悬空弱引用图",
		Kind:       "x6",
		SceneJSON:  `{"schemaVersion":1,"cells":[]}`,
		PreviewSVG: `<svg viewBox="0 0 20 20"></svg>`,
	})
	if err != nil {
		t.Fatal(err)
	}

	syncNotes(t, devA, devB)

	gotB, err := devB.st.NotesStore().GetNoteDiagram(d.ID)
	if err != nil {
		t.Fatalf("devB missing diagram: %v", err)
	}
	if gotB.Title != d.Title || gotB.SceneJSON != d.SceneJSON || gotB.PreviewSVG != d.PreviewSVG || gotB.Width != 120 || gotB.Height != 60 {
		t.Fatalf("diagram mismatch on devB: got=%+v want=%+v", gotB, d)
	}
	if _, err := devB.st.NotesStore().GetNoteDiagram(orphanRef.ID); err != nil {
		t.Fatalf("devB should accept weak-ref diagram: %v", err)
	}

	// Zero-byte second sync (no re-emit loop)
	assertZeroSecondNotesSync(t, devA, devB)

	// Device B updates diagram -> syncs back to A
	_, err = devB.st.NotesStore().UpdateNoteDiagram(modnotes.NoteDiagram{
		ID:         d.ID,
		NoteID:     n.ID,
		Title:      "订单系统架构图 v2",
		Kind:       modnotes.DiagramKindExcalidraw, // editing a legacy X6 board converts it
		SceneJSON:  `{"type":"excalidraw","version":2,"elements":[{"id":"n1"},{"id":"n2"}]}`,
		PreviewSVG: `<svg viewBox="0 0 200 80"><rect width="200" height="80"/></svg>`,
		Width:      200,
		Height:     80,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devB, devA)

	gotA, err := devA.st.NotesStore().GetNoteDiagram(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotA.Title != "订单系统架构图 v2" || gotA.Width != 200 || gotA.Kind != modnotes.DiagramKindExcalidraw || !strings.Contains(gotA.SceneJSON, "elements") {
		t.Fatalf("devA did not receive B update: %+v", gotA)
	}
	assertZeroSecondNotesSync(t, devA, devB)

	// Device A purges diagram -> devB deletes it too
	if err := devA.st.NotesStore().PurgeNoteDiagram(orphanRef.ID); err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devA, devB)
	if _, err := devB.st.NotesStore().GetNoteDiagram(orphanRef.ID); !errors.Is(err, modnotes.ErrNotFound) {
		t.Fatalf("expected purged diagram to be deleted on devB, err=%v", err)
	}
	assertZeroSecondNotesSync(t, devA, devB)
}

func TestNoteDiagramsOfflineConcurrentConflictAndLockedSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "dev-A", mods)
	devB := newTestDevice(t, be, "dev-B", mods)

	d, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:     "note-1",
		Title:      "初始图",
		Kind:       "x6",
		SceneJSON:  `{"cells":[{"id":"base"}]}`,
		PreviewSVG: `<svg viewBox="0 0 10 10"></svg>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devA, devB)
	assertZeroSecondNotesSync(t, devA, devB)

	// Both devices modify the same diagram offline (B slightly later)
	if _, err := devA.st.NotesStore().UpdateNoteDiagram(modnotes.NoteDiagram{
		ID:         d.ID,
		Title:      "A 的离线修改",
		SceneJSON:  `{"cells":[{"id":"from-A"}]}`,
		PreviewSVG: `<svg viewBox="0 0 10 10"><text>A</text></svg>`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := devB.st.NotesStore().UpdateNoteDiagram(modnotes.NoteDiagram{
		ID:         d.ID,
		Title:      "B 的离线修改",
		SceneJSON:  `{"cells":[{"id":"from-B"}]}`,
		PreviewSVG: `<svg viewBox="0 0 10 10"><text>B</text></svg>`,
	}, nil); err != nil {
		t.Fatal(err)
	}

	syncNotes(t, devA, devB, devA)

	// Both devices must converge to the exact same state and record a conflict trail
	finA, _ := devA.st.NotesStore().GetNoteDiagram(d.ID)
	finB, _ := devB.st.NotesStore().GetNoteDiagram(d.ID)
	if finA.Title != finB.Title || finA.SceneJSON != finB.SceneJSON {
		t.Fatalf("devices did not converge:\nA=%+v\nB=%+v", finA, finB)
	}
	assertZeroSecondNotesSync(t, devA, devB)

	// Sealed (encrypted) diagram syncs ciphertext verbatim without plaintext
	sealed, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:   "locked-note-1",
		Kind:     "x6",
		LockIter: 600000,
		LockSalt: []byte("0123456789abcdef"),
		LockData: []byte("ciphertext-payload-bytes"),
	})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devA, devB)
	sealedB, err := devB.st.NotesStore().GetNoteDiagram(sealed.ID)
	if err != nil {
		t.Fatalf("devB missing sealed diagram: %v", err)
	}
	if !sealedB.Locked || sealedB.LockIter != 600000 || string(sealedB.LockData) != "ciphertext-payload-bytes" || sealedB.SceneJSON != "" {
		t.Fatalf("unexpected sealed diagram on devB: %+v", sealedB)
	}
	assertZeroSecondNotesSync(t, devA, devB)
}

func TestNoteDiagramsSnapshotAndBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "dev-A", mods)
	devC := newTestDevice(t, be, "dev-C", mods)

	d1, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:     "note-snap",
		Title:      "快照架构图 v1",
		Kind:       "x6",
		SceneJSON:  `{"cells":[{"id":"v1"}]}`,
		PreviewSVG: `<svg viewBox="0 0 100 50"><text>v1</text></svg>`,
		Width:      100,
		Height:     50,
	})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devA)

	// Create full device backup
	if _, err := devA.eng.CreateDeviceBackup(ctx, false); err != nil {
		t.Fatalf("create backup: %v", err)
	}

	// Mutate d1 and create an extra diagram d2 after snapshot/backup
	if _, err := devA.st.NotesStore().UpdateNoteDiagram(modnotes.NoteDiagram{
		ID:         d1.ID,
		Title:      "快照架构图 v2",
		SceneJSON:  `{"cells":[{"id":"v2"}]}`,
		PreviewSVG: `<svg viewBox="0 0 100 50"><text>v2</text></svg>`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	d2, err := devA.st.NotesStore().CreateNoteDiagram(modnotes.NoteDiagram{
		NoteID:     "note-snap",
		Title:      "后续新增图",
		Kind:       "x6",
		SceneJSON:  `{"cells":[{"id":"extra"}]}`,
		PreviewSVG: `<svg viewBox="0 0 10 10"></svg>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, devA)

	// Restore earliest module snapshot on devA -> d1 back to v1, d2 removed
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("list snapshots: err=%v len=%d", err, len(snaps))
	}
	oldest := snaps[len(snaps)-1]
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, oldest.Key); err != nil {
		t.Fatalf("restore module snapshot: %v", err)
	}
	got1, err := devA.st.NotesStore().GetNoteDiagram(d1.ID)
	if err != nil || got1.Title != "快照架构图 v1" {
		t.Fatalf("snapshot restore mismatch: got=%+v err=%v", got1, err)
	}
	if _, err := devA.st.NotesStore().GetNoteDiagram(d2.ID); !errors.Is(err, modnotes.ErrNotFound) {
		t.Fatalf("expected post-snapshot diagram d2 removed, err=%v", err)
	}

	// Restore device backup on fresh devC -> d1 present as v1
	backups, err := devC.eng.ListDeviceBackups(ctx)
	if err != nil || len(backups) == 0 {
		t.Fatalf("list backups: err=%v len=%d", err, len(backups))
	}
	if _, err := devC.eng.RestoreDeviceBackup(ctx, backups[0].Key, []string{store.SyncModNotes}); err != nil {
		t.Fatalf("restore backup on devC: %v", err)
	}
	gotC, err := devC.st.NotesStore().GetNoteDiagram(d1.ID)
	if err != nil || gotC.Title != "快照架构图 v1" || gotC.Width != 100 {
		t.Fatalf("backup restore on devC mismatch: got=%+v err=%v", gotC, err)
	}
}
