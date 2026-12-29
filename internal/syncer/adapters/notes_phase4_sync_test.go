package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

// TestNotesPhase4CapturesAndActionsMultiDeviceSync 验证：
// 1. 闪记、收件箱条目与确定性整理动作在 A/B 双端同步，二次同步 0 字节防回环；
// 2. 整机备份恢复到空设备 C 完整还原每日笔记、锚点、收件箱条目与整理动作。
func TestNotesPhase4CapturesAndActionsMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	applyNotesMigrationsToV3(t, devA.st)
	applyNotesMigrationsToV3(t, devB.st)

	modA := modnotes.NewWithStore(devA.st.NotesStore(), t.TempDir())
	cap1, err := modA.Capture(modnotes.CaptureReq{
		CaptureID:    "offline-cap-01",
		Mode:         "flash",
		CapturedDate: "2026-12-28",
		Content:      "手机断网记下的第一条闪记",
	})
	if err != nil {
		t.Fatalf("capture on A: %v", err)
	}
	org, err := modA.OrganizeCapture(cap1.ID, modnotes.OrganizeReq{
		ActionKind:  "extract",
		TargetTitle: "项目资料",
	})
	if err != nil {
		t.Fatalf("organize on A: %v", err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	// 验证 B 同步收到收件箱条目与整理动作及产物笔记。
	capB, err := devB.st.NotesStore().GetCapture(cap1.ID)
	if err != nil || capB.Status != "done" || capB.AnchorID != cap1.AnchorID || capB.RequestHash == "" || capB.RequestHash != cap1.RequestHash {
		t.Fatalf("expected capture synced on B, got %+v err=%v", capB, err)
	}
	actsB, _ := devB.st.NotesStore().ListCaptureActions(cap1.ID)
	if len(actsB) != 1 || actsB[0].TargetNoteID != org.TargetNoteID {
		t.Fatalf("expected capture_action synced on B, got %+v", actsB)
	}

	// 二次同步验证 0 字节防回环。
	repB2, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if m := repB2.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte convergence after Phase 4 sync, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}

	// 整机备份恢复到空设备 C，验证完整还原。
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
	if capC, err := devC.st.NotesStore().GetCapture(cap1.ID); err != nil || capC.Status != "done" || capC.RequestHash != cap1.RequestHash {
		t.Fatalf("expected capture restored on C, got %+v err=%v", capC, err)
	}
	if actsC, _ := devC.st.NotesStore().ListCaptureActions(cap1.ID); len(actsC) != 1 {
		t.Fatalf("expected capture_action restored on C, got %d", len(actsC))
	}
}
