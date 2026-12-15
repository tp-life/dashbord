package store

import (
	"strings"
	"unicode/utf8"
)

// Full-text index of article bodies, in cache.db.
//
// NOT synced: it is regenerable from the cached bodies (cache.db as a whole is excluded from sync and
// backups). The index is filled lazily by IndexRSSBodies, which compares each body's updated_at with
// the one it was indexed at, so none of the places that write bodies need to know about it.

const rssFTSSchema = `
CREATE TABLE IF NOT EXISTS rss_article_fts_ids (
	id         INTEGER PRIMARY KEY,
	article_id TEXT NOT NULL UNIQUE,
	src_at     TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS rss_article_fts USING fts5(body, tokenize='trigram');
`

const (
	rssFTSMaxRunes = 200_000
	// rssFTSMaxHits bounds how many body matches one search considers.
	rssFTSMaxHits = 5000
)

// IndexRSSBodies indexes up to limit new or changed article bodies and returns how many it did.
// toText turns the stored HTML into plain text.
func (s *Store) IndexRSSBodies(limit int, toText func(html string) string) (int, error) {
	if s.cacheDB == nil || limit <= 0 {
		return 0, nil
	}
	type item struct{ id, srcAt, text string }
	var items []item
	rows, err := s.cacheDB.Query(`SELECT b.article_id, CAST(b.updated_at AS TEXT), b.content_gz, b.full_content_gz
		FROM rss_article_bodies b LEFT JOIN rss_article_fts_ids i ON i.article_id=b.article_id
		WHERE i.article_id IS NULL OR i.src_at <> CAST(b.updated_at AS TEXT) LIMIT ?`, limit)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var it item
		var content, full []byte
		if err := rows.Scan(&it.id, &it.srcAt, &content, &full); err != nil {
			rows.Close()
			return 0, err
		}
		// The extracted page is what the reader shows when there is one.
		gz := full
		if len(gz) == 0 {
			gz = content
		}
		if len(gz) > 0 {
			if html, err := gzipDecompress(gz); err == nil {
				it.text = clipRunes(toText(html), rssFTSMaxRunes)
			}
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// Pushed articles keep their body in dashbord.db.
	if len(items) < limit {
		done := map[string]string{}
		if rows, err := s.cacheDB.Query(`SELECT article_id, src_at FROM rss_article_fts_ids`); err == nil {
			for rows.Next() {
				var id, at string
				if rows.Scan(&id, &at) == nil {
					done[id] = at
				}
			}
			rows.Close()
		}
		rows, err := s.db.Query(`SELECT article_id, CAST(updated_at AS TEXT), content FROM rss_push_bodies`)
		if err != nil {
			return 0, err
		}
		for rows.Next() && len(items) < limit {
			var it item
			if rows.Scan(&it.id, &it.srcAt, &it.text) == nil && done[it.id] != it.srcAt {
				it.text = clipRunes(toText(it.text), rssFTSMaxRunes)
				items = append(items, it)
			}
		}
		rows.Close()
	}
	if len(items) == 0 {
		return 0, nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, it := range items {
		if _, err := tx.Exec(`DELETE FROM rss_article_fts WHERE rowid=(SELECT id FROM rss_article_fts_ids WHERE article_id=?)`, it.id); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO rss_article_fts_ids (article_id, src_at) VALUES (?, ?)
			ON CONFLICT(article_id) DO UPDATE SET src_at=excluded.src_at`, it.id, it.srcAt); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO rss_article_fts (rowid, body) SELECT id, ? FROM rss_article_fts_ids WHERE article_id=?`, it.text, it.id); err != nil {
			return 0, err
		}
	}
	return len(items), tx.Commit()
}

// searchRSSBodies returns the articles whose body contains q.
func (s *Store) searchRSSBodies(q string) []any {
	q = strings.TrimSpace(q)
	if s.cacheDB == nil || q == "" {
		return nil
	}
	cond, arg := `rss_article_fts MATCH ?`, `"`+strings.ReplaceAll(q, `"`, `""`)+`"`
	if utf8.RuneCountInString(q) < 3 {
		// Trigrams cannot match one or two characters (most Chinese words): scan instead.
		cond, arg = `body LIKE ? ESCAPE '\'`, likeArg(q)
	}
	rows, err := s.cacheDB.Query(`SELECT i.article_id FROM rss_article_fts f JOIN rss_article_fts_ids i ON i.id=f.rowid
		WHERE `+strings.Replace(cond, "body LIKE", "f.body LIKE", 1)+` ORDER BY f.rowid DESC LIMIT ?`, arg, rssFTSMaxHits)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []any
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}
