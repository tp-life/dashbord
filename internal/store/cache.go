package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func cachePathFor(dbPath string) string {
	if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:") {
		return ":memory:"
	}
	return filepath.Join(filepath.Dir(dbPath), "cache.db")
}

func openCacheDB(cachePath string) (*sql.DB, error) {
	var dsn string
	if cachePath == ":memory:" {
		dsn = "file::memory:?_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	} else {
		dsn = fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)", cachePath)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open cache sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	// Enable incremental auto_vacuum so PruneRSS can return freed pages to the OS.
	var autoVac int
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVac); err == nil && autoVac != 2 {
		if _, err := db.Exec(`PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("set cache auto_vacuum: %w", err)
		}
		var tableCount int
		_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table'`).Scan(&tableCount)
		if tableCount > 0 {
			if _, err := db.Exec(`VACUUM`); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("vacuum cache db for auto_vacuum: %w", err)
			}
		}
	}
	if cachePath != ":memory:" {
		_, _ = db.Exec(`PRAGMA journal_mode = WAL`)
	}

	schema := `
CREATE TABLE IF NOT EXISTS rss_article_bodies (
	article_id TEXT PRIMARY KEY,
	content_gz BLOB NOT NULL DEFAULT x'',
	full_content_gz BLOB NOT NULL DEFAULT x'',
	full_error TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_article_ai (
	article_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	content_gz BLOB NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	PRIMARY KEY(article_id, kind)
);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate cache db: %w", err)
	}
	if cachePath != ":memory:" {
		_ = os.Chmod(cachePath, 0o600)
	}
	return db, nil
}

func gzipCompress(s string) ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, s); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gzipDecompress(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (s *Store) incrementalVacuumCache(pages int) {
	if s.cacheDB == nil {
		return
	}
	pragma := `PRAGMA incremental_vacuum`
	if pages > 0 {
		pragma = fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)
	}
	// Consume all rows from PRAGMA incremental_vacuum so SQLite finishes reclaiming pages,
	// then checkpoint WAL so the OS file size reflects the reclaimed pages.
	if rows, err := s.cacheDB.Query(pragma); err == nil {
		for rows.Next() {
		}
		_ = rows.Close()
	}
	_, _ = s.cacheDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}
