package adapters_test

import (
	"context"
	"strings"
	"testing"

	"dashbord/internal/store"
	modbooks "github.com/tp-life/dashbord/modules/books"
	"github.com/tp-life/workbench/syncer"
)

func booksSyncAll(t *testing.T, devs ...*testDevice) {
	t.Helper()
	ctx := context.Background()
	for round := 0; round < 2; round++ {
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatalf("sync: %v", err)
			}
		}
	}
}

func TestBooksMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModBooks: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newBooksAdapter(devA.st))
	devB.eng.Register(newBooksAdapter(devB.st))
	sha := strings.Repeat("ab", 32)

	// 1. Both devices import the same file offline: deterministic ID → one book, no conflict copy.
	bA, created, err := devA.st.BooksStore().ImportBook(modbooks.Book{FileSHA256: sha, Format: "epub", FileName: "dune.epub", Size: 1234, Title: "Dune", Author: "Frank Herbert", OriginDevice: "Mac-A"})
	if err != nil || !created {
		t.Fatalf("import A: %v created=%v", err, created)
	}
	bB, _, err := devB.st.BooksStore().ImportBook(modbooks.Book{FileSHA256: sha, Format: "epub", FileName: "dune.epub", Size: 1234, Title: "Dune", Author: "Frank Herbert", OriginDevice: "Linux-B"})
	if err != nil || bB.ID != bA.ID {
		t.Fatalf("import B: %v id=%s want %s", err, bB.ID, bA.ID)
	}
	booksSyncAll(t, devA, devB)
	listA, _ := devA.st.BooksStore().ListBooks(modbooks.BookFilter{})
	listB, _ := devB.st.BooksStore().ListBooks(modbooks.BookFilter{})
	if len(listA) != 1 || len(listB) != 1 {
		t.Fatalf("expected one book on each device, got A=%d B=%d", len(listA), len(listB))
	}

	// 2. Offline concurrent edits of independent fields merge (status on A, rating + tag on B).
	finished := modbooks.BookStatusFinished
	if _, err := devA.st.BooksStore().UpdateBook(bA.ID, modbooks.BookPatch{Status: &finished, Tags: &[]string{"科幻"}}); err != nil {
		t.Fatal(err)
	}
	five := 5
	if _, err := devB.st.BooksStore().UpdateBook(bA.ID, modbooks.BookPatch{Rating: &five, Tags: &[]string{"经典"}}); err != nil {
		t.Fatal(err)
	}
	booksSyncAll(t, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		b, err := d.st.BooksStore().GetBook(bA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if b.Status != modbooks.BookStatusFinished || b.Rating != 5 || b.FinishedAt == nil || strings.Join(b.Tags, ",") != "科幻,经典" {
			t.Fatalf("%s: field merge lost data: status=%s rating=%d finished=%v tags=%v", name, b.Status, b.Rating, b.FinishedAt, b.Tags)
		}
	}

	// 3. Per-device progress: both devices keep their own position and see the other's.
	if _, err := devA.st.BooksStore().SaveBookProgress(bA.ID, "dev-a", "Mac-A", "epubcfi(/6/4!/4/2)", 0.25, "第一章"); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.BooksStore().SaveBookProgress(bA.ID, "dev-b", "Linux-B", "epubcfi(/6/10!/4/2)", 0.6, "第五章"); err != nil {
		t.Fatal(err)
	}
	// 4. Annotations added on both sides offline; reading time on both devices.
	ha, err := devA.st.BooksStore().CreateBookAnnotation(modbooks.BookAnnotation{BookID: bA.ID, Color: "green", Style: "underline", Locator: "epubcfi(/6/4!/4/2,/1:0,/1:10)", Exact: "I must not fear.", Note: "恐惧是思维杀手"})
	if err != nil {
		t.Fatal(err)
	}
	hb, err := devB.st.BooksStore().CreateBookAnnotation(modbooks.BookAnnotation{BookID: bA.ID, Color: "red", Locator: "epubcfi(/6/10!/4/2,/1:0,/1:5)", Exact: "The spice must flow."})
	if err != nil {
		t.Fatal(err)
	}
	_ = devA.st.BooksStore().AddBookReading("2026-12-15", "dev-a", bA.ID, 600, 12)
	_ = devB.st.BooksStore().AddBookReading("2026-12-15", "dev-b", bA.ID, 300, 5)
	booksSyncAll(t, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		b, _ := d.st.BooksStore().GetBook(bA.ID)
		if len(b.Progress) != 2 {
			t.Fatalf("%s: expected 2 progress rows, got %+v", name, b.Progress)
		}
		anns, _ := d.st.BooksStore().ListBookAnnotations(bA.ID)
		if len(anns) != 2 {
			t.Fatalf("%s: expected 2 annotations, got %d", name, len(anns))
		}
		tot, _ := d.st.BooksStore().ListBookReadingTotals("2026-12-01")
		if len(tot) != 1 || tot[0].Seconds != 900 || tot[0].Pages != 17 {
			t.Fatalf("%s: reading totals should sum devices, got %+v", name, tot)
		}
	}

	// 5. Edit + delete propagate.
	purple := "purple"
	if _, err := devB.st.BooksStore().UpdateBookAnnotation(ha.ID, modbooks.BookAnnotationPatch{Color: &purple}); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.BooksStore().DeleteBookAnnotation(hb.ID); err != nil {
		t.Fatal(err)
	}
	booksSyncAll(t, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		anns, _ := d.st.BooksStore().ListBookAnnotations(bA.ID)
		if len(anns) != 1 || anns[0].ID != ha.ID || anns[0].Color != "purple" || anns[0].Note != "恐惧是思维杀手" {
			t.Fatalf("%s: edit/delete did not propagate: %+v", name, anns)
		}
	}
	for _, d := range []*testDevice{devA, devB} {
		if cs, _ := d.st.ListSyncConflictsFiltered(true, store.SyncModBooks); len(cs) != 0 {
			t.Fatalf("unexpected conflicts: %+v", cs)
		}
	}

	// 6. Machine-local file state never syncs.
	_ = devA.st.BooksStore().RegisterBookFile(sha, "watch", "/home/a/Books/dune.epub")
	// 7. Second sync is quiet (no ping-pong).
	for _, d := range []*testDevice{devA, devB} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := rep.Modules[store.SyncModBooks]; m.Pushed != 0 || m.Pulled != 0 {
			t.Fatalf("expected quiet second sync, got %+v", m)
		}
	}
	if f, err := devB.st.BooksStore().GetBookFile(sha); err == nil && f.LocalPath != "" {
		t.Fatalf("local path leaked to B: %+v", f)
	}

	// 8. Snapshot restore round trip keeps book, annotation, both progress rows and stats.
	snap, err := newBooksAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range snap {
		if strings.Contains(string(r.Payload), "/home/a/Books") {
			t.Fatalf("snapshot contains a local path: %s", r.Payload)
		}
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	if _, err := newBooksAdapter(devC.st).RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	bC, err := devC.st.BooksStore().GetBook(bA.ID)
	if err != nil || bC.Rating != 5 || len(bC.Progress) != 2 || bC.Counts.Notes != 1 {
		t.Fatalf("restore mismatch: %+v err=%v", bC, err)
	}
	if tot, _ := devC.st.BooksStore().ListBookReadingTotals("2026-12-01"); len(tot) != 1 || tot[0].Seconds != 900 {
		t.Fatalf("restore stats mismatch: %+v", tot)
	}
	again, _ := newBooksAdapter(devC.st).ExportAll(ctx, syncer.ExportOpts{})
	if len(again) != len(snap) {
		t.Fatalf("restore lost records: %d vs %d", len(again), len(snap))
	}
	for i := range snap {
		if snap[i].Hash != again[i].Hash {
			t.Fatalf("restored %s/%s differs", snap[i].EntityType, snap[i].EntityID)
		}
	}

	// 9. Deleting the book removes annotations and progress everywhere; stats remain.
	if err := devA.st.BooksStore().DeleteBook(bA.ID); err != nil {
		t.Fatal(err)
	}
	booksSyncAll(t, devA, devB)
	if _, err := devB.st.BooksStore().GetBook(bA.ID); err == nil {
		t.Fatalf("book should be deleted on B")
	}
	if anns, _ := devB.st.BooksStore().ListBookAnnotations(bA.ID); len(anns) != 0 {
		t.Fatalf("annotations should be deleted on B: %+v", anns)
	}
	if tot, _ := devB.st.BooksStore().ListBookReadingTotals("2026-12-01"); len(tot) != 1 {
		t.Fatalf("stats should be kept: %+v", tot)
	}
}

