package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	modrss "github.com/tp-life/dashbord/modules/rss"
)

// All RSS domain types and constants are aliased directly from standalone modules/rss.
const (
	FeedKindRSS        = modrss.FeedKindRSS
	FeedKindQiaomu     = modrss.FeedKindQiaomu
	FeedKindYouTube    = modrss.FeedKindYouTube
	FeedKindBilibili   = modrss.FeedKindBilibili
	FeedKindVideoInbox = modrss.FeedKindVideoInbox
	FeedKindPush       = modrss.FeedKindPush
	VideoInboxURL      = modrss.VideoInboxURL
	MaxArticlesFeed    = modrss.MaxArticlesFeed

	FullTextAuto   = modrss.FullTextAuto
	FullTextAlways = modrss.FullTextAlways
	FullTextNever  = modrss.FullTextNever
	FolderNone     = modrss.FolderNone
)

var (
	ErrFeedExists = modrss.ErrFeedExists
	ErrRSSInvalid = modrss.ErrRSSInvalid
	RSSVersions   = modrss.RSSVersions
)

type (
	RSSFeed                  = modrss.RSSFeed
	RSSFeedPatch             = modrss.RSSFeedPatch
	RSSArticle               = modrss.RSSArticle
	RSSFilter                = modrss.RSSFilter
	RSSSettings              = modrss.RSSSettings
	RSSLocalSettings         = modrss.RSSLocalSettings
	RSSFetchResult           = modrss.RSSFetchResult
	RSSCounts                = modrss.RSSCounts
	RSSAIResult              = modrss.RSSAIResult
	RSSArticleStateSync      = modrss.RSSArticleStateSync
	RSSAnnotation            = modrss.RSSAnnotation
	RSSAnnotationSync        = modrss.RSSAnnotationSync
	RSSInputError            = modrss.RSSInputError
	ReadingHighlight         = modrss.ReadingHighlight
	HighlightFilter          = modrss.HighlightFilter
	RSSRule                  = modrss.RSSRule
	RSSRuleSync              = modrss.RSSRuleSync
	RSSRuleMatcher           = modrss.RSSRuleMatcher
	RSSDigest                = modrss.RSSDigest
	RSSDigestRef             = modrss.RSSDigestRef
	PushItem                 = modrss.PushItem
	PushResult               = modrss.PushResult
	PushItemSync             = modrss.PushItemSync
	StudyMedia               = modrss.StudyMedia
	VideoSubtitleCache       = modrss.VideoSubtitleCache
	VideoSubtitleTranslation = modrss.VideoSubtitleTranslation
)

func DefaultRSSSettings() RSSSettings           { return modrss.DefaultRSSSettings() }
func PushFeedURL(slug string) string            { return modrss.PushFeedURL(slug) }
func ValidPushSlug(slug string) bool            { return modrss.ValidPushSlug(slug) }
func VideoGUID(platform, videoID string) string { return modrss.VideoGUID(platform, videoID) }
func CompileRSSRule(r RSSRule) (*RSSRuleMatcher, error) {
	return modrss.CompileRSSRule(r)
}

func clipRunes(v string, n int) string {
	if n <= 0 || utf8.RuneCountInString(v) <= n {
		return v
	}
	r := []rune(v)
	return string(r[:n])
}

func (s *Store) getEncryptedSetting(key string, dest any) (bool, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, key).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(plain), dest); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) saveEncryptedSetting(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, key, enc, time.Now().UTC())
	return err
}

