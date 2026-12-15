package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// Unread briefings live in cache.db: they can be generated again and are NOT synced or backed up.

const rssDigestSchema = `
CREATE TABLE IF NOT EXISTS rss_digests (
	key        TEXT PRIMARY KEY,
	content    TEXT NOT NULL,
	refs       TEXT NOT NULL DEFAULT '[]',
	total      INTEGER NOT NULL DEFAULT 0,
	model      TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
`

// RSSDigestRef is an article a briefing cites as [N].
type RSSDigestRef struct {
	N     int    `json:"n"`
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Feed  string `json:"feed"`
}

// RSSDigest is a generated briefing.
type RSSDigest struct {
	Content   string         `json:"content"`
	Refs      []RSSDigestRef `json:"refs"`
	Total     int            `json:"total"` // unread articles in range when it was written
	Model     string         `json:"model"`
	CreatedAt time.Time      `json:"created_at"`
}

func digestKey(folder string, days int) string { return strconv.Itoa(days) + "|" + folder }

// GetRSSDigest returns the last briefing of a folder ("" = everything).
func (s *Store) GetRSSDigest(folder string, days int) (*RSSDigest, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	var d RSSDigest
	var refs string
	err := s.cacheDB.QueryRow(`SELECT content, refs, total, model, created_at FROM rss_digests WHERE key=?`, digestKey(folder, days)).
		Scan(&d.Content, &refs, &d.Total, &d.Model, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, json.Unmarshal([]byte(refs), &d.Refs)
}

// SaveRSSDigest stores a briefing.
func (s *Store) SaveRSSDigest(folder string, days int, d RSSDigest) error {
	if s.cacheDB == nil {
		return nil
	}
	refs, err := json.Marshal(d.Refs)
	if err != nil {
		return err
	}
	_, err = s.cacheDB.Exec(`INSERT OR REPLACE INTO rss_digests (key, content, refs, total, model, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		digestKey(folder, days), d.Content, string(refs), d.Total, d.Model, time.Now().UTC())
	return err
}

// ListUnreadSince returns the newest unread articles since a time, and how many there are in all.
func (s *Store) ListUnreadSince(folder string, since time.Time, limit int) ([]RSSArticle, int, error) {
	where, args := ` FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.read=0 AND a.sort_at>=?`, []any{since.UTC()}
	if folder != "" {
		where += ` AND f.folder=?`
		args = append(args, folder)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*)`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT `+articleCols+where+` ORDER BY a.sort_at DESC, a.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []RSSArticle
	for rows.Next() {
		a, err := scanArticle(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}
