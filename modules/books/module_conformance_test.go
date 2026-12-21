package books

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
)

func openTestBooksStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "books.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("books", Migrations()); err != nil {
		t.Fatalf("migrate books: %v", err)
	}
	return wb, NewStore(wb)
}

func TestBooksModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, t.TempDir())
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "books",
		SampleGETRoute:       "/api/books",
		ExpectedCapabilities: []string{"books.list.v1", "books.annotations.v1"},
	})
}

func TestBooksSyncAdapterCompliance(t *testing.T) {
	t.Run("book", func(t *testing.T) {
		_, stA := openTestBooksStore(t)
		wbB, stB := openTestBooksStore(t)
		sha := strings.Repeat("a", 64)
		var bookID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewBooksAdapter(stA),
			DeviceB:       NewBooksAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				b, _, err := stA.ImportBook(Book{
					FileSHA256: sha,
					Format:     "epub",
					FileName:   "ddia.epub",
					Size:       1024,
					Title:      "Designing Data-Intensive Applications",
				})
				if err != nil {
					t.Fatalf("ImportBook: %v", err)
				}
				bookID = b.ID
				return "book", b.ID
			},
			MutateDeviceA: func(t *testing.T) {
				st := "reading"
				if _, err := stA.UpdateBook(bookID, BookPatch{Status: &st}); err != nil {
					t.Fatalf("UpdateBook A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				r := 5
				if _, err := stB.UpdateBook(bookID, BookPatch{Rating: &r}); err != nil {
					t.Fatalf("UpdateBook B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteBook(bookID); err != nil {
					t.Fatalf("DeleteBook: %v", err)
				}
			},
		})
	})
}
