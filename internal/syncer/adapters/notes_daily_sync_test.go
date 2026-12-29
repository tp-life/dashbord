package adapters_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/modules/notes"
)

// Two devices append flash notes to the same day offline: the deterministic daily note and folder
// IDs make them one note (plus at most a conflict copy for the concurrent body), nothing is lost,
// the daily settings sync without touching the local image store, and a second sync uploads 0 bytes.
func TestNotesSync_DailyNoteDeterministic(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	// 每日追加现已与收件箱同事务写入，按真实工作台启动流程对两端执行模块迁移。
	applyNotesMigrationsToV3(t, devA.st)
	applyNotesMigrationsToV3(t, devB.st)
	ctx := context.Background()
	nmA := notes.NewWithStore(devA.st.NotesStore(), filepath.Join(t.TempDir(), "notesA"))
	nmB := notes.NewWithStore(devB.st.NotesStore(), filepath.Join(t.TempDir(), "notesB"))

	nsB, _ := devB.st.NotesStore().GetNotesSettings()
	nsB.ImageStore = notes.ImageStore{Type: notes.ImageStoreS3, Bucket: "b-images", Endpoint: "https://img.b.example", SecretKey: "b-secret"}
	_ = devB.st.NotesStore().SaveNotesSettings(nsB)
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.DailyFolderTitle, nsA.ClipTemplate = "日记", "- {{time}} {{note}}"
	_ = devA.st.NotesStore().SaveNotesSettings(nsA)

	if _, err := nmA.AppendFlashNote(nil, &notes.FlashNote{Date: "2026-12-14", Time: "09:00", Note: "来自 A"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := nmB.AppendFlashNote(nil, &notes.FlashNote{Date: "2026-12-14", Time: "10:00", Note: "来自 B"}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	dayID, rootID := notes.DailyNoteID("2026-12-14"), notes.DailyNotesRootID()
	for label, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		list, _ := st.NotesStore().ListAllNotesForSync()
		roots, days, all := 0, 0, ""
		for _, n := range list {
			if n.ID == rootID {
				roots++
			}
			if n.ID == dayID {
				days++
			}
			full, _ := st.NotesStore().GetNote(n.ID)
			all += full.Content
		}
		if roots != 1 || days != 1 || len(list) > 3 {
			t.Fatalf("device %s: roots=%d days=%d notes=%d", label, roots, days, len(list))
		}
		if !strings.Contains(all, "来自 A") || !strings.Contains(all, "来自 B") {
			t.Fatalf("device %s lost a flash note: %q", label, all)
		}
	}
	got, _ := devB.st.NotesStore().GetNotesSettings()
	if got.DailyFolderTitle != "日记" || got.ClipTemplate != "- {{time}} {{note}}" || got.ImageStore.Bucket != "b-images" || got.ImageStore.SecretKey != "b-secret" {
		t.Fatalf("B settings after sync: %+v", got)
	}

	be.ResetStats()
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync uploaded %d bytes", be.UploadedBytes)
	}
}
