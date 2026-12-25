package rss

import (
	"github.com/tp-life/workbench/module"
)

// Migrations returns the standalone SQLite schema migrations for the rss module.
// Every table is strictly prefixed with "rss_" so moduletest.VerifyModule passes.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS rss_feeds (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'rss',
	url TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	site_url TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL DEFAULT '',
	full_text TEXT NOT NULL DEFAULT 'auto',
	etag TEXT NOT NULL DEFAULT '',
	last_modified TEXT NOT NULL DEFAULT '',
	last_fetched_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	error_count INTEGER NOT NULL DEFAULT 0,
	next_fetch_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	UNIQUE(kind, url)
);
CREATE TABLE IF NOT EXISTS rss_articles (
	id TEXT PRIMARY KEY,
	feed_id TEXT NOT NULL REFERENCES rss_feeds(id) ON DELETE CASCADE,
	guid TEXT NOT NULL,
	url TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	title_zh TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	published_at DATETIME,
	sort_at DATETIME NOT NULL,
	image TEXT NOT NULL DEFAULT '',
	audio TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	full_content TEXT NOT NULL DEFAULT '',
	full_error TEXT NOT NULL DEFAULT '',
	read INTEGER NOT NULL DEFAULT 0,
	starred INTEGER NOT NULL DEFAULT 0,
	media_kind TEXT NOT NULL DEFAULT '',
	video_id TEXT NOT NULL DEFAULT '',
	duration_s INTEGER NOT NULL DEFAULT 0,
	later INTEGER NOT NULL DEFAULT 0,
	later_at DATETIME,
	created_at DATETIME NOT NULL,
	UNIQUE(feed_id, guid)
);
CREATE INDEX IF NOT EXISTS idx_rss_articles_sort ON rss_articles(sort_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_rss_articles_feed ON rss_articles(feed_id, sort_at DESC);
CREATE INDEX IF NOT EXISTS idx_rss_articles_later ON rss_articles(later, later_at DESC);
CREATE TABLE IF NOT EXISTS rss_starred_snapshots (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content_gz BLOB NOT NULL DEFAULT x'',
	full_content_gz BLOB NOT NULL DEFAULT x'',
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_annotations (
	id         TEXT PRIMARY KEY,
	feed_kind  TEXT NOT NULL,
	feed_url   TEXT NOT NULL,
	guid       TEXT NOT NULL,
	feed_title TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	url        TEXT NOT NULL DEFAULT '',
	version    TEXT NOT NULL DEFAULT 'original',
	exact      TEXT NOT NULL DEFAULT '',
	prefix     TEXT NOT NULL DEFAULT '',
	suffix     TEXT NOT NULL DEFAULT '',
	color      TEXT NOT NULL DEFAULT 'yellow',
	style      TEXT NOT NULL DEFAULT 'highlight',
	note       TEXT NOT NULL DEFAULT '',
	pos        REAL NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rss_annotations_article ON rss_annotations(feed_kind, feed_url, guid);
CREATE TABLE IF NOT EXISTS rss_rules (
	id         TEXT PRIMARY KEY,
	enabled    INTEGER NOT NULL DEFAULT 1,
	scope      TEXT NOT NULL DEFAULT 'all',
	folder     TEXT NOT NULL DEFAULT '',
	feed_kind  TEXT NOT NULL DEFAULT '',
	feed_url   TEXT NOT NULL DEFAULT '',
	field      TEXT NOT NULL DEFAULT 'title',
	match      TEXT NOT NULL DEFAULT 'contains',
	pattern    TEXT NOT NULL,
	action     TEXT NOT NULL DEFAULT 'read',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_chats (
	subject    TEXT PRIMARY KEY,
	turns      TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_push_bodies (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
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
CREATE TABLE IF NOT EXISTS rss_digests (
	key        TEXT PRIMARY KEY,
	content    TEXT NOT NULL,
	refs       TEXT NOT NULL DEFAULT '[]',
	total      INTEGER NOT NULL DEFAULT 0,
	model      TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS rss_article_fts_ids (
	id         INTEGER PRIMARY KEY,
	article_id TEXT NOT NULL UNIQUE,
	src_at     TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS rss_article_fts USING fts5(body, tokenize='trigram');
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
`,
		},
	}
}
