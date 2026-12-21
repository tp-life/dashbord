package warnings

import "github.com/tp-life/dashbord/pkg/workbench/module"

// Migrations returns the standalone SQLite schema for self-warnings. The flagship keeps the identical
// legacy DDL in internal/store (migrateWarnings) so its schema fingerprint is unchanged.
func Migrations() []module.Migration {
	return []module.Migration{{Version: 1, UpSQL: `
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
CREATE INDEX IF NOT EXISTS idx_warning_note_refs_wid ON warning_note_refs(warning_id);
`}}
}
