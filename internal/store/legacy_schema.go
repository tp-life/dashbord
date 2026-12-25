package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Legacy flagship DDL frozen at SchemaVersion = 27.
//
// All business-module CRUD and sync logic now lives in standalone `modules/*` packages.
// These DDL helpers remain ONLY so `store.Open()` upgrades pre-v27 databases seamlessly and
// keeps `internal/store/testdata/schema_fingerprint.txt` 100% unchanged.

func (s *Store) migrateSchedule() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schedule_events (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	start_at DATETIME NOT NULL,
	end_at DATETIME NOT NULL,
	all_day INTEGER NOT NULL DEFAULT 0,
	location TEXT NOT NULL DEFAULT '',
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	reminded_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	project_id TEXT
);
CREATE INDEX IF NOT EXISTS idx_schedule_start ON schedule_events(start_at);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_events", "project_id", "TEXT"); err != nil {
		return err
	}
	if err := s.migrateWeakenScheduleFKs(); err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"repeat_interval", "INTEGER NOT NULL DEFAULT 1"},
		{"repeat_days", "TEXT NOT NULL DEFAULT ''"},
		{"exdates_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"series_id", "TEXT NOT NULL DEFAULT ''"},
		{"occurrence_date", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("schedule_events", c[0], c[1]); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_schedule_series ON schedule_events(series_id)`); err != nil {
		return err
	}
	if err := s.migrateScheduleSnoozes(); err != nil {
		return err
	}
	return s.migrateScheduleTodos()
}

// migrateWeakenScheduleFKs removes cross-module hard foreign keys (notes, projects) on schedule_events
// so syncing "schedule" independently of "notes"/"projects" never fails SQLite FK checks.
func (s *Store) migrateWeakenScheduleFKs() error {
	var tableSQL string
	err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='schedule_events'`).Scan(&tableSQL)
	if err != nil || !strings.Contains(tableSQL, "REFERENCES") {
		return nil
	}
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = s.db.Exec(`PRAGMA foreign_keys = ON`) }()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`
CREATE TABLE schedule_events_new (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	start_at DATETIME NOT NULL,
	end_at DATETIME NOT NULL,
	all_day INTEGER NOT NULL DEFAULT 0,
	location TEXT NOT NULL DEFAULT '',
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	reminded_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	project_id TEXT
);
INSERT INTO schedule_events_new (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, reminded_at, created_at, updated_at, project_id)
SELECT id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, repeat_until, note_id, reminded_at, created_at, updated_at, project_id FROM schedule_events;
DROP TABLE schedule_events;
ALTER TABLE schedule_events_new RENAME TO schedule_events;
CREATE INDEX IF NOT EXISTS idx_schedule_start ON schedule_events(start_at);
`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateScheduleSnoozes() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schedule_snoozes (
	id TEXT PRIMARY KEY,
	module TEXT NOT NULL,
	tab TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL,
	title TEXT NOT NULL,
	occ_at DATETIME NOT NULL,
	fire_at DATETIME NOT NULL
)`)
	return err
}

func (s *Store) migrateScheduleTodos() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schedule_todo_lists (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	color TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule_todos (
	id TEXT PRIMARY KEY,
	list_id TEXT,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	done INTEGER NOT NULL DEFAULT 0,
	done_at DATETIME,
	priority INTEGER NOT NULL DEFAULT 0,
	tags_json TEXT NOT NULL DEFAULT '[]',
	due_at DATETIME,
	all_day INTEGER NOT NULL DEFAULT 1,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at DATETIME,
	repeat TEXT NOT NULL DEFAULT 'none',
	repeat_until DATETIME,
	note_id TEXT,
	project_id TEXT,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_due ON schedule_todos(done, due_at);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_list ON schedule_todos(list_id, done, sort_order);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_project ON schedule_todos(project_id, done);

CREATE TABLE IF NOT EXISTS schedule_todo_subtasks (
	id TEXT PRIMARY KEY,
	todo_id TEXT NOT NULL REFERENCES schedule_todos(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	done INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
DROP INDEX IF EXISTS idx_todo_subtasks_todo;
CREATE INDEX IF NOT EXISTS idx_schedule_todo_subtasks_todo ON schedule_todo_subtasks(todo_id, sort_order);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "goal_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_day", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_interval", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_days", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn("schedule_todos", "repeat_from", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_schedule_todos_goal ON schedule_todos(goal_id, done)`)
	return err
}

