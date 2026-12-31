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
	if isMemorySQLitePath(cachePath) {
		dsn = "file::memory:?_pragma=busy_timeout(15000)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)"
	} else {
		// Do not set journal_mode(WAL) in the DSN: auto_vacuum=INCREMENTAL must run before the first
		// header write on a fresh cache.db, and WAL is persisted once below so new pool connections
		// do not contend on PRAGMA journal_mode(WAL) while scaling up.
		dsn = fmt.Sprintf("file:%s?_pragma=busy_timeout(15000)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)&_txlock=immediate", cachePath)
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
	if !isMemorySQLitePath(cachePath) {
		if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("enable cache wal mode: %w", err)
		}
	}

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
	const rssFTSSchema = `
CREATE TABLE IF NOT EXISTS rss_article_fts_ids (
	id         INTEGER PRIMARY KEY,
	article_id TEXT NOT NULL UNIQUE,
	src_at     TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS rss_article_fts USING fts5(body, tokenize='trigram');
`
	schema := rssFTSSchema + rssDigestSchema + `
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
CREATE TABLE IF NOT EXISTS hot_items (
	id            TEXT PRIMARY KEY,
	source        TEXT NOT NULL,
	title         TEXT NOT NULL,
	url           TEXT NOT NULL DEFAULT '',
	canonical_url TEXT NOT NULL DEFAULT '',
	desc          TEXT NOT NULL DEFAULT '',
	extra         TEXT NOT NULL DEFAULT '{}',
	first_seen    INTEGER NOT NULL,
	last_seen     INTEGER NOT NULL,
	last_rank     INTEGER NOT NULL,
	last_heat     REAL NOT NULL DEFAULT 0,
	cluster_id    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_hot_items_source ON hot_items(source, last_rank);
CREATE INDEX IF NOT EXISTS idx_hot_items_seen ON hot_items(last_seen);
CREATE TABLE IF NOT EXISTS hot_samples (
	item_id TEXT NOT NULL,
	ts      INTEGER NOT NULL,
	rank    INTEGER NOT NULL,
	heat    REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_hot_samples_item ON hot_samples(item_id, ts);
CREATE INDEX IF NOT EXISTS idx_hot_samples_ts ON hot_samples(ts);
CREATE TABLE IF NOT EXISTS hot_clusters (
	id          TEXT PRIMARY KEY,
	rep_item_id TEXT NOT NULL,
	title       TEXT NOT NULL,
	platforms   TEXT NOT NULL DEFAULT '[]',
	first_seen  INTEGER NOT NULL,
	last_seen   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hot_ai (
	target_id  TEXT NOT NULL,
	kind       TEXT NOT NULL,
	content    TEXT NOT NULL,
	model      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY(target_id, kind)
);
CREATE TABLE IF NOT EXISTS hot_seen (
	item_id TEXT PRIMARY KEY,
	seen_at INTEGER NOT NULL
);
-- Sampling state and AI merges belong to this device's cached rankings: not synced.
CREATE TABLE IF NOT EXISTS hot_source_state (
	source          TEXT PRIMARY KEY,
	baseline_at     INTEGER NOT NULL DEFAULT 0,
	last_attempt_at INTEGER NOT NULL DEFAULT 0,
	last_ok_at      INTEGER NOT NULL DEFAULT 0,
	last_error      TEXT NOT NULL DEFAULT '',
	item_count      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hot_merges (
	item_id    TEXT PRIMARY KEY,
	group_id   TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_hot_items_cluster ON hot_items(cluster_id);
CREATE TABLE IF NOT EXISTS schedule_holidays (
	year       INTEGER PRIMARY KEY,
	raw_json   TEXT NOT NULL DEFAULT '',
	fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_content (
	slug          TEXT PRIMARY KEY,
	html          TEXT NOT NULL DEFAULT '',
	samples_json  TEXT NOT NULL DEFAULT '[]',
	meta_json     TEXT NOT NULL DEFAULT '',
	code_template TEXT NOT NULL DEFAULT '',
	fetched_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_solutions (
	slug       TEXT PRIMARY KEY,
	items_json TEXT NOT NULL DEFAULT '[]',
	fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_daily (
	date       TEXT PRIMARY KEY,
	slug       TEXT NOT NULL,
	paid_only  INTEGER NOT NULL DEFAULT 0,
	fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_runs (
	slug        TEXT PRIMARY KEY,
	result_json TEXT NOT NULL DEFAULT '{}',
	ran_at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_analysis (
	cache_key   TEXT PRIMARY KEY,
	data_gz     BLOB NOT NULL,
	analyzed_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_video_subtitles (
	video_key   TEXT PRIMARY KEY,
	lang        TEXT NOT NULL DEFAULT '',
	segments_gz BLOB NOT NULL,
	status      TEXT NOT NULL DEFAULT 'ok',
	fetched_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_video_ai_summaries (
	cache_key    TEXT PRIMARY KEY,
	summary_json TEXT NOT NULL,
	model        TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS github_cache (
	cache_key     TEXT PRIMARY KEY,
	payload_json  TEXT NOT NULL,
	last_modified TEXT NOT NULL DEFAULT '',
	etag          TEXT NOT NULL DEFAULT '',
	poll_interval INTEGER NOT NULL DEFAULT 600,
	fetched_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS github_stars (
	repo_id    INTEGER PRIMARY KEY,
	full_name  TEXT NOT NULL,
	starred_at INTEGER NOT NULL DEFAULT 0,
	data_json  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS asset_media_cache (
	asset_id         TEXT PRIMARY KEY,
	fingerprint      TEXT NOT NULL DEFAULT '',
	thumb_rel        TEXT NOT NULL DEFAULT '',
	sprite_rel       TEXT NOT NULL DEFAULT '',
	sprite_meta_json TEXT NOT NULL DEFAULT '{}',
	waveform_json    TEXT NOT NULL DEFAULT '[]',
	byte_size        INTEGER NOT NULL DEFAULT 0,
	last_accessed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_media_cache_lru ON asset_media_cache(last_accessed_at);
CREATE TABLE IF NOT EXISTS rss_video_subtitle_translations (
	video_key   TEXT NOT NULL,
	target_lang TEXT NOT NULL,
	source_hash TEXT NOT NULL,
	segments_gz BLOB NOT NULL,
	done        INTEGER NOT NULL DEFAULT 0,
	model       TEXT NOT NULL DEFAULT '',
	updated_at  INTEGER NOT NULL,
	PRIMARY KEY(video_key, target_lang)
);
CREATE TABLE IF NOT EXISTS collect_ai_cache (
	item_id       TEXT NOT NULL,
	kind          TEXT NOT NULL,
	snapshot_hash TEXT NOT NULL DEFAULT '',
	content_gz    BLOB NOT NULL,
	model         TEXT NOT NULL DEFAULT '',
	updated_at    DATETIME NOT NULL,
	PRIMARY KEY(item_id, kind)
);
CREATE TABLE IF NOT EXISTS entity_refs (
	src_module  TEXT NOT NULL,
	src_type    TEXT NOT NULL,
	src_id      TEXT NOT NULL,
	dst_module  TEXT NOT NULL,
	dst_type    TEXT NOT NULL,
	dst_id      TEXT NOT NULL,
	relation    TEXT NOT NULL,
	context     TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (src_module, src_type, src_id, dst_module, dst_type, dst_id, relation)
);
CREATE INDEX IF NOT EXISTS idx_entity_refs_dst ON entity_refs(dst_module, dst_type, dst_id);
CREATE INDEX IF NOT EXISTS idx_entity_refs_src ON entity_refs(src_module, src_type, src_id);
CREATE TABLE IF NOT EXISTS entity_refs_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mcp_audit_logs (
	id           TEXT PRIMARY KEY,
	created_at   DATETIME NOT NULL,
	channel      TEXT NOT NULL DEFAULT 'mcp',
	token_hint   TEXT NOT NULL DEFAULT '',
	tool_name    TEXT NOT NULL,
	module_id    TEXT NOT NULL DEFAULT '',
	risk         TEXT NOT NULL DEFAULT 'read',
	args_summary TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL,
	error_code   TEXT NOT NULL DEFAULT '',
	duration_ms  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_mcp_audit_created ON mcp_audit_logs(created_at DESC);
CREATE TABLE IF NOT EXISTS automation_runs (
	id           TEXT PRIMARY KEY,
	rule_id      TEXT NOT NULL,
	rule_name    TEXT NOT NULL DEFAULT '',
	event_type   TEXT NOT NULL,
	dedup_key    TEXT NOT NULL,
	depth        INTEGER NOT NULL DEFAULT 0,
	status       TEXT NOT NULL,
	actions_json TEXT NOT NULL DEFAULT '[]',
	error_msg    TEXT NOT NULL DEFAULT '',
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auto_runs_created ON automation_runs(created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_auto_runs_dedup ON automation_runs(rule_id, dedup_key);
CREATE TABLE IF NOT EXISTS morning_briefings (
	date_key      TEXT PRIMARY KEY,
	script        TEXT NOT NULL,
	sections_json TEXT NOT NULL,
	audio_path    TEXT NOT NULL DEFAULT '',
	audio_mime    TEXT NOT NULL DEFAULT '',
	voice         TEXT NOT NULL DEFAULT '',
	generated_at  DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS copilot_sessions (
	id             TEXT PRIMARY KEY,
	title          TEXT NOT NULL DEFAULT '',
	model_override TEXT NOT NULL DEFAULT '',
	pinned         INTEGER NOT NULL DEFAULT 0,
	created_at     DATETIME NOT NULL,
	updated_at     DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_copilot_sessions_updated ON copilot_sessions(updated_at DESC);
CREATE TABLE IF NOT EXISTS copilot_messages (
	id             TEXT PRIMARY KEY,
	session_id     TEXT NOT NULL REFERENCES copilot_sessions(id) ON DELETE CASCADE,
	role           TEXT NOT NULL,
	content        TEXT NOT NULL DEFAULT '',
	context_json   TEXT NOT NULL DEFAULT '',
	traces_json    TEXT NOT NULL DEFAULT '[]',
	citations_json TEXT NOT NULL DEFAULT '[]',
	actions_json   TEXT NOT NULL DEFAULT '[]',
	created_at     DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_copilot_messages_session ON copilot_messages(session_id, created_at ASC);
`
	if err := renameCacheTables(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("rename cache tables: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate cache db: %w", err)
	}
	if !isMemorySQLitePath(cachePath) {
		configureSQLiteWALPool(db)
		_ = os.Chmod(cachePath, 0o600)
	}
	return db, nil
}

