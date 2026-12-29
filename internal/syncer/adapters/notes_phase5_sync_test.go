package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

// TestNotesPhase5AttachmentMetaMultiDeviceSync 验证附件便携元信息双端同步、本机固定状态隔离与 0 字节防回环。
func TestNotesPhase5AttachmentMetaMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	applyNotesMigrationsToV3(t, devA.st)
	applyNotesMigrationsToV3(t, devB.st)

	n, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "带图笔记", Content: "![a](/api/notes/assets/a.png)"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	att, err := devA.st.NotesStore().RegisterAttachment(modnotes.NoteAttachment{
		NoteID:          n.ID,
		Filename:        "a.png",
		OriginalName:    "架构图.png",
		Kind:            "image",
		SizeBytes:       2048,
		SHA256:          modnotes.SHA256Hex([]byte("demo-image")),
		ProtectionScope: "plain",
		OfflinePinned:   true, // 本机状态，不应同步给 B
	})
	if err != nil {
		t.Fatalf("register attachment: %v", err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	gotB, err := devB.st.NotesStore().GetAttachment(att.ID)
	if err != nil || gotB.OriginalName != "架构图.png" || gotB.OfflinePinned {
		t.Fatalf("expected synced attachment meta on B without local offline_pinned, got %+v err=%v", gotB, err)
	}

	// 二次同步验证 0 字节防回环。
	repB2, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if m := repB2.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte convergence after Phase 5 sync, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}
}
