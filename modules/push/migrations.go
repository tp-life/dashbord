package push

import "github.com/tp-life/workbench/module"

// Migrations returns the standalone SQLite schema for the push module. The flagship keeps the
// identical legacy DDL in internal/store (migratePush) so its schema fingerprint is unchanged.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS push_subscriptions (
	endpoint TEXT PRIMARY KEY,
	p256dh TEXT NOT NULL,
	auth TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	last_ok_at DATETIME,
	last_error TEXT NOT NULL DEFAULT ''
);
`,
		},
		{
			Version: 2,
			UpSQL: `
CREATE TABLE IF NOT EXISTS push_webhooks (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	kind          TEXT NOT NULL DEFAULT 'generic_json',
	url_sealed    TEXT NOT NULL,
	secret_sealed TEXT NOT NULL DEFAULT '',
	enabled       INTEGER NOT NULL DEFAULT 1,
	last_ok_at    DATETIME,
	last_error    TEXT NOT NULL DEFAULT '',
	created_at    DATETIME NOT NULL
);
`,
		},
	}
}
