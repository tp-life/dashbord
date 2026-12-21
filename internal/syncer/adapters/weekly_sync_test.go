package adapters_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
	"github.com/tp-life/dashbord/modules/notes"
)

func TestPreferencesSync_WeeklyReviewRoundtrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Preferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()

	// Device A enables weekly review with custom schedule & sets machine-local flag.
	cfgA := store.WeeklyReviewSettings{
		AutoEnabled:  true,
		Weekday:      0, // Sunday
		Hour:         21,
		Minute:       30,
		ParentNoteID: store.WeeklyReviewRootID(),
		Modules:      []string{"practice", "notes", "warnings"},
	}
	if err := devA.st.SaveWeeklyReviewSettings(cfgA); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveWeeklyReviewLocal(store.WeeklyReviewLocal{
		AutoGenOnThisDevice: true,
		LastAutoWeek:        "2026-W49",
	}); err != nil {
		t.Fatal(err)
	}

	// Device B keeps AutoGenOnThisDevice=false locally.
	if err := devB.st.SaveWeeklyReviewLocal(store.WeeklyReviewLocal{
		AutoGenOnThisDevice: false,
	}); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// B receives weekly_review settings.
	cfgB, err := devB.st.GetWeeklyReviewSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !cfgB.AutoEnabled || cfgB.Hour != 21 || cfgB.Minute != 30 || len(cfgB.Modules) != 3 {
		t.Fatalf("weekly_review settings did not sync to B: %+v", cfgB)
	}

	// B's machine-local weekly_review_local must NOT be overwritten by A!
	locB, err := devB.st.GetWeeklyReviewLocal()
	if err != nil {
		t.Fatal(err)
	}
	if locB.AutoGenOnThisDevice || locB.LastAutoWeek != "" {
		t.Fatalf("weekly_review_local leaked across devices! got %+v", locB)
	}

	// Second sync on both devices must upload 0 bytes (no re-emit).
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes on second sync, got %d", be.UploadedBytes)
	}

	// Device backup & restore roundtrip onto fresh Device C.
	bk, err := devA.eng.CreateDeviceBackup(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	devC := newPrefsTestDevice(t, be, "Mac-C", mods)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	restored, _ := devC.st.GetWeeklyReviewSettings()
	if !restored.AutoEnabled || restored.Hour != 21 || restored.Minute != 30 || len(restored.Modules) != 3 {
		t.Fatalf("backup restore failed for weekly_review: %+v", restored)
	}
}

func TestNotesSync_WeeklyReviewDeterministicNoDuplicate(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Notes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewNotesAdapter(devA.st))
	devB.eng.Register(adapters.NewNotesAdapter(devB.st))
	ctx := context.Background()

	nmA := notes.NewWithStore(devA.st.NotesStore(), filepath.Join(t.TempDir(), "notesA"))
	nmB := notes.NewWithStore(devB.st.NotesStore(), filepath.Join(t.TempDir(), "notesB"))

	rootID := store.WeeklyReviewRootID()
	weekID := store.WeeklyReviewNoteID("2026-W49")

	// Both devices offline independently generate the same week's review using deterministic UUIDv5 IDs.
	if _, err := nmA.CreateFromMarkdownWithID(rootID, "", "周报", "# 周报\n", false, "每周回顾"); err != nil {
		t.Fatal(err)
	}
	if _, err := nmA.CreateFromMarkdownWithID(weekID, rootID, "周报 · 2026-W49", "# 每周回顾 · 2026-W49\n\n来自设备 A 的汇总\n", true, "每周回顾"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := nmB.CreateFromMarkdownWithID(rootID, "", "周报", "# 周报\n", false, "每周回顾"); err != nil {
		t.Fatal(err)
	}
	if _, err := nmB.CreateFromMarkdownWithID(weekID, rootID, "周报 · 2026-W49", "# 每周回顾 · 2026-W49\n\n来自设备 B 的汇总\n", true, "每周回顾"); err != nil {
		t.Fatal(err)
	}

	// Sync A, then B, then A so both converge.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify there is only ONE root "周报" note and ONE "周报 · 2026-W49" note on both devices (no duplicates!).
	for label, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		list, err := st.ListNotes("")
		if err != nil {
			t.Fatal(err)
		}
		roots, weeks := 0, 0
		for _, n := range list {
			if n.ID == rootID || n.Title == "周报" {
				roots++
			}
			if n.ID == weekID || n.Title == "周报 · 2026-W49" {
				weeks++
			}
		}
		if roots != 1 || weeks != 1 {
			t.Fatalf("device %s expected 1 root and 1 week note, got roots=%d weeks=%d (total notes=%d)", label, roots, weeks, len(list))
		}
	}

	// Verify 0-byte second sync after convergence.
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after convergence, got %d", be.UploadedBytes)
	}
}
