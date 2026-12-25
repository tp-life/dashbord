package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modwarnings "dashbord/modules/warnings"
)

func TestWarningsMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModWarnings: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	wiredB := wireDevice(t, devB) // warnings asks notes.meta.v1 whether source notes exist
	devA.eng.Register(newWarningsAdapter(devA.st))
	devB.eng.Register(newWarningsAdapter(devB.st))

	// 1. A creates a note-sourced warning referencing a note that does NOT exist on B (weak FK!).
	w, err := devA.st.WarningsStore().CreateWarning(modwarnings.Warning{
		Text:         "上线前先跑数据库迁移",
		Level:        modwarnings.WarningLevelCritical,
		Scenes:       []string{"deploy"},
		SourceKind:   modwarnings.WarningSourceNote,
		SourceNoteID: "non-existent-note-id",
	})
	if err != nil {
		t.Fatalf("create warning: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	gotB, err := wiredB.warnings.Store().GetWarning(w.ID)
	if err != nil || gotB.Text != w.Text || !gotB.SourceNoteDeleted {
		t.Fatalf("expected warning on B with SourceNoteDeleted=true, got %+v err=%v", gotB, err)
	}

	// 2. Both A and B offline click "我又犯了" -> both events preserved, relapse counts SUM to 2!
	if _, _, err := devA.st.WarningsStore().AddWarningEvent(w.ID, modwarnings.WarningEventRelapse, "周五忘了跑", nil); err != nil {
		t.Fatalf("relapse A: %v", err)
	}
	if _, _, err := devB.st.WarningsStore().AddWarningEvent(w.ID, modwarnings.WarningEventRelapse, "周六又忘了", nil); err != nil {
		t.Fatalf("relapse B: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A relapses: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B relapses: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A pull B relapse: %v", err)
	}
	wA, _ := devA.st.WarningsStore().GetWarning(w.ID)
	wB, _ := devB.st.WarningsStore().GetWarning(w.ID)
	if wA.RelapseCount != 2 || wB.RelapseCount != 2 {
		t.Fatalf("expected relapse count 2 on both devices, got A=%d B=%d", wA.RelapseCount, wB.RelapseCount)
	}

	// 3. One side resolves while other side relapses -> deterministic identical status on both devices!
	if _, _, err := devA.st.WarningsStore().AddWarningEvent(w.ID, modwarnings.WarningEventResolve, "已写入 CI 强制门禁", nil); err != nil {
		t.Fatalf("resolve A: %v", err)
	}
	if _, _, err := devB.st.WarningsStore().AddWarningEvent(w.ID, modwarnings.WarningEventRelapse, "最后一次", nil); err != nil {
		t.Fatalf("relapse B2: %v", err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	wA, _ = devA.st.WarningsStore().GetWarning(w.ID)
	wB, _ = devB.st.WarningsStore().GetWarning(w.ID)
	if wA.Status != wB.Status || wA.RelapseCount != 3 || wB.RelapseCount != 3 {
		t.Fatalf("expected deterministic convergence, got A=(%s,%d) B=(%s,%d)", wA.Status, wA.RelapseCount, wB.Status, wB.RelapseCount)
	}

	// 4. Second sync uploads 0 records (zero ping-pong, local ref index excluded).
	devA.st.WarningsStore().RebuildWarningNoteRefs("some-note", `<div data-warning="`+w.ID+`"></div>`)
	repA, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync A: %v", err)
	}
	if m := repA.Modules[store.SyncModWarnings]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0 pushed/pulled on second sync, got %+v", m)
	}

	// 5. Snapshot restore roundtrip preserves full event timeline!
	wa := newWarningsAdapter(devA.st)
	snap, err := wa.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatalf("export snap: %v", err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	wc := newWarningsAdapter(devC.st)
	if _, err := wc.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("restore snap: %v", err)
	}
	wC, err := devC.st.WarningsStore().GetWarning(w.ID)
	if err != nil || wC.RelapseCount != 3 || wC.Status != wA.Status || wC.Reflection != "已写入 CI 强制门禁" {
		t.Fatalf("snapshot restore mismatch: %+v err=%v", wC, err)
	}

	// 6. Delete on A removes warning + events on B.
	if err := devA.st.WarningsStore().DeleteWarning(w.ID); err != nil {
		t.Fatalf("delete A: %v", err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if _, err := devB.st.WarningsStore().GetWarning(w.ID); err == nil {
		t.Fatalf("expected warning deleted on B")
	}
}