// cacheTableRenames are cache tables that used flagship-only names before B5
// (docs/plans/host-assembly.md); they now carry the names the modules' CacheUpSQL creates.
var cacheTableRenames = [][2]string{
	{"devtools_github_cache", "github_cache"},
	{"video_subtitles", "rss_video_subtitles"},
	{"video_ai_summaries", "rss_video_ai_summaries"},
	{"video_subtitle_translations", "rss_video_subtitle_translations"},
}

// renameCacheTables keeps what an older cache.db already holds (subtitles, translations and AI
// summaries cost time or money to regenerate) by renaming the tables in place.
func renameCacheTables(db *sql.DB) error {
	exists := func(name string) (bool, error) {
		var n int
		err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
		return n > 0, err
	}
	for _, r := range cacheTableRenames {
		oldOK, err := exists(r[0])
		if err != nil || !oldOK {
			if err != nil {
				return err
			}
			continue
		}
		newOK, err := exists(r[1])
		if err != nil {
			return err
		}
		stmt := fmt.Sprintf(`ALTER TABLE %q RENAME TO %q`, r[0], r[1])
		if newOK { // both present (should not happen): the new one wins, the old copy is a cache
			stmt = fmt.Sprintf(`DROP TABLE %q`, r[0])
		}
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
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
