package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrateNotesTablesV26LosslessAndDropsHostFK(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy_v25.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()

	now := time.Now().UTC().Truncate(time.Second)
	_, err = db.Exec(`
PRAGMA foreign_keys = ON;
CREATE TABLE hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL);
INSERT INTO hosts(id, name) VALUES ('h1', 'prod-1');

CREATE TABLE notes (
	id TEXT PRIMARY KEY,
	parent_id TEXT REFERENCES notes(id) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	ai_exclude INTEGER NOT NULL DEFAULT 0,
	lock_iter INTEGER NOT NULL DEFAULT 0,
	lock_salt BLOB,
	lock_data BLOB,
	lock_aad TEXT NOT NULL DEFAULT '',
	deleted_at DATETIME,
	trash_batch TEXT NOT NULL DEFAULT '',
	trash_device TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE note_publish_targets (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	remote_path TEXT NOT NULL,
	format TEXT NOT NULL DEFAULT 'md',
	last_published_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE TABLE note_revisions (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	content_gz BLOB,
	sealed BLOB,
	hash TEXT NOT NULL,
	kind TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE TABLE note_sealed_assets (hash TEXT PRIMARY KEY, names TEXT NOT NULL DEFAULT '[]', created_at DATETIME NOT NULL);
CREATE TABLE note_diagrams (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'x6',
	scene_gz BLOB,
	preview_svg TEXT NOT NULL DEFAULT '',
	width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0,
	lock_iter INTEGER NOT NULL DEFAULT 0,
	lock_salt BLOB,
	lock_data BLOB,
	lock_aad TEXT NOT NULL DEFAULT '',
	deleted_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE note_links (
	src_id TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
	dst_id TEXT NOT NULL,
	PRIMARY KEY (src_id, dst_id)
);

INSERT INTO notes(id, title, content, created_at, updated_at) VALUES ('n1', '老笔记', 'Hello #notes/n2', ?, ?);
INSERT INTO notes(id, parent_id, title, content, created_at, updated_at) VALUES ('n2', 'n1', '子笔记', 'Child', ?, ?);
INSERT INTO note_publish_targets(id, note_id, host_id, remote_path, format, created_at) VALUES ('t1', 'n1', 'h1', '/tmp/n1.md', 'md', ?);
INSERT INTO note_revisions(id, note_id, title, hash, kind, created_at) VALUES ('r1', 'n1', '老笔记', 'abc', 'manual', ?);
INSERT INTO note_sealed_assets(hash, names, created_at) VALUES ('h_a', '["a.png"]', ?);
INSERT INTO note_diagrams(id, note_id, title, kind, created_at, updated_at) VALUES ('d1', 'n1', '架构图', 'excalidraw', ?, ?);
INSERT INTO note_links(src_id, dst_id) VALUES ('n1', 'n2');
PRAGMA user_version = 25;
`, now, now, now, now, now, now, now, now, now)
	if err != nil {
		t.Fatalf("seed legacy v25 tables: %v", err)
	}

	// Run twice to verify idempotency.
	if err := MigrateNotesTablesV26(db); err != nil {
		t.Fatalf("MigrateNotesTablesV26 #1: %v", err)
	}
	if err := MigrateNotesTablesV26(db); err != nil {
		t.Fatalf("MigrateNotesTablesV26 #2: %v", err)
	}

	// Verify all rows migrated losslessly.
	var count int
	for _, tbl := range []struct {
		name string
		want int
	}{
		{"notes_pages", 2},
		{"notes_publish_targets", 1},
		{"notes_revisions", 1},
		{"notes_sealed_assets", 1},
		{"notes_diagrams", 1},
		{"notes_links", 1},
	} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tbl.name).Scan(&count); err != nil || count != tbl.want {
			t.Fatalf("table %s: got count=%d err=%v, want %d", tbl.name, count, err, tbl.want)
		}
	}

	// Verify deleting host no longer cascades and wipes notes_publish_targets (cross-module weak ref).
	if _, err := db.Exec(`DELETE FROM hosts WHERE id = 'h1'`); err != nil {
		t.Fatalf("delete host: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM notes_publish_targets`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected notes_publish_targets preserved after host delete, got %d err=%v", count, err)
	}
}