// Annotations may arrive before their book (weak reference) and attach once it does.
func TestBooksAnnotationBeforeBook(t *testing.T) {
	ctx := context.Background()
	devA := newTestDevice(t, syncer.NewMemoryBackend(), "A", map[string]bool{store.SyncModBooks: true})
	sha := strings.Repeat("cd", 32)
	b, _, err := devA.st.BooksStore().ImportBook(modbooks.Book{FileSHA256: sha, Format: "pdf", FileName: "paper.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.BooksStore().CreateBookAnnotation(modbooks.BookAnnotation{BookID: b.ID, Locator: `{"page":3,"rects":[[0.1,0.2,0.5,0.03]]}`, Exact: "attention"}); err != nil {
		t.Fatal(err)
	}
	snap, _ := newBooksAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	// Reverse order: annotation first.
	var anns, books []syncer.ChangeRecord
	for _, r := range snap {
		if r.EntityType == "book" {
			books = append(books, r)
		} else {
			anns = append(anns, r)
		}
	}
	devB := newTestDevice(t, syncer.NewMemoryBackend(), "B", map[string]bool{store.SyncModBooks: true})
	ad := newBooksAdapter(devB.st)
	for _, r := range append(anns, books...) {
		if _, err := ad.ApplyRemote(ctx, r, nil, syncer.ApplyOpts{LocalDeviceID: "B"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := devB.st.BooksStore().GetBook(b.ID)
	if err != nil || got.Counts.Highlights != 1 || got.Title != "paper" {
		t.Fatalf("weak reference failed: %+v err=%v", got, err)
	}
}
