package store

import (
	"database/sql"
	"errors"
	"time"
)

// Idempotency keys let a client (the phone's offline outbox) retry a write safely: the first
// successful response to a key is kept and replayed for repeats, so a request that reached the
// server but whose reply was lost never creates a second note or todo.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): this is a per-server request
// log, meaningful only to the clients of this instance; entries expire after IdempotencyTTL and are
// not exported, snapshotted or backed up.

// IdempotencyTTL is how long a key is remembered (longer than any realistic offline period).
const IdempotencyTTL = 7 * 24 * time.Hour

// IdempotentResponse is a stored reply to a keyed request.
type IdempotentResponse struct {
	Key         string
	Method      string
	Path        string
	Status      int
	ContentType string
	Body        []byte
	CreatedAt   time.Time
}

func (s *Store) migrateIdempotency() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS idempotency_keys (
	key TEXT PRIMARY KEY,
	method TEXT NOT NULL,
	path TEXT NOT NULL,
	status INTEGER NOT NULL,
	content_type TEXT NOT NULL DEFAULT '',
	body BLOB NOT NULL DEFAULT x'',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_idempotency_created ON idempotency_keys(created_at);
`)
	return err
}

// GetIdempotentResponse returns the stored reply for key, or nil when there is none (or it expired).
func (s *Store) GetIdempotentResponse(key string) (*IdempotentResponse, error) {
	r := IdempotentResponse{Key: key}
	err := s.db.QueryRow(`SELECT method, path, status, content_type, body, created_at FROM idempotency_keys WHERE key=?`, key).
		Scan(&r.Method, &r.Path, &r.Status, &r.ContentType, &r.Body, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if time.Since(r.CreatedAt) > IdempotencyTTL {
		return nil, nil
	}
	return &r, nil
}

// SaveIdempotentResponse records the reply to a keyed request (first one wins).
func (s *Store) SaveIdempotentResponse(r IdempotentResponse) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`INSERT INTO idempotency_keys(key, method, path, status, content_type, body, created_at) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(key) DO UPDATE SET method=excluded.method, path=excluded.path, status=excluded.status,
	content_type=excluded.content_type, body=excluded.body, created_at=excluded.created_at
WHERE idempotency_keys.created_at < ?`,
		r.Key, r.Method, r.Path, r.Status, r.ContentType, r.Body, r.CreatedAt, time.Now().UTC().Add(-IdempotencyTTL))
	return err
}

// PurgeIdempotency drops expired keys.
func (s *Store) PurgeIdempotency() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM idempotency_keys WHERE created_at < ?`, time.Now().UTC().Add(-IdempotencyTTL))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
