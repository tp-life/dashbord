package books

import (
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// Migrations returns the standalone SQLite schema migrations for the books module.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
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

CREATE TABLE IF NOT EXISTS book_files (
	sha256      TEXT PRIMARY KEY,
	local       INTEGER NOT NULL DEFAULT 0,
	remote      INTEGER NOT NULL DEFAULT 0,
	local_path  TEXT NOT NULL DEFAULT '',
	source      TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL
);
`,
		},
	}
}
