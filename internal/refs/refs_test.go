package refs

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/search"
	"dashbord/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRebuildAndBidirectionalQuery(t *testing.T) {
	st := openTestStore(t)
	db := st.DB()
	now := time.Now().UTC().Format(time.RFC3339)

	// Seed a note, a project linked to that note, a todo linked to that project, and a practice card sourced from a book.
	if _, err := db.Exec(`INSERT INTO notes_pages (id, parent_id, title, content, created_at, updated_at)
		VALUES ('n1', NULL, '架构总览', '正文', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert note: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects_items (id, name, slug, service_type, note_id, created_at, updated_at)
		VALUES ('p1', 'Dashbord v4', 'dashbord', 'go', 'n1', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO schedule_todos (id, list_id, title, project_id, note_id, created_at, updated_at)
		VALUES ('t1', '', '实现反向引用', 'p1', 'n1', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert todo: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO books (id, file_sha256, format, file_name, size, title, author, status, added_at, updated_at)
		VALUES ('b1', 'sha1', 'epub', 'book.epub', 10, 'Designing Data-Intensive Apps', 'Martin', 'reading', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert book: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO practice_cards (id, deck_id, kind, front, back, source_kind, source_id, created_at, updated_at)
		VALUES ('c1', '', 'qa', '什么是 HLC？', '混合逻辑时钟', 'book', 'b1', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert card: %v", err)
	}

	idx := NewIndex(st)
	if !idx.NeedsRebuild(context.Background()) {
		t.Fatalf("expected NeedsRebuild=true before first build")
	}
	count, err := idx.RebuildAll(context.Background())
	if err != nil {
		t.Fatalf("RebuildAll: %v", err)
	}
	if count < 4 {
		t.Fatalf("expected at least 4 edges, got %d", count)
	}
	if idx.NeedsRebuild(context.Background()) {
		t.Fatalf("expected NeedsRebuild=false after build")
	}

	// Query note n1: should have inbound from project p1 and todo t1.
	n1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "notes", Type: "note", ID: "n1"})
	if err != nil {
		t.Fatalf("QueryRelated n1: %v", err)
	}
	if len(n1Rel.Inbound) != 2 {
		t.Fatalf("expected 2 inbound edges for n1, got %+v", n1Rel.Inbound)
	}

	// Query project p1: outbound to n1, inbound from todo t1.
	p1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "projects", Type: "project", ID: "p1"})
	if err != nil {
		t.Fatalf("QueryRelated p1: %v", err)
	}
	if len(p1Rel.Outbound) != 1 || p1Rel.Outbound[0].Entity.ID != "n1" || p1Rel.Outbound[0].Title != "架构总览" {
		t.Fatalf("unexpected outbound for p1: %+v", p1Rel.Outbound)
	}
	if len(p1Rel.Inbound) != 1 || p1Rel.Inbound[0].Entity.ID != "t1" {
		t.Fatalf("unexpected inbound for p1: %+v", p1Rel.Inbound)
	}

	// Query book b1: inbound from practice card c1.
	b1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "books", Type: "book", ID: "b1"})
	if err != nil {
		t.Fatalf("QueryRelated b1: %v", err)
	}
	if len(b1Rel.Inbound) != 1 || b1Rel.Inbound[0].Entity.Module != "practice" || b1Rel.Inbound[0].Entity.ID != "c1" {
		t.Fatalf("unexpected inbound for b1: %+v", b1Rel.Inbound)
	}

	// Incremental note embed update & entity purge.
	if err := idx.UpdateNoteEmbeds(context.Background(), "n1", map[string][]string{"warning": {"w99"}}); err != nil {
		t.Fatalf("UpdateNoteEmbeds: %v", err)
	}
	wRel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "warnings", Type: "warning", ID: "w99"})
	if err != nil || len(wRel.Inbound) != 1 || wRel.Inbound[0].Entity.ID != "n1" {
		t.Fatalf("expected n1 -> w99 embed edge, got %+v (err=%v)", wRel.Inbound, err)
	}
	if err := idx.DeleteEntity(context.Background(), search.EntityRef{Module: "notes", Type: "note", ID: "n1"}); err != nil {
		t.Fatalf("DeleteEntity: %v", err)
	}
	wRelAfter, _ := idx.QueryRelated(context.Background(), search.EntityRef{Module: "warnings", Type: "warning", ID: "w99"})
	if len(wRelAfter.Inbound) != 0 {
		t.Fatalf("expected edges purged after DeleteEntity, got %+v", wRelAfter.Inbound)
	}
}
