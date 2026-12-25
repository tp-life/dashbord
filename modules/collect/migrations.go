package collect

import (
	"github.com/tp-life/workbench/module"
)

// Migrations returns the standalone SQLite schema migrations for the collect module.
// Every table and virtual table is prefixed with "collect_" so moduletest.VerifyModule passes.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS collect_items (
	id           TEXT PRIMARY KEY,
	kind         TEXT NOT NULL,
	title        TEXT NOT NULL DEFAULT '',
	url          TEXT NOT NULL DEFAULT '',
	url_norm     TEXT NOT NULL DEFAULT '',
	content      TEXT NOT NULL DEFAULT '',
	note         TEXT NOT NULL DEFAULT '',
	source       TEXT NOT NULL DEFAULT '',
	source_label TEXT NOT NULL DEFAULT '',
	meta         TEXT NOT NULL DEFAULT '{}',
	file_sha256  TEXT NOT NULL DEFAULT '',
	pinned       INTEGER NOT NULL DEFAULT 0,
	archived     INTEGER NOT NULL DEFAULT 0,
	deleted_at   DATETIME,
	created_at   DATETIME NOT NULL,
	updated_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_items_kind ON collect_items(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_collect_items_url ON collect_items(url_norm);
CREATE INDEX IF NOT EXISTS idx_collect_items_source ON collect_items(source);
CREATE INDEX IF NOT EXISTS idx_collect_items_sha ON collect_items(file_sha256);
CREATE INDEX IF NOT EXISTS idx_collect_items_deleted ON collect_items(deleted_at);

CREATE TABLE IF NOT EXISTS collect_tags (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	color      TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_item_tags (
	item_id TEXT NOT NULL,
	tag_id  TEXT NOT NULL,
	PRIMARY KEY (item_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_collect_item_tags_tag ON collect_item_tags(tag_id);

CREATE TABLE IF NOT EXISTS collect_snapshots (
	item_id    TEXT PRIMARY KEY,
	content_gz BLOB NOT NULL DEFAULT x'',
	size       INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_snapshot_refs (
	item_id    TEXT PRIMARY KEY,
	updated_at DATETIME NOT NULL,
	shas       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS collect_blobs (
	sha256     TEXT PRIMARY KEY,
	name       TEXT NOT NULL DEFAULT '',
	mime       TEXT NOT NULL DEFAULT '',
	size       INTEGER NOT NULL,
	local      INTEGER NOT NULL DEFAULT 0,
	remote     INTEGER NOT NULL DEFAULT 0,
	orphan_at  DATETIME,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_note_links (
	item_id    TEXT NOT NULL,
	note_id    TEXT NOT NULL,
	kind       TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (item_id, note_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_collect_note_links_note ON collect_note_links(note_id);

CREATE VIRTUAL TABLE IF NOT EXISTS collect_fts USING fts5(
	item_id UNINDEXED, title, content, note, url, source_label, tags,
	tokenize = 'trigram'
);

CREATE TABLE IF NOT EXISTS collect_snapshot_text (
	id      INTEGER PRIMARY KEY,
	item_id TEXT NOT NULL UNIQUE,
	gz_hash TEXT NOT NULL,
	body    TEXT NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS collect_snapshot_fts USING fts5(
	body, content='collect_snapshot_text', content_rowid='id', tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ai AFTER INSERT ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ad AFTER DELETE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;

CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_au AFTER UPDATE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE TABLE IF NOT EXISTS collect_link_checks (
	item_id    TEXT PRIMARY KEY,
	url_norm   TEXT NOT NULL,
	status     TEXT NOT NULL,
	code       INTEGER NOT NULL DEFAULT 0,
	checked_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_link_checks_status ON collect_link_checks(status);
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS collect_ai_cache (
	item_id       TEXT NOT NULL,
	kind          TEXT NOT NULL,
	snapshot_hash TEXT NOT NULL DEFAULT '',
	content_gz    BLOB NOT NULL,
	model         TEXT NOT NULL DEFAULT '',
	updated_at    DATETIME NOT NULL,
	PRIMARY KEY(item_id, kind)
);
`,
		},
	}
}
