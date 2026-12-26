package codelab

import (
	"github.com/tp-life/workbench/module"
)

// Migrations returns the standalone SQLite schema migrations for the codelab module.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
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
);
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS codelab_analysis (
	cache_key   TEXT PRIMARY KEY,
	data_gz     BLOB NOT NULL,
	analyzed_at INTEGER NOT NULL
);
`,
		},
		{
			Version: 2,
			UpSQL: `
ALTER TABLE codelab_maps ADD COLUMN guide_json TEXT NOT NULL DEFAULT '';
`,
		},
		{
			Version: 3,
			UpSQL: `
CREATE TABLE IF NOT EXISTS codelab_chat_sessions (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	subdir     TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_codelab_chat_sessions_repo
	ON codelab_chat_sessions(repo_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS codelab_chat_messages (
	id                 TEXT PRIMARY KEY,
	session_id         TEXT NOT NULL,
	repo_id            TEXT NOT NULL,
	role               TEXT NOT NULL,
	content            TEXT NOT NULL,
	scope_json         TEXT NOT NULL DEFAULT '',
	citations_json     TEXT NOT NULL DEFAULT '[]',
	trace_summary_json TEXT NOT NULL DEFAULT '[]',
	created_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_codelab_chat_messages_session
	ON codelab_chat_messages(session_id, created_at ASC);
`,
		},
	}
}
