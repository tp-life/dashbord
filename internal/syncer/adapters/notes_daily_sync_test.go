package adapters_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"github.com/tp-life/dashbord/modules/notes"
)

// Two devices append flash notes to the same day offline: the deterministic daily note and folder
// IDs make them one note (plus at most a conflict copy for the concurrent body), nothing is lost,
// the daily settings sync without touching the local image store, and a second sync uploads 0 bytes.
func TestNotesSync_DailyNoteDeterministic(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Notes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()
	nmA := notes.NewWithStore(devA.st.NotesStore(), filepath.Join(t.TempDir(), "notesA"))
	nmB := notes.NewWithStore(devB.st.NotesStore(), filepath.Join(t.TempDir(), "notesB"))

	nsB, _ := devB.st.GetNotesSettings()
	nsB.ImageStore = store.ImageStore{Type: store.ImageStoreS3, Bucket: "b-images", Endpoint: "https://img.b.example", SecretKey: "b-secret"}
	_ = devB.st.SaveNotesSettings(nsB)
	nsA, _ := devA.st.GetNotesSettings()
	nsA.DailyFolderTitle, nsA.ClipTemplate = "日记", "- {{time}} {{note}}"
	_ = devA.st.SaveNotesSettings(nsA)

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

	dayID, rootID := store.DailyNoteID("2026-12-14"), store.DailyNotesRootID()
	for label, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		list, _ := st.ListAllNotesForSync()
		roots, days, all := 0, 0, ""
		for _, n := range list {
			if n.ID == rootID {
				roots++
			}
			if n.ID == dayID {
				days++
			}
			full, _ := st.GetNote(n.ID)
			all += full.Content
		}
		if roots != 1 || days != 1 || len(list) > 3 {
			t.Fatalf("device %s: roots=%d days=%d notes=%d", label, roots, days, len(list))
		}
		if !strings.Contains(all, "来自 A") || !strings.Contains(all, "来自 B") {
			t.Fatalf("device %s lost a flash note: %q", label, all)
		}
	}
	got, _ := devB.st.GetNotesSettings()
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
