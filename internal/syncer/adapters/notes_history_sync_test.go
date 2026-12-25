package adapters_test

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
	modschedule "dashbord/modules/schedule"
)

func TestNotesTrashAndRevisionsMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	wiredB := wireDevice(t, devB) // schedule unlinks purged notes (notes.purged)

	// 1. A creates parent + child, syncs to B.
	parent, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "Roadmap", Content: "initial body"})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	child, err := devA.st.NotesStore().CreateNote(modnotes.Note{ParentID: parent.ID, Title: "Subpage", Content: "sub body"})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	// Link a schedule event on B to parent.
	evB, err := devB.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{
		Title: "Review", StartAt: time.Now().UTC(), EndAt: time.Now().UTC().Add(time.Hour), NoteID: parent.ID,
	})
	if err != nil {
		t.Fatalf("create schedule event: %v", err)
	}

	// 2. A trashes parent (with child) -> sync -> B sees batch in trash, schedule ref intact!
	batchID, count, err := devA.st.NotesStore().TrashNote(parent.ID, "Mac-A")
	if err != nil || count != 2 {
		t.Fatalf("trash on A: count=%d err=%v", count, err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A trash: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B trash: %v", err)
	}

	if listB, _ := devB.st.NotesStore().ListNotes(""); len(listB) != 0 {
		t.Fatalf("expected 0 active notes on B after A trashed, got %d", len(listB))
	}
	batchesB, err := devB.st.NotesStore().ListTrashBatches()
	if err != nil || len(batchesB) != 1 || batchesB[0].BatchID != batchID || batchesB[0].Count != 2 {
		t.Fatalf("expected batch %s on B, got %+v err=%v", batchID, batchesB, err)
	}
	if gotEv, _ := devB.st.ScheduleStore().GetScheduleEvent(evB.ID); gotEv.NoteID != parent.ID {
		t.Fatalf("schedule ref must NOT be cleared on trash, got %q", gotEv.NoteID)
	}

	// 3. B restores batch -> sync -> A sees both active again!
	if _, err := devB.st.NotesStore().RestoreTrashBatch(batchID); err != nil {
		t.Fatalf("restore on B: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B restore: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A restore: %v", err)
	}
	if listA, _ := devA.st.NotesStore().ListNotes(""); len(listA) != 2 {
		t.Fatalf("expected 2 active notes on A after B restored, got %d", len(listA))
	}

	// 4. Offline concurrent: A trashes parent while B edits parent's body -> BOTH preserved!
	if _, _, err := devA.st.NotesStore().TrashNote(parent.ID, "Mac-A"); err != nil {
		t.Fatalf("A trash: %v", err)
	}
	edited := "edited offline on B"
	if _, err := devB.st.NotesStore().UpdateNote(parent.ID, modnotes.NotePatch{Content: &edited}); err != nil {
		t.Fatalf("B edit: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("engA sync: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("engB sync: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("engA pull merged: %v", err)
	}
	nA, err := devA.st.NotesStore().GetNote(parent.ID)
	if err != nil || nA.DeletedAt == nil || nA.Content != edited {
		t.Fatalf("expected A to have trashed note with B's edited body, got deleted=%v content=%q", nA.DeletedAt, nA.Content)
	}
	nB, err := devB.st.NotesStore().GetNote(parent.ID)
	if err != nil || nB.DeletedAt == nil || nB.Content != edited {
		t.Fatalf("expected B to have trashed note with B's edited body, got deleted=%v content=%q", nB.DeletedAt, nB.Content)
	}

	// 5. Local revisions are NOT synced and produce 0 uploaded bytes on second sync.
	if _, _, err := devA.st.NotesStore().SaveNoteRevision(child.ID, "Subpage", "", "manual snapshot", nil, "manual", "本地备份"); err != nil {
		t.Fatalf("save rev: %v", err)
	}
	resA, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync A: %v", err)
	}
	if m := resA.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte no-reemit after local revision, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}
	if revsB, _ := devB.st.NotesStore().ListNoteRevisions(child.ID); len(revsB) != 0 {
		t.Fatalf("local revisions must never sync to B, got %d", len(revsB))
	}

	// 6. Snapshot roundtrip preserves trash state!
	na := newNotesAdapter(devA.st)
	snap, err := na.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatalf("export snap: %v", err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	nc := newNotesAdapter(devC.st)
	if _, err := nc.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("restore snap: %v", err)
	}
	restoredParent, err := devC.st.NotesStore().GetNote(parent.ID)
	if err != nil || restoredParent.DeletedAt == nil {
		t.Fatalf("snapshot restore must preserve trash state, got deleted=%v err=%v", restoredParent.DeletedAt, err)
	}

	// 7. Concurrent restore on B vs permanent purge on A -> tombstone wins & B clears schedule ref & keeps local safety rev!
	if _, err := devB.st.NotesStore().RestoreTrashBatch(nB.TrashBatch); err != nil {
		t.Fatalf("B restore: %v", err)
	}
	if _, _, err := devA.st.NotesStore().PurgeNote(parent.ID); err != nil {
		t.Fatalf("A purge: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A purge: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B purge: %v", err)
	}
	if _, err := devB.st.NotesStore().GetNote(parent.ID); err == nil {
		t.Fatalf("expected tombstone to win on B")
	}
	wiredB.settle()
	if gotEv, _ := devB.st.ScheduleStore().GetScheduleEvent(evB.ID); gotEv.NoteID != "" {
		t.Fatalf("expected B schedule ref cleared after remote tombstone, got %q", gotEv.NoteID)
	}
	if revsParentB, _ := devB.st.NotesStore().ListNoteRevisions(parent.ID); len(revsParentB) == 0 {
		t.Fatalf("expected B to retain local pre-delete safety revision after remote tombstone")
	}
}
