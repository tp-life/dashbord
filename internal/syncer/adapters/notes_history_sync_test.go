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

// TestNotesRevisionsOptionalSyncAndFullBackupRoundtrip 验证 Phase 1 修订可选同步与整机备份：
// 1. 开启历史修订同步后，双向同步并验证二次同步 0 字节防回环；
// 2. 关闭历史修订同步后，绝不生成删除远端历史的墓碑；
// 3. 在关闭历史修订同步的情况下，整机备份恢复到空设备 C 仍可找回所有修订。
func TestNotesRevisionsOptionalSyncAndFullBackupRoundtrip(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)

	// 开启 A、B 的历史修订实时同步。
	setSyncRevs := func(st *store.Store, on bool) {
		ns, err := st.NotesStore().GetNotesSettings()
		if err != nil {
			t.Fatalf("get notes settings: %v", err)
		}
		ns.SyncRevisions = on
		if err := st.NotesStore().SaveNotesSettings(ns); err != nil {
			t.Fatalf("save notes settings: %v", err)
		}
	}
	setSyncRevs(devA.st, true)
	setSyncRevs(devB.st, true)

	note, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "架构方案", Content: "初稿正文"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	rev, created, err := devA.st.NotesStore().SaveNoteRevision(note.ID, note.Title, "", "初稿正文", nil, "manual", "里程碑 v1")
	if err != nil || !created || rev == nil {
		t.Fatalf("save manual rev: created=%v err=%v", created, err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}
	revsB, err := devB.st.NotesStore().ListNoteRevisions(note.ID)
	if err != nil || len(revsB) != 1 || revsB[0].ID != rev.ID || revsB[0].Label != "里程碑 v1" {
		t.Fatalf("expected B to receive synced revision %s, got %+v err=%v", rev.ID, revsB, err)
	}

	// 二次同步必须 0 字节防回环。
	repB2, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if m := repB2.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte convergence after revision sync, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}

	// 关闭 A 的历史修订同步，再次同步后 B 仍必须保留远端修订（不能被发墓碑误删）。
	setSyncRevs(devA.st, false)
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A after disabling revisions: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B after A disabled revisions: %v", err)
	}
	if revsBAfter, _ := devB.st.NotesStore().ListNoteRevisions(note.ID); len(revsBAfter) != 1 {
		t.Fatalf("disabling revision sync on A must NOT delete revisions on B, got %d", len(revsBAfter))
	}

	// 在 A 关闭历史同步的情况下新增一条本地修订，并通过整机备份恢复到空设备 C，验证 C 能找回全部修订。
	revLocal, _, err := devA.st.NotesStore().SaveNoteRevision(note.ID, note.Title, "", "离线修改版", nil, "manual", "本地专属版本")
	if err != nil || revLocal == nil {
		t.Fatalf("save local rev on A: %v", err)
	}
	bundle, err := newNotesAdapter(devA.st).ExportBackup(ctx, modnotes.BackupExportOpts{
		Purpose:          modnotes.PurposeFullBackup,
		IncludeRevisions: true,
	})
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	if _, err := newNotesAdapter(devC.st).RestoreBackup(ctx, bundle, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("RestoreBackup to C: %v", err)
	}
	revsC, err := devC.st.NotesStore().ListNoteRevisions(note.ID)
	if err != nil || len(revsC) != 2 {
		t.Fatalf("expected C to recover both revisions from full backup even with revision sync off, got %d err=%v", len(revsC), err)
	}
}
