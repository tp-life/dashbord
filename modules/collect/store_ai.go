package collect

import (
	"database/sql"
	"errors"
	"time"
)

// CollectAIResult is a cached AI summary or translation of a 收藏 item's snapshot.
//
// Sync (AGENTS.md 1.1-3): excluded. It lives in cache.db, can be regenerated at any time, and is
// keyed to the snapshot content hash so a changed snapshot invalidates it.
type CollectAIResult struct {
	Kind         string    `json:"kind"`
	SnapshotHash string    `json:"snapshot_hash"`
	Content      string    `json:"content"`
	Model        string    `json:"model"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// GetCollectAI returns the cached result for item/kind when it was made from the content whose
// hash is given; a result for older content is reported as ErrNotFound.
func (s *Store) GetCollectAI(itemID, kind, hash string) (*CollectAIResult, error) {
	if s.cacheDB() == nil {
		return nil, ErrNotFound
	}
	r := CollectAIResult{Kind: kind}
	var gz []byte
	err := s.cacheDB().QueryRow(`SELECT snapshot_hash, content_gz, model, updated_at FROM collect_ai_cache WHERE item_id=? AND kind=?`, itemID, kind).
		Scan(&r.SnapshotHash, &gz, &r.Model, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && r.SnapshotHash != hash) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if r.Content, err = gzipDecompress(gz); err != nil {
		return nil, err
	}
	return &r, nil
}

// SaveCollectAI caches a result made from the content with the given hash.
func (s *Store) SaveCollectAI(itemID, kind, hash, content, model string) error {
	if s.cacheDB() == nil {
		return errors.New("cache database unavailable")
	}
	gz, err := gzipCompress(content)
	if err != nil {
		return err
	}
	_, err = s.cacheDB().Exec(`INSERT INTO collect_ai_cache (item_id, kind, snapshot_hash, content_gz, model, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id, kind) DO UPDATE SET snapshot_hash=excluded.snapshot_hash, content_gz=excluded.content_gz, model=excluded.model, updated_at=excluded.updated_at`,
		itemID, kind, hash, gz, model, time.Now().UTC())
	return err
}

func (s *Store) deleteCollectAI(itemID string) {
	if s.cacheDB() != nil {
		_, _ = s.cacheDB().Exec(`DELETE FROM collect_ai_cache WHERE item_id=?`, itemID)
	}
}
