package push

import "github.com/tp-life/dashbord/pkg/workbench/module"

// Migrations returns the standalone SQLite schema for the push module. The flagship keeps the
// identical legacy DDL in internal/store (migratePush) so its schema fingerprint is unchanged.
func Migrations() []module.Migration {
	return []module.Migration{{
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
	}}
}
