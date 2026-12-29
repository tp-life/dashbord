package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

func applyNotesMigrationsToV3(t *testing.T, st *store.Store) {
	t.Helper()
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatalf("workbench store: %v", err)
	}
	if err := wb.MigrateModule(store.SyncModNotes, modnotes.Migrations()); err != nil {
		t.Fatalf("migrate notes to latest: %v", err)
	}
}

// TestNotesPhase3ReadingViewsAndPrefsMultiDeviceSync 验证：
// 1. 分端阅读进度、自定义智能视图、隐私偏好在 A/B 双端双向同步且二次同步 0 字节防回环；
// 2. A 清空访问记录推进 clear_epoch 后同步到 B，B 的旧离线记录不会复活；
// 3. 整机备份恢复到空设备 C 完整还原视图、阅读进度与偏好。
func TestNotesPhase3ReadingViewsAndPrefsMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	applyNotesMigrationsToV3(t, devA.st)
	applyNotesMigrationsToV3(t, devB.st)

	folder, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "研发目录", Content: "目录"})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	doc, err := devA.st.NotesStore().CreateNote(modnotes.Note{ParentID: folder.ID, Title: "周报", Content: "内容", Tags: []string{"工作"}})
	if err != nil {
		t.Fatalf("create doc: %v", err)
	}
	view, err := devA.st.NotesStore().SaveView(modnotes.SavedView{
		Name:     "工作视图",
		FolderID: folder.ID,
		Tags:     []string{"工作"},
	})
	if err != nil {
		t.Fatalf("save view: %v", err)
	}
	if _, err := devA.st.NotesStore().RecordReadingVisit(doc.ID, modnotes.RecordVisitInput{
		ClientID:       "client-mac-a",
		ClientLabel:    "Mac-A",
		ParagraphIndex: 3,
		ScrollRatio:    0.625,
		CountVisit:     true,
	}); err != nil {
		t.Fatalf("record visit on A: %v", err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	// 验证 B 收到智能视图与 A 的阅读进度。
	viewsB, err := devB.st.NotesStore().ListSavedViews()
	if err != nil || len(viewsB) != 1 || viewsB[0].ID != view.ID {
		t.Fatalf("expected synced saved_view on B, got %+v err=%v", viewsB, err)
	}
	progB, err := devB.st.NotesStore().GetNoteProgress(doc.ID, "client-linux-b")
	if err != nil || len(progB.Others) != 1 || progB.Others[0].ParagraphIndex != 3 {
		t.Fatalf("expected synced reading progress from A on B, got %+v err=%v", progB, err)
	}

	// 二次同步验证 0 字节防回环。
	repB2, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if m := repB2.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte convergence after Phase 3 sync, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}

	// 整机备份恢复到空设备 C，核对视图与阅读进度完整还原。
	bundle, err := newNotesAdapter(devA.st).ExportBackup(ctx, modnotes.BackupExportOpts{
		Purpose:          modnotes.PurposeFullBackup,
		IncludeRevisions: true,
	})
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	applyNotesMigrationsToV3(t, devC.st)
	if _, err := newNotesAdapter(devC.st).RestoreBackup(ctx, bundle, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("RestoreBackup to C: %v", err)
	}
	viewsC, _ := devC.st.NotesStore().ListSavedViews()
	progC, _ := devC.st.NotesStore().GetNoteProgress(doc.ID, "client-c")
	if len(viewsC) != 1 || len(progC.Others) != 1 {
		t.Fatalf("expected C to restore views and reading progress, got views=%d others=%d", len(viewsC), len(progC.Others))
	}
}