func (s *Store) migratePlanner() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schedule_goals (
	id              TEXT PRIMARY KEY,
	parent_id       TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL,
	description     TEXT NOT NULL DEFAULT '',
	horizon         TEXT NOT NULL DEFAULT 'short',
	status          TEXT NOT NULL DEFAULT 'active',
	priority        INTEGER NOT NULL DEFAULT 2,
	target_date     DATETIME,
	progress_mode   TEXT NOT NULL DEFAULT 'auto',
	manual_progress INTEGER NOT NULL DEFAULT 0,
	color           TEXT NOT NULL DEFAULT '',
	project_id      TEXT NOT NULL DEFAULT '',
	note_id         TEXT NOT NULL DEFAULT '',
	sort_order      INTEGER NOT NULL DEFAULT 0,
	completed_at    DATETIME,
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_goals_parent ON schedule_goals(parent_id);
CREATE INDEX IF NOT EXISTS idx_schedule_goals_status ON schedule_goals(status);

CREATE TABLE IF NOT EXISTS schedule_daily_plans (
	id                    TEXT PRIMARY KEY,
	plan_date             TEXT NOT NULL UNIQUE,
	status                TEXT NOT NULL DEFAULT 'draft',
	summary               TEXT NOT NULL DEFAULT '',
	focus_note            TEXT NOT NULL DEFAULT '',
	items_json            TEXT NOT NULL DEFAULT '[]',
	goal_suggestions_json TEXT NOT NULL DEFAULT '[]',
	sources_used_json     TEXT NOT NULL DEFAULT '[]',
	model                 TEXT NOT NULL DEFAULT '',
	generated_at          DATETIME NOT NULL,
	created_at            DATETIME NOT NULL,
	updated_at            DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_daily_plans_date ON schedule_daily_plans(plan_date DESC);

CREATE TABLE IF NOT EXISTS schedule_note_digests (
	note_id            TEXT PRIMARY KEY,
	content_hash       TEXT NOT NULL,
	summary            TEXT NOT NULL DEFAULT '',
	themes_json        TEXT NOT NULL DEFAULT '[]',
	goal_hints_json    TEXT NOT NULL DEFAULT '[]',
	daily_signals_json TEXT NOT NULL DEFAULT '[]',
	source_locked      INTEGER NOT NULL DEFAULT 0,
	note_updated_at    DATETIME NOT NULL,
	digested_at        DATETIME NOT NULL,
	updated_at         DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_note_digests_updated ON schedule_note_digests(note_updated_at DESC);
`)
	return err
}

// --- assets_compat.go ---
// migrateAssets preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateAssets() error {
	ddl := `
CREATE TABLE IF NOT EXISTS asset_sources (
	id                TEXT PRIMARY KEY,
	name              TEXT NOT NULL,
	kind              TEXT NOT NULL,
	provider          TEXT NOT NULL DEFAULT '',
	endpoint          TEXT NOT NULL DEFAULT '',
	region            TEXT NOT NULL DEFAULT '',
	bucket            TEXT NOT NULL DEFAULT '',
	access_key        TEXT NOT NULL DEFAULT '',
	secret_key_enc    TEXT NOT NULL DEFAULT '',
	path_style        INTEGER NOT NULL DEFAULT 0,
	public_acl        INTEGER NOT NULL DEFAULT 0,
	public_base       TEXT NOT NULL DEFAULT '',
	allowed_prefixes  TEXT NOT NULL DEFAULT '[]',
	upload_prefix     TEXT NOT NULL DEFAULT 'assets/{yyyy}/{mm}/',
	read_only         INTEGER NOT NULL DEFAULT 0,
	cdn_presets_json  TEXT NOT NULL DEFAULT '[]',
	is_default        INTEGER NOT NULL DEFAULT 0,
	sort_order        INTEGER NOT NULL DEFAULT 0,
	created_at        DATETIME NOT NULL,
	updated_at        DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS assets (
	id                  TEXT PRIMARY KEY,
	source_id           TEXT NOT NULL,
	object_key          TEXT NOT NULL,
	kind                TEXT NOT NULL,
	title               TEXT NOT NULL DEFAULT '',
	filename            TEXT NOT NULL DEFAULT '',
	mime_type           TEXT NOT NULL DEFAULT '',
	size_bytes          INTEGER NOT NULL DEFAULT 0,
	sha256              TEXT NOT NULL DEFAULT '',
	etag                TEXT NOT NULL DEFAULT '',
	remote_modified_at  DATETIME,
	width               INTEGER NOT NULL DEFAULT 0,
	height              INTEGER NOT NULL DEFAULT 0,
	aspect_ratio        TEXT NOT NULL DEFAULT '',
	duration_ms         INTEGER NOT NULL DEFAULT 0,
	fps                 REAL NOT NULL DEFAULT 0,
	video_codec         TEXT NOT NULL DEFAULT '',
	audio_codec         TEXT NOT NULL DEFAULT '',
	bitrate             INTEGER NOT NULL DEFAULT 0,
	dominant_color      TEXT NOT NULL DEFAULT '',
	meta_status         TEXT NOT NULL DEFAULT 'pending',
	meta_json           TEXT NOT NULL DEFAULT '{}',
	ai_summary          TEXT NOT NULL DEFAULT '',
	ai_ocr              TEXT NOT NULL DEFAULT '',
	license_type        TEXT NOT NULL DEFAULT 'unknown',
	license_source_url  TEXT NOT NULL DEFAULT '',
	license_source_name TEXT NOT NULL DEFAULT '',
	attribution_text    TEXT NOT NULL DEFAULT '',
	note                TEXT NOT NULL DEFAULT '',
	rating              INTEGER NOT NULL DEFAULT 0,
	favorite            INTEGER NOT NULL DEFAULT 0,
	origin              TEXT NOT NULL DEFAULT 'upload',
	trashed_at          DATETIME,
	created_at          DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL,
	UNIQUE(source_id, object_key)
);

CREATE INDEX IF NOT EXISTS idx_assets_source ON assets(source_id, trashed_at);
CREATE INDEX IF NOT EXISTS idx_assets_kind ON assets(kind, trashed_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_assets_sha256 ON assets(sha256) WHERE sha256 != '';
CREATE INDEX IF NOT EXISTS idx_assets_aspect ON assets(aspect_ratio) WHERE aspect_ratio != '';

CREATE TABLE IF NOT EXISTS asset_tag_groups (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	color       TEXT NOT NULL DEFAULT '',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_tags (
	id          TEXT PRIMARY KEY,
	group_id    TEXT NOT NULL DEFAULT '',
	name        TEXT NOT NULL,
	color       TEXT NOT NULL DEFAULT '',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_item_tags (
	asset_id TEXT NOT NULL,
	tag_id   TEXT NOT NULL,
	PRIMARY KEY (asset_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_asset_item_tags_tag ON asset_item_tags(tag_id);

CREATE TABLE IF NOT EXISTS asset_collections (
	id                  TEXT PRIMARY KEY,
	name                TEXT NOT NULL,
	description         TEXT NOT NULL DEFAULT '',
	cover_asset_id      TEXT NOT NULL DEFAULT '',
	project_id          TEXT NOT NULL DEFAULT '',
	export_profile_json TEXT NOT NULL DEFAULT '{}',
	pinned              INTEGER NOT NULL DEFAULT 0,
	archived            INTEGER NOT NULL DEFAULT 0,
	sort_order          INTEGER NOT NULL DEFAULT 0,
	created_at          DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_collection_items (
	collection_id TEXT NOT NULL,
	asset_id      TEXT NOT NULL,
	sort_order    INTEGER NOT NULL DEFAULT 0,
	note          TEXT NOT NULL DEFAULT '',
	added_at      DATETIME NOT NULL,
	PRIMARY KEY (collection_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_asset_collection_items_asset ON asset_collection_items(asset_id);

CREATE TABLE IF NOT EXISTS asset_markers (
	id          TEXT PRIMARY KEY,
	asset_id    TEXT NOT NULL,
	start_ms    INTEGER NOT NULL,
	end_ms      INTEGER NOT NULL DEFAULT 0,
	label       TEXT NOT NULL DEFAULT '',
	color       TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_markers_asset ON asset_markers(asset_id, start_ms);

CREATE TABLE IF NOT EXISTS asset_saved_filters (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	icon        TEXT NOT NULL DEFAULT '',
	query_json  TEXT NOT NULL DEFAULT '{}',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

-- Machine-local tables (explicitly excluded from multi-device sync).
CREATE TABLE IF NOT EXISTS asset_local_bindings (
	source_id           TEXT PRIMARY KEY,
	local_root_path     TEXT NOT NULL DEFAULT '',
	default_export_dir  TEXT NOT NULL DEFAULT '',
	last_scan_at        DATETIME,
	last_scan_summary   TEXT NOT NULL DEFAULT '{}',
	updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_local_status (
	asset_id       TEXT PRIMARY KEY,
	remote_missing INTEGER NOT NULL DEFAULT 0,
	checked_at     DATETIME NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS assets_fts USING fts5(
	asset_id UNINDEXED,
	title,
	filename,
	note,
	ai_summary,
	ai_ocr,
	license_source_name,
	attribution_text,
	markers_text,
	tokenize='unicode61'
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("migrate assets: %w", err)
	}
	return nil
}

// --- books_compat.go ---
// migrateBooks preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateBooks() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS books (
	id            TEXT PRIMARY KEY,
	file_sha256   TEXT NOT NULL DEFAULT '',
	format        TEXT NOT NULL DEFAULT '',
	file_name     TEXT NOT NULL DEFAULT '',
	size          INTEGER NOT NULL DEFAULT 0,
	title         TEXT NOT NULL DEFAULT '',
	author        TEXT NOT NULL DEFAULT '',
	language      TEXT NOT NULL DEFAULT '',
	publisher     TEXT NOT NULL DEFAULT '',
	pages         INTEGER NOT NULL DEFAULT 0,
	cover         TEXT NOT NULL DEFAULT '',
	status        TEXT NOT NULL DEFAULT 'want',
	tags          TEXT NOT NULL DEFAULT '[]',
	rating        INTEGER NOT NULL DEFAULT 0,
	origin_device TEXT NOT NULL DEFAULT '',
	added_at      DATETIME NOT NULL,
	finished_at   DATETIME,
	updated_at    DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_books_sha ON books(file_sha256);

CREATE TABLE IF NOT EXISTS book_annotations (
	id          TEXT PRIMARY KEY,
	book_id     TEXT NOT NULL,
	kind        TEXT NOT NULL DEFAULT 'highlight',
	style       TEXT NOT NULL DEFAULT 'highlight',
	color       TEXT NOT NULL DEFAULT 'yellow',
	locator     TEXT NOT NULL DEFAULT '',
	pos         REAL NOT NULL DEFAULT 0,
	exact       TEXT NOT NULL DEFAULT '',
	prefix      TEXT NOT NULL DEFAULT '',
	suffix      TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	chapter     TEXT NOT NULL DEFAULT '',
	page_label  TEXT NOT NULL DEFAULT '',
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_annotations_book ON book_annotations(book_id, pos);

CREATE TABLE IF NOT EXISTS book_progress (
	id          TEXT PRIMARY KEY,
	book_id     TEXT NOT NULL,
	device_id   TEXT NOT NULL,
	device_name TEXT NOT NULL DEFAULT '',
	locator     TEXT NOT NULL DEFAULT '',
	percent     REAL NOT NULL DEFAULT 0,
	chapter     TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_progress_book ON book_progress(book_id);

CREATE TABLE IF NOT EXISTS book_reading_days (
	id          TEXT PRIMARY KEY,
	date        TEXT NOT NULL,
	device_id   TEXT NOT NULL,
	book_id     TEXT NOT NULL,
	seconds     INTEGER NOT NULL DEFAULT 0,
	pages       INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_reading_days_date ON book_reading_days(date);

-- Machine-local file state (excluded from sync: local presence, upload state and local paths).
CREATE TABLE IF NOT EXISTS book_files (
	sha256      TEXT PRIMARY KEY,
	local       INTEGER NOT NULL DEFAULT 0,
	remote      INTEGER NOT NULL DEFAULT 0,
	local_path  TEXT NOT NULL DEFAULT '',
	source      TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL
);
`)
	return err
}

// --- codelab_compat.go ---
// migrateCodelab preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateCodelab() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS codelab_repos (
	id           TEXT PRIMARY KEY,
	remote_url   TEXT NOT NULL,
	display_name TEXT NOT NULL,
	ref          TEXT NOT NULL DEFAULT '',
	commit_sha   TEXT NOT NULL DEFAULT '',
	subdir       TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_repo_local (
	repo_id    TEXT PRIMARY KEY,
	local_dir  TEXT NOT NULL DEFAULT '',
	source     TEXT NOT NULL DEFAULT 'clone',
	project_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS codelab_maps (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	one_liner  TEXT NOT NULL DEFAULT '',
	summary_md TEXT NOT NULL DEFAULT '',
	mermaid    TEXT NOT NULL DEFAULT '',
	model      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_routes (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	goal       TEXT NOT NULL,
	steps_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_progress (
	id         TEXT PRIMARY KEY,
	route_id   TEXT NOT NULL,
	step_index INTEGER NOT NULL,
	done_at    INTEGER NOT NULL,
	notes      TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS codelab_marks (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	file       TEXT NOT NULL,
	line       INTEGER NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'note',
	content    TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_qa (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	file       TEXT NOT NULL DEFAULT '',
	start_line INTEGER NOT NULL DEFAULT 0,
	end_line   INTEGER NOT NULL DEFAULT 0,
	question   TEXT NOT NULL,
	answer     TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_files_read (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	path       TEXT NOT NULL,
	read_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_quizzes (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	file       TEXT NOT NULL,
	items_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL
);`)
	return err
}

// --- collect_compat.go ---
// migrateCollect preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateCollect() error {
	_, err := s.db.Exec(`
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
	created_at   DATETIME NOT NULL,
	updated_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_items_kind ON collect_items(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_collect_items_url ON collect_items(url_norm);
CREATE INDEX IF NOT EXISTS idx_collect_items_source ON collect_items(source);
CREATE INDEX IF NOT EXISTS idx_collect_items_sha ON collect_items(file_sha256);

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
-- Machine-local cache of the blob URLs inside each snapshot (regenerable; never synced).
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
	tokenize='trigram'
);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("collect_items", "deleted_at", "DATETIME"); err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_collect_items_deleted ON collect_items(deleted_at)`); err != nil {
		return err
	}
	return s.migrateCollectIndexes()
}

// --- collect_compat.go ---
func (s *Store) migrateCollectIndexes() error {
	_, err := s.db.Exec(`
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
`)
	return err
}

// --- devtools_compat.go ---
// migrateDevtools keeps flagship SQLite table creation identical to historical schema_fingerprint.txt
// while newly bootstrapped workbench instances use modules/devtools.Migrations().
func (s *Store) migrateDevtools() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS devtools_http_collections (
	id              TEXT PRIMARY KEY,
	name            TEXT NOT NULL,
	default_headers TEXT NOT NULL DEFAULT '[]',
	auth_json       TEXT NOT NULL DEFAULT '{}',
	sort            INTEGER NOT NULL DEFAULT 0,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_folders (
	id            TEXT PRIMARY KEY,
	collection_id TEXT NOT NULL,
	parent_id     TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL,
	sort          INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS devtools_http_requests (
	id            TEXT PRIMARY KEY,
	collection_id TEXT NOT NULL,
	folder_id     TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL,
	method        TEXT NOT NULL DEFAULT 'GET',
	url           TEXT NOT NULL DEFAULT '',
	params_json   TEXT NOT NULL DEFAULT '[]',
	headers_json  TEXT NOT NULL DEFAULT '[]',
	body_json     TEXT NOT NULL DEFAULT '{}',
	auth_json     TEXT NOT NULL DEFAULT '{}',
	options_json  TEXT NOT NULL DEFAULT '{}',
	sort          INTEGER NOT NULL DEFAULT 0,
	field_ts      TEXT NOT NULL DEFAULT '{}',
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_envs (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	sort       INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_vars (
	id         TEXT PRIMARY KEY,
	scope      TEXT NOT NULL DEFAULT 'global',
	scope_id   TEXT NOT NULL DEFAULT '',
	key_name   TEXT NOT NULL,
	value_text TEXT NOT NULL DEFAULT '',
	secret     INTEGER NOT NULL DEFAULT 0,
	has_secret INTEGER NOT NULL DEFAULT 0,
	enabled    INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS devtools_http_secrets (
	entity_id  TEXT NOT NULL,
	field_name TEXT NOT NULL,
	value_enc  TEXT NOT NULL,
	PRIMARY KEY(entity_id, field_name)
);
CREATE TABLE IF NOT EXISTS devtools_http_history (
	id           TEXT PRIMARY KEY,
	method       TEXT NOT NULL,
	url          TEXT NOT NULL,
	request_json TEXT NOT NULL DEFAULT '{}',
	status_code  INTEGER NOT NULL DEFAULT 0,
	duration_ms  INTEGER NOT NULL DEFAULT 0,
	size_bytes   INTEGER NOT NULL DEFAULT 0,
	error_msg    TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	for _, c := range [][2]string{{"devtools_http_requests", "kind"}, {"devtools_http_requests", "ws_json"}, {"devtools_http_history", "kind"}} {
		if err := s.ensureColumn(c[0], c[1], "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	return nil
}

// --- frp.go ---
func (s *Store) migrateFrp() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS frp_servers (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL UNIQUE,
	addr TEXT NOT NULL,
	bind_port INTEGER NOT NULL,
	subdomain_host TEXT NOT NULL DEFAULT '',
	vhost_http_port INTEGER NOT NULL DEFAULT 8080,
	allow_ports TEXT NOT NULL DEFAULT '',
	dashboard_port INTEGER NOT NULL DEFAULT 7500,
	dashboard_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS frp_clients (
	id TEXT PRIMARY KEY,
	server_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	name TEXT NOT NULL,
	admin_port INTEGER NOT NULL DEFAULT 7400,
	admin_user TEXT NOT NULL DEFAULT 'admin',
	version TEXT NOT NULL DEFAULT '',
	secrets_enc TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	UNIQUE(host_id, server_id, name)
);
CREATE TABLE IF NOT EXISTS frp_proxies (
	id TEXT PRIMARY KEY,
	client_id TEXT NOT NULL,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	local_ip TEXT NOT NULL,
	local_port INTEGER NOT NULL,
	remote_port INTEGER NOT NULL DEFAULT 0,
	subdomain TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	UNIQUE(client_id, name)
);
CREATE INDEX IF NOT EXISTS idx_frp_proxies_client ON frp_proxies(client_id);
`)
	if err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"managed", "INTEGER NOT NULL DEFAULT 1"},
		{"dashboard_addr", "TEXT NOT NULL DEFAULT '127.0.0.1'"},
		{"config_path", "TEXT NOT NULL DEFAULT '/etc/frp/frps.toml'"},
		{"service", "TEXT NOT NULL DEFAULT 'systemd:frps.service'"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_servers", c[0], c[1]); err != nil {
			return err
		}
	}
	for _, c := range [][2]string{
		{"bin_path", "TEXT NOT NULL DEFAULT ''"},
		{"extra_toml", "TEXT NOT NULL DEFAULT ''"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
		{"instance_key", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_clients", c[0], c[1]); err != nil {
			return err
		}
	}
	// Migrate legacy single-client-per-host constraint (host_id UNIQUE) to multi-client per host.
	if err := s.migrateFrpClientsMultiHost(); err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"secrets_enc", "TEXT NOT NULL DEFAULT ''"},
		{"target_id", "TEXT NOT NULL DEFAULT ''"},
		{"bind_port", "INTEGER NOT NULL DEFAULT 0"},
		{"options_json", "TEXT NOT NULL DEFAULT ''"},
		{"fallback_to", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("frp_proxies", c[0], c[1]); err != nil {
			return err
		}
	}
	return nil
}

// --- frp.go ---
func (s *Store) migrateFrpClientsMultiHost() error {
	var ddl string
	if err := s.db.QueryRow(`SELECT COALESCE(sql, '') FROM sqlite_master WHERE type='table' AND name='frp_clients'`).Scan(&ddl); err != nil {
		return err
	}
	if !strings.Contains(ddl, "host_id TEXT NOT NULL UNIQUE") {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`CREATE TABLE frp_clients_new (
			id TEXT PRIMARY KEY,
			server_id TEXT NOT NULL,
			host_id TEXT NOT NULL,
			name TEXT NOT NULL,
			admin_port INTEGER NOT NULL DEFAULT 7400,
			admin_user TEXT NOT NULL DEFAULT 'admin',
			version TEXT NOT NULL DEFAULT '',
			secrets_enc TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			bin_path TEXT NOT NULL DEFAULT '',
			extra_toml TEXT NOT NULL DEFAULT '',
			options_json TEXT NOT NULL DEFAULT '',
			instance_key TEXT NOT NULL DEFAULT '',
			UNIQUE(host_id, server_id, name)
		)`,
		`INSERT INTO frp_clients_new (id, server_id, host_id, name, admin_port, admin_user, version, secrets_enc, created_at, bin_path, extra_toml, options_json, instance_key)
		 SELECT id, server_id, host_id, name, admin_port, admin_user, version, secrets_enc, created_at, bin_path, extra_toml, options_json, instance_key FROM frp_clients`,
		`DROP TABLE frp_clients`,
		`ALTER TABLE frp_clients_new RENAME TO frp_clients`,
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- github_compat.go ---
// migrateGitHub keeps flagship's historical schema_fingerprint and one-time devtools->github
// upgrade migration intact while standalone hosts use modules/github.Migrations().
func (s *Store) migrateGitHub() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS github_star_meta (
	id         TEXT PRIMARY KEY,
	repo_id    INTEGER NOT NULL UNIQUE,
	full_name  TEXT NOT NULL,
	tags_json  TEXT NOT NULL DEFAULT '[]',
	note       TEXT NOT NULL DEFAULT '',
	watch      INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
)`); err != nil {
		return err
	}
	// github_settings moved from the devtools sync module to github: drop its old tracking rows so
	// the engine does not mistake the move for a deletion and broadcast a tombstone.
	_, _ = s.db.Exec(`DELETE FROM sync_state WHERE module=? AND entity_type='github_settings'`, SyncModDevtools)
	_, _ = s.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND entity_type='github_settings'`, SyncModDevtools)

	// Once, when upgrading from a version where GitHub was part of 开发: keep its switches.
	if v, err := userVersion(s.db); err != nil || v >= 21 {
		return err
	}
	if feats, err := s.GetLocalFeatures(); err == nil {
		dev, hasDev := feats["devtools"]
		if _, hasGH := feats["github"]; hasDev && !hasGH {
			feats["github"] = dev
			if err := s.SaveLocalFeatures(feats); err != nil {
				return err
			}
		}
	}
	var raw json.RawMessage
	if found, err := s.getEncryptedSetting(syncSettingsKey, &raw); err == nil && found && len(raw) > 0 {
		cfg, err := DecodeSyncSettings(raw, DefaultSyncSettings())
		if err == nil && cfg.Modules[SyncModDevtools] && !cfg.Modules[SyncModGitHub] {
			cfg.Modules[SyncModGitHub] = true
			return s.saveEncryptedSetting(syncSettingsKey, cfg)
		}
	}
	return nil
}

// --- hot_compat.go ---
func (s *Store) migrateHot() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS hot_sources (
	id         TEXT PRIMARY KEY,
	enabled    INTEGER NOT NULL DEFAULT 1,
	sort       INTEGER NOT NULL DEFAULT 0,
	interval_s INTEGER NOT NULL DEFAULT 0,
	options    TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hot_keywords (
	id         TEXT PRIMARY KEY,
	word       TEXT NOT NULL,
	kind       TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
`)
	return err
}

// --- local_services_compat.go ---
// migrateLocalServices preserves the exact legacy flagship SQLite DDL (project_id is added by the
// ensureColumn step in migrate) so the schema fingerprint is unchanged.
func (s *Store) migrateLocalServices() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS local_services (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	ref TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT '',
	spec_json TEXT NOT NULL DEFAULT '{}',
	env_enc TEXT NOT NULL DEFAULT '',
	config_paths_json TEXT NOT NULL DEFAULT '[]',
	notes TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_local_services_ref
	ON local_services(kind, scope, ref) WHERE ref <> '';
`)
	return err
}

// --- market_compat.go ---
func (s *Store) migrateMarket() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS market_watchlist (
	ref TEXT PRIMARY KEY,
	board TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	group_name TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_market_watchlist_board ON market_watchlist(board, sort_order);
CREATE TABLE IF NOT EXISTS market_note_links (
	ref TEXT NOT NULL,
	note_id TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (ref, note_id)
);
CREATE TABLE IF NOT EXISTS market_alerts (
	id TEXT PRIMARY KEY,
	ref TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	value REAL NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	triggered_at DATETIME,
	triggered_price REAL NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_market_alerts_ref ON market_alerts(ref);
`)
	if err != nil {
		return err
	}
	return s.ensureColumn("market_watchlist", "group_name", "TEXT NOT NULL DEFAULT ''")
}

// --- practice_compat.go ---
// migratePractice preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migratePractice() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS practice_problems (
	slug        TEXT PRIMARY KEY,
	frontend_id TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	title_cn    TEXT NOT NULL DEFAULT '',
	difficulty  TEXT NOT NULL DEFAULT 'Medium',
	tags        TEXT NOT NULL DEFAULT '[]',
	paid_only   INTEGER NOT NULL DEFAULT 0,
	meta        TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS practice_attempts (
	id          TEXT PRIMARY KEY,
	slug        TEXT NOT NULL,
	mode        TEXT NOT NULL DEFAULT 'free',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME NOT NULL,
	grade       TEXT NOT NULL,
	hints_used  INTEGER NOT NULL DEFAULT 0,
	used_answer INTEGER NOT NULL DEFAULT 0,
	passed      INTEGER NOT NULL DEFAULT 0,
	code        TEXT NOT NULL DEFAULT '',
	duration_s  INTEGER NOT NULL DEFAULT 0,
	notes       TEXT NOT NULL DEFAULT '',
	ai_review   TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_practice_attempts_slug ON practice_attempts(slug, finished_at);
CREATE TABLE IF NOT EXISTS practice_drafts (
	slug       TEXT PRIMARY KEY,
	code       TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_answers (
	slug        TEXT PRIMARY KEY,
	approach_md TEXT NOT NULL DEFAULT '',
	code        TEXT NOT NULL DEFAULT '',
	verified    INTEGER NOT NULL DEFAULT 0,
	verify_note TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_problem_flags (
	slug          TEXT PRIMARY KEY,
	suspended     INTEGER NOT NULL DEFAULT 0,
	mastered      INTEGER NOT NULL DEFAULT 0,
	unordered_cmp INTEGER NOT NULL DEFAULT 0,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_lists (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'custom',
	slugs      TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interviews (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL,
	topic       TEXT NOT NULL,
	status      TEXT NOT NULL DEFAULT 'active',
	stage       TEXT NOT NULL DEFAULT '',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME,
	report      TEXT NOT NULL DEFAULT '',
	scores_json TEXT NOT NULL DEFAULT '{}',
	weak_tags   TEXT NOT NULL DEFAULT '[]',
	updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interview_messages (
	id           TEXT PRIMARY KEY,
	interview_id TEXT NOT NULL,
	role         TEXT NOT NULL,
	content      TEXT NOT NULL,
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_imsg_iid ON practice_interview_messages(interview_id, created_at);
CREATE TABLE IF NOT EXISTS practice_decks (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	suspended  INTEGER NOT NULL DEFAULT 0,
	sort       INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_cards (
	id          TEXT PRIMARY KEY,
	deck_id     TEXT NOT NULL DEFAULT 'default',
	kind        TEXT NOT NULL DEFAULT 'qa',
	front       TEXT NOT NULL,
	back        TEXT NOT NULL,
	tags        TEXT NOT NULL DEFAULT '[]',
	source_kind TEXT NOT NULL DEFAULT 'manual',
	source_id   TEXT NOT NULL DEFAULT '',
	source_url  TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'active',
	field_ts    TEXT NOT NULL DEFAULT '{}',
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_cards_deck ON practice_cards(deck_id, status);
CREATE TABLE IF NOT EXISTS practice_card_reviews (
	id          TEXT PRIMARY KEY,
	card_id     TEXT NOT NULL,
	cloze       INTEGER NOT NULL DEFAULT 0,
	grade       TEXT NOT NULL,
	reviewed_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_crev_card ON practice_card_reviews(card_id, cloze, reviewed_at);
`)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO practice_decks (id, name, suspended, sort, updated_at) VALUES ('default', '默认牌组', 0, 0, ?)`, time.Now().UTC().Unix())
	return nil
}

// --- push.go ---
func (s *Store) migratePush() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS push_subscriptions (
	endpoint TEXT PRIMARY KEY,
	p256dh TEXT NOT NULL,
	auth TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	last_ok_at DATETIME,
	last_error TEXT NOT NULL DEFAULT ''
);
`)
	return err
}

// --- rss_compat.go ---
// migrateRSS preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateRSS() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS rss_feeds (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'rss',
	url TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	site_url TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL DEFAULT '',
	full_text TEXT NOT NULL DEFAULT 'auto',
	etag TEXT NOT NULL DEFAULT '',
	last_modified TEXT NOT NULL DEFAULT '',
	last_fetched_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	error_count INTEGER NOT NULL DEFAULT 0,
	next_fetch_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	UNIQUE(kind, url)
);
CREATE TABLE IF NOT EXISTS rss_articles (
	id TEXT PRIMARY KEY,
	feed_id TEXT NOT NULL REFERENCES rss_feeds(id) ON DELETE CASCADE,
	guid TEXT NOT NULL,
	url TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	title_zh TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	published_at DATETIME,
	sort_at DATETIME NOT NULL,
	image TEXT NOT NULL DEFAULT '',
	audio TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	full_content TEXT NOT NULL DEFAULT '',
	full_error TEXT NOT NULL DEFAULT '',
	read INTEGER NOT NULL DEFAULT 0,
	starred INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	UNIQUE(feed_id, guid)
);
CREATE INDEX IF NOT EXISTS idx_rss_articles_sort ON rss_articles(sort_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_rss_articles_feed ON rss_articles(feed_id, sort_at DESC);
CREATE TABLE IF NOT EXISTS rss_starred_snapshots (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content_gz BLOB NOT NULL DEFAULT x'',
	full_content_gz BLOB NOT NULL DEFAULT x'',
	updated_at DATETIME NOT NULL
);
`)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN media_kind TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN video_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN duration_s INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later_at DATETIME`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_rss_articles_later ON rss_articles(later, later_at DESC)`)
	return s.migrateRSSColdHot()
}

// --- rss_compat.go ---
func (s *Store) migrateRSSColdHot() error {
	if s.cacheDB == nil {
		return nil
	}
	migrated := false
	now := time.Now().UTC()

	var legacyBodies int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM rss_articles WHERE content <> '' OR full_content <> '' OR full_error <> ''`).Scan(&legacyBodies)
	if legacyBodies > 0 {
		rows, err := s.db.Query(`SELECT id, content, full_content, full_error, starred FROM rss_articles WHERE content <> '' OR full_content <> '' OR full_error <> ''`)
		if err != nil {
			return err
		}
		type legacyRow struct {
			id, content, full, fullErr string
			starred                    bool
		}
		var batch []legacyRow
		for rows.Next() {
			var r legacyRow
			if err := rows.Scan(&r.id, &r.content, &r.full, &r.fullErr, &r.starred); err != nil {
				_ = rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ctxTx, err := s.cacheDB.Begin()
		if err != nil {
			return err
		}
		mainTx, err := s.db.Begin()
		if err != nil {
			_ = ctxTx.Rollback()
			return err
		}
		for _, r := range batch {
			cGz, err := gzipCompress(r.content)
			if err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			fGz, err := gzipCompress(r.full)
			if err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			if _, err := ctxTx.Exec(`
				INSERT INTO rss_article_bodies (article_id, content_gz, full_content_gz, full_error, updated_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(article_id) DO UPDATE SET
					content_gz = CASE WHEN length(excluded.content_gz) > 0 THEN excluded.content_gz ELSE rss_article_bodies.content_gz END,
					full_content_gz = CASE WHEN length(excluded.full_content_gz) > 0 THEN excluded.full_content_gz ELSE rss_article_bodies.full_content_gz END,
					full_error = CASE WHEN excluded.full_error <> '' THEN excluded.full_error ELSE rss_article_bodies.full_error END,
					updated_at = excluded.updated_at
			`, r.id, cGz, fGz, r.fullErr, now); err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			if r.starred && (len(cGz) > 0 || len(fGz) > 0) {
				if _, err := mainTx.Exec(`
					INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
					VALUES (?, ?, ?, ?)
					ON CONFLICT(article_id) DO UPDATE SET
						content_gz = CASE WHEN length(excluded.content_gz) > 0 THEN excluded.content_gz ELSE rss_starred_snapshots.content_gz END,
						full_content_gz = CASE WHEN length(excluded.full_content_gz) > 0 THEN excluded.full_content_gz ELSE rss_starred_snapshots.full_content_gz END,
						updated_at = excluded.updated_at
				`, r.id, cGz, fGz, now); err != nil {
					_ = ctxTx.Rollback()
					_ = mainTx.Rollback()
					return err
				}
			}
			if _, err := mainTx.Exec(`UPDATE rss_articles SET content='', full_content='', full_error='' WHERE id=?`, r.id); err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
		}
		if err := ctxTx.Commit(); err != nil {
			_ = mainTx.Rollback()
			return err
		}
		if err := mainTx.Commit(); err != nil {
			return err
		}
		migrated = true
	}

	var aiTableExists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='rss_article_ai'`).Scan(&aiTableExists)
	if aiTableExists > 0 {
		rows, err := s.db.Query(`SELECT article_id, kind, content, model, created_at FROM rss_article_ai`)
		if err != nil {
			return err
		}
		type aiRow struct {
			articleID, kind, content, model string
			createdAt                       time.Time
		}
		var aiBatch []aiRow
		for rows.Next() {
			var r aiRow
			if err := rows.Scan(&r.articleID, &r.kind, &r.content, &r.model, &r.createdAt); err != nil {
				_ = rows.Close()
				return err
			}
			aiBatch = append(aiBatch, r)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(aiBatch) > 0 {
			ctxTx, err := s.cacheDB.Begin()
			if err != nil {
				return err
			}
			for _, r := range aiBatch {
				gz, err := gzipCompress(r.content)
				if err != nil {
					_ = ctxTx.Rollback()
					return err
				}
				if _, err := ctxTx.Exec(`
					INSERT INTO rss_article_ai (article_id, kind, content_gz, model, created_at)
					VALUES (?, ?, ?, ?, ?)
					ON CONFLICT(article_id, kind) DO UPDATE SET content_gz=excluded.content_gz, model=excluded.model, created_at=excluded.created_at
				`, r.articleID, r.kind, gz, r.model, r.createdAt); err != nil {
					_ = ctxTx.Rollback()
					return err
				}
			}
			if err := ctxTx.Commit(); err != nil {
				return err
			}
			migrated = true
		}
		if _, err := s.db.Exec(`DROP TABLE IF EXISTS rss_article_ai`); err != nil {
			return err
		}
	}

	if migrated && s.dbPath != "" && s.dbPath != ":memory:" {
		_, _ = s.db.Exec(`VACUUM`)
	}
	return nil
}

// --- rss_compat.go ---
func (s *Store) migrateReading() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS rss_annotations (
	id         TEXT PRIMARY KEY,
	feed_kind  TEXT NOT NULL,
	feed_url   TEXT NOT NULL,
	guid       TEXT NOT NULL,
	feed_title TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	url        TEXT NOT NULL DEFAULT '',
	version    TEXT NOT NULL DEFAULT 'original',
	exact      TEXT NOT NULL DEFAULT '',
	prefix     TEXT NOT NULL DEFAULT '',
	suffix     TEXT NOT NULL DEFAULT '',
	color      TEXT NOT NULL DEFAULT 'yellow',
	style      TEXT NOT NULL DEFAULT 'highlight',
	note       TEXT NOT NULL DEFAULT '',
	pos        REAL NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rss_annotations_article ON rss_annotations(feed_kind, feed_url, guid);
CREATE TABLE IF NOT EXISTS rss_rules (
	id         TEXT PRIMARY KEY,
	enabled    INTEGER NOT NULL DEFAULT 1,
	scope      TEXT NOT NULL DEFAULT 'all',
	folder     TEXT NOT NULL DEFAULT '',
	feed_kind  TEXT NOT NULL DEFAULT '',
	feed_url   TEXT NOT NULL DEFAULT '',
	field      TEXT NOT NULL DEFAULT 'title',
	match      TEXT NOT NULL DEFAULT 'contains',
	pattern    TEXT NOT NULL,
	action     TEXT NOT NULL DEFAULT 'read',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS reading_chats (
	subject    TEXT PRIMARY KEY,
	turns      TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
`)
	return err
}

// --- rss_compat.go ---
func (s *Store) migrateRSSPush() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS rss_push_bodies (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);`)
	return err
}

// --- warnings_compat.go ---
// migrateWarnings preserves the exact legacy flagship SQLite DDL so the schema fingerprint is unchanged.
func (s *Store) migrateWarnings() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS warnings (
	id             TEXT PRIMARY KEY,
	text           TEXT NOT NULL,
	detail         TEXT NOT NULL DEFAULT '',
	level          TEXT NOT NULL DEFAULT 'warning',
	status         TEXT NOT NULL DEFAULT 'active',
	paused_until   DATETIME,
	scenes         TEXT NOT NULL DEFAULT '[]',
	source_kind    TEXT NOT NULL DEFAULT 'manual',
	source_note_id TEXT NOT NULL DEFAULT '',
	created_at     DATETIME NOT NULL,
	resolved_at    DATETIME,
	reflection     TEXT NOT NULL DEFAULT '',
	sort           INTEGER NOT NULL DEFAULT 0,
	updated_at     DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_warnings_status ON warnings(status);

CREATE TABLE IF NOT EXISTS warning_events (
	id           TEXT PRIMARY KEY,
	warning_id   TEXT NOT NULL,
	kind         TEXT NOT NULL,
	note         TEXT NOT NULL DEFAULT '',
	paused_until DATETIME,
	at           DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_warning_events_wid ON warning_events(warning_id, at);

-- Local regenerable index mapping note_id -> warning_id (explicitly excluded from sync).
CREATE TABLE IF NOT EXISTS warning_note_refs (
	note_id    TEXT NOT NULL,
	warning_id TEXT NOT NULL,
	PRIMARY KEY (note_id, warning_id)
);
CREATE INDEX IF NOT EXISTS idx_warning_note_refs_wid ON warning_note_refs(warning_id);`)
	return err
}
