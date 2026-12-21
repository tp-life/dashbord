package store

// Web Push for schedule reminders (phone notifications from the server instance), see modules/push.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
//   - push_subscriptions: a subscription is issued by one browser for this server's VAPID key; it is
//     useless to any other instance (and must not make two servers notify the same phone).
//   - push_vapid (app_settings, encrypted): this instance's private signing key — a local key, never
//     exported. The preferences adapter only syncs its explicit entity list, which excludes it.

// The data access lives in modules/push (Store); only the legacy flagship DDL stays here so the
// schema fingerprint is unchanged.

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