func mapRSSErr(err error) error {
	if errors.Is(err, modrss.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateRSS preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateRSS() error {
	_, err := s.db.Exec(`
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
	created_at DATETIME NOT NULL,
	UNIQUE(feed_id, guid)
);
CREATE INDEX IF NOT EXISTS idx_rss_articles_sort ON rss_articles(sort_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_rss_articles_feed ON rss_articles(feed_id, sort_at DESC);
CREATE TABLE IF NOT EXISTS rss_starred_snapshots (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content_gz BLOB NOT NULL DEFAULT x'',
	full_content_gz BLOB NOT NULL DEFAULT x'',
	updated_at DATETIME NOT NULL
);
`)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN media_kind TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN video_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN duration_s INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later_at DATETIME`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_rss_articles_later ON rss_articles(later, later_at DESC)`)
	return s.migrateRSSColdHot()
}

func (s *Store) migrateRSSColdHot() error {
	if s.cacheDB == nil {
		return nil
	}
	migrated := false
	now := time.Now().UTC()

	var legacyBodies int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM rss_articles WHERE content <> '' OR full_content <> '' OR full_error <> ''`).Scan(&legacyBodies)
	if legacyBodies > 0 {
		rows, err := s.db.Query(`SELECT id, content, full_content, full_error, starred FROM rss_articles WHERE content <> '' OR full_content <> '' OR full_error <> ''`)
		if err != nil {
			return err
		}
		type legacyRow struct {
			id, content, full, fullErr string
			starred                    bool
		}
		var batch []legacyRow
		for rows.Next() {
			var r legacyRow
			if err := rows.Scan(&r.id, &r.content, &r.full, &r.fullErr, &r.starred); err != nil {
				_ = rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ctxTx, err := s.cacheDB.Begin()
		if err != nil {
			return err
		}
		mainTx, err := s.db.Begin()
		if err != nil {
			_ = ctxTx.Rollback()
			return err
		}
		for _, r := range batch {
			cGz, err := gzipCompress(r.content)
			if err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			fGz, err := gzipCompress(r.full)
			if err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			if _, err := ctxTx.Exec(`
				INSERT INTO rss_article_bodies (article_id, content_gz, full_content_gz, full_error, updated_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(article_id) DO UPDATE SET
					content_gz = CASE WHEN length(excluded.content_gz) > 0 THEN excluded.content_gz ELSE rss_article_bodies.content_gz END,
					full_content_gz = CASE WHEN length(excluded.full_content_gz) > 0 THEN excluded.full_content_gz ELSE rss_article_bodies.full_content_gz END,
					full_error = CASE WHEN excluded.full_error <> '' THEN excluded.full_error ELSE rss_article_bodies.full_error END,
					updated_at = excluded.updated_at
			`, r.id, cGz, fGz, r.fullErr, now); err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
			if r.starred && (len(cGz) > 0 || len(fGz) > 0) {
				if _, err := mainTx.Exec(`
					INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
					VALUES (?, ?, ?, ?)
					ON CONFLICT(article_id) DO UPDATE SET
						content_gz = CASE WHEN length(excluded.content_gz) > 0 THEN excluded.content_gz ELSE rss_starred_snapshots.content_gz END,
						full_content_gz = CASE WHEN length(excluded.full_content_gz) > 0 THEN excluded.full_content_gz ELSE rss_starred_snapshots.full_content_gz END,
						updated_at = excluded.updated_at
				`, r.id, cGz, fGz, now); err != nil {
					_ = ctxTx.Rollback()
					_ = mainTx.Rollback()
					return err
				}
			}
			if _, err := mainTx.Exec(`UPDATE rss_articles SET content='', full_content='', full_error='' WHERE id=?`, r.id); err != nil {
				_ = ctxTx.Rollback()
				_ = mainTx.Rollback()
				return err
			}
		}
		if err := ctxTx.Commit(); err != nil {
			_ = mainTx.Rollback()
			return err
		}
		if err := mainTx.Commit(); err != nil {
			return err
		}
		migrated = true
	}

	var aiTableExists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='rss_article_ai'`).Scan(&aiTableExists)
	if aiTableExists > 0 {
		rows, err := s.db.Query(`SELECT article_id, kind, content, model, created_at FROM rss_article_ai`)
		if err != nil {
			return err
		}
		type aiRow struct {
			articleID, kind, content, model string
			createdAt                       time.Time
		}
		var aiBatch []aiRow
		for rows.Next() {
			var r aiRow
			if err := rows.Scan(&r.articleID, &r.kind, &r.content, &r.model, &r.createdAt); err != nil {
				_ = rows.Close()
				return err
			}
			aiBatch = append(aiBatch, r)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(aiBatch) > 0 {
			ctxTx, err := s.cacheDB.Begin()
			if err != nil {
				return err
			}
			for _, r := range aiBatch {
				gz, err := gzipCompress(r.content)
				if err != nil {
					_ = ctxTx.Rollback()
					return err
				}
				if _, err := ctxTx.Exec(`
					INSERT INTO rss_article_ai (article_id, kind, content_gz, model, created_at)
					VALUES (?, ?, ?, ?, ?)
					ON CONFLICT(article_id, kind) DO UPDATE SET content_gz=excluded.content_gz, model=excluded.model, created_at=excluded.created_at
				`, r.articleID, r.kind, gz, r.model, r.createdAt); err != nil {
					_ = ctxTx.Rollback()
					return err
				}
			}
			if err := ctxTx.Commit(); err != nil {
				return err
			}
			migrated = true
		}
		if _, err := s.db.Exec(`DROP TABLE IF EXISTS rss_article_ai`); err != nil {
			return err
		}
	}

	if migrated && s.dbPath != "" && s.dbPath != ":memory:" {
		_, _ = s.db.Exec(`VACUUM`)
	}
	return nil
}

func (s *Store) migrateReading() error {
	_, err := s.db.Exec(`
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
CREATE TABLE IF NOT EXISTS reading_chats (
	subject    TEXT PRIMARY KEY,
	turns      TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
`)
	return err
}

func (s *Store) migrateRSSPush() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS rss_push_bodies (
	article_id TEXT PRIMARY KEY REFERENCES rss_articles(id) ON DELETE CASCADE,
	content TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);`)
	return err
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

// RSSStore returns a standalone *modrss.Store bound to the flagship Workbench store,
// preserving legacy flagship table names and prune protection hook.
func (s *Store) RSSStore() *modrss.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("RSSStore: " + err.Error())
	}
	rs := modrss.NewStore(wb)
	rs.ChatsTable = "reading_chats"
	rs.VideoSubtitlesTable = "video_subtitles"
	rs.VideoAISummariesTable = "video_ai_summaries"
	rs.VideoTranslationsTable = "video_subtitle_translations"
	rs.CollectedSources = s.CollectedRSSSources
	return rs
}

// ---------- Thin compatibility forwarders to modules/rss ----------

func (s *Store) GetRSSSettings() (RSSSettings, error) {
	return s.RSSStore().GetRSSSettings()
}
func (s *Store) SaveRSSSettings(cfg RSSSettings) (RSSSettings, error) {
	return s.RSSStore().SaveRSSSettings(cfg)
}
func (s *Store) GetRSSLocalSettings() (RSSLocalSettings, error) {
	return s.RSSStore().GetRSSLocalSettings()
}
func (s *Store) SaveRSSLocalSettings(cfg RSSLocalSettings) error {
	return s.RSSStore().SaveRSSLocalSettings(cfg)
}
func (s *Store) ListRSSFeeds() ([]RSSFeed, error) {
	return s.RSSStore().ListRSSFeeds()
}
func (s *Store) GetRSSFeed(id string) (*RSSFeed, error) {
	f, err := s.RSSStore().GetRSSFeed(id)
	return f, mapRSSErr(err)
}
func (s *Store) FindRSSFeed(kind, url string) (*RSSFeed, error) {
	f, err := s.RSSStore().FindRSSFeed(kind, url)
	return f, mapRSSErr(err)
}
func (s *Store) CreateRSSFeed(f RSSFeed) (*RSSFeed, error) {
	return s.RSSStore().CreateRSSFeed(f)
}
func (s *Store) UpdateRSSFeed(id string, p RSSFeedPatch) (*RSSFeed, error) {
	f, err := s.RSSStore().UpdateRSSFeed(id, p)
	return f, mapRSSErr(err)
}
func (s *Store) DeleteRSSFeed(id string) (int, error) {
	n, err := s.RSSStore().DeleteRSSFeed(id)
	return n, mapRSSErr(err)
}
func (s *Store) UpsertRSSArticles(feedID string, items []RSSArticle) ([]RSSArticle, error) {
	return s.RSSStore().UpsertRSSArticles(feedID, items)
}
func (s *Store) ListRSSArticles(f RSSFilter) ([]RSSArticle, error) {
	return s.RSSStore().ListRSSArticles(f)
}
func (s *Store) GetRSSArticle(id string) (*RSSArticle, error) {
	a, err := s.RSSStore().GetRSSArticle(id)
	return a, mapRSSErr(err)
}
func (s *Store) FindRSSArticleByNaturalKey(feedKind, feedURL, guid string) (*RSSArticle, error) {
	a, err := s.RSSStore().FindRSSArticleByNaturalKey(feedKind, feedURL, guid)
	return a, mapRSSErr(err)
}
func (s *Store) SetRSSArticleState(id string, read, starred *bool) error {
	return mapRSSErr(s.RSSStore().SetRSSArticleState(id, read, starred))
}
func (s *Store) SetRSSArticleFlags(id string, read, starred, later *bool) error {
	return mapRSSErr(s.RSSStore().SetRSSArticleFlags(id, read, starred, later))
}
func (s *Store) MarkRSSRead(f RSSFilter) ([]string, error) {
	return s.RSSStore().MarkRSSRead(f)
}
func (s *Store) SetRSSReadBulk(ids []string, read bool) error {
	return s.RSSStore().SetRSSReadBulk(ids, read)
}
func (s *Store) PruneRSS(retention time.Duration) (int, error) {
	return s.RSSStore().PruneRSS(retention)
}
func (s *Store) GetRSSAI(articleID, kind string) (*RSSAIResult, error) {
	r, err := s.RSSStore().GetRSSAI(articleID, kind)
	return r, mapRSSErr(err)
}
func (s *Store) SaveRSSAI(articleID, kind, content, model string) error {
	return s.RSSStore().SaveRSSAI(articleID, kind, content, model)
}
func (s *Store) GetRSSStarredSnapshot(articleID string) (content, fullContent string, ok bool) {
	return s.RSSStore().GetRSSStarredSnapshot(articleID)
}
func (s *Store) SaveRSSStarredSnapshot(articleID, content, fullContent string) error {
	return s.RSSStore().SaveRSSStarredSnapshot(articleID, content, fullContent)
}
func (s *Store) CreatePushFeed(slug, title, folder string) (*RSSFeed, error) {
	return s.RSSStore().CreatePushFeed(slug, title, folder)
}
func (s *Store) UpsertPushItems(feedID string, items []PushItem) ([]PushResult, error) {
	return s.RSSStore().UpsertPushItems(feedID, items)
}
func (s *Store) DeletePushItem(articleID string) error {
	return mapRSSErr(s.RSSStore().DeletePushItem(articleID))
}
func (s *Store) ListRSSAnnotations(articleID string) ([]RSSAnnotation, error) {
	return s.RSSStore().ListRSSAnnotations(articleID)
}
func (s *Store) ListRSSAnnotationsForSync() ([]RSSAnnotation, error) {
	return s.RSSStore().ListRSSAnnotationsForSync()
}
func (s *Store) GetRSSAnnotation(id string) (*RSSAnnotation, error) {
	a, err := s.RSSStore().GetRSSAnnotation(id)
	return a, mapRSSErr(err)
}
func (s *Store) CreateRSSAnnotation(articleID string, a RSSAnnotation) (*RSSAnnotation, error) {
	return s.RSSStore().CreateRSSAnnotation(articleID, a)
}
func (s *Store) UpdateRSSAnnotation(id string, p BookAnnotationPatch) (*RSSAnnotation, error) {
	a, err := s.RSSStore().UpdateRSSAnnotation(id, modrss.BookAnnotationPatch{Color: p.Color, Style: p.Style, Note: p.Note})
	return a, mapRSSErr(err)
}
func (s *Store) DeleteRSSAnnotation(id string) error {
	return mapRSSErr(s.RSSStore().DeleteRSSAnnotation(id))
}
func (s *Store) ListReadingHighlights(f HighlightFilter) ([]ReadingHighlight, error) {
	return s.RSSStore().ListReadingHighlights(f)
}
func (s *Store) ListRSSRules() ([]RSSRule, error) {
	return s.RSSStore().ListRSSRules()
}
func (s *Store) GetRSSRule(id string) (*RSSRule, error) {
	r, err := s.RSSStore().GetRSSRule(id)
	return r, mapRSSErr(err)
}
func (s *Store) SaveRSSRule(r RSSRule) (*RSSRule, error) {
	return s.RSSStore().SaveRSSRule(r)
}
func (s *Store) DeleteRSSRule(id string) error {
	return mapRSSErr(s.RSSStore().DeleteRSSRule(id))
}
func (s *Store) ApplyRSSRuleAction(a *RSSArticle, f *RSSFeed, read, later bool) (bool, error) {
	return s.RSSStore().ApplyRSSRuleAction(a, f, read, later)
}
func (s *Store) UpsertPastedVideo(platform, videoID, url, title, author, thumb string, durationS int) (*RSSArticle, error) {
	return s.RSSStore().UpsertPastedVideo(platform, videoID, url, title, author, thumb, durationS)
}
func (s *Store) GetVideoSubtitleCache(videoKey string) (*VideoSubtitleCache, error) {
	c, err := s.RSSStore().GetVideoSubtitleCache(videoKey)
	return c, mapRSSErr(err)
}
func (s *Store) SaveVideoSubtitleCache(c VideoSubtitleCache) error {
	return s.RSSStore().SaveVideoSubtitleCache(c)
}
func (s *Store) GetVideoSubtitleTranslation(videoKey, lang string) (*VideoSubtitleTranslation, error) {
	t, err := s.RSSStore().GetVideoSubtitleTranslation(videoKey, lang)
	return t, mapRSSErr(err)
}
func (s *Store) SaveVideoSubtitleTranslation(t VideoSubtitleTranslation) error {
	return s.RSSStore().SaveVideoSubtitleTranslation(t)
}
func (s *Store) ReviewHighlights(date string, n int) ([]ReadingHighlight, error) {
	return s.RSSStore().ReviewHighlights(date, n)
}
func (s *Store) RenameRSSFolder(from, to string) (int, error) {
	return s.RSSStore().RenameRSSFolder(from, to)
}
func (s *Store) UpsertStudyMedia(sm StudyMedia) (*RSSArticle, error) {
	return s.RSSStore().UpsertStudyMedia(sm)
}
func (s *Store) EnsureVideoInboxFeed() (*RSSFeed, error) {
	return s.RSSStore().EnsureVideoInboxFeed()
}
