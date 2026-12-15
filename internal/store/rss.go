package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Feed kinds.
const (
	FeedKindRSS        = "rss"         // RSS / Atom document fetched by the panel
	FeedKindQiaomu     = "qiaomu"      // a source of the public Qiaomu reader API; URL is the source id
	FeedKindYouTube    = "youtube"     // YouTube channel (official Atom feed)
	FeedKindBilibili   = "bilibili"    // Bilibili UP submissions (API or RSSHub)
	FeedKindVideoInbox = "video_inbox" // Built-in container for pasted single videos
	VideoInboxURL      = "video-inbox://local"
)

// Full-text strategies of a feed.
const (
	FullTextAuto   = "auto"   // fetch the web page when the feed only carries a short summary
	FullTextAlways = "always" // always extract the article from the web page
	FullTextNever  = "never"  // only show what the feed carries
)

var validFullText = map[string]bool{FullTextAuto: true, FullTextAlways: true, FullTextNever: true}

// RSSFeed is one subscription.
type RSSFeed struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	URL           string     `json:"url"`
	Title         string     `json:"title"`
	SiteURL       string     `json:"site_url"`
	Folder        string     `json:"folder"`
	FullText      string     `json:"full_text"`
	ETag          string     `json:"-"`
	LastModified  string     `json:"-"`
	LastFetchedAt *time.Time `json:"last_fetched_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	ErrorCount    int        `json:"error_count"`
	NextFetchAt   *time.Time `json:"-"`
	SortOrder     int        `json:"sort_order"`
	CreatedAt     time.Time  `json:"created_at"`
	// Unread and Total are filled by ListRSSFeeds.
	Unread int `json:"unread"`
	Total  int `json:"total"`
}

// RSSFeedPatch updates the non-nil fields of a feed.
type RSSFeedPatch struct {
	Title    *string `json:"title"`
	Folder   *string `json:"folder"`
	FullText *string `json:"full_text"`
}

// RSSArticle is one entry of a feed. Content is sanitized HTML from the feed; FullContent is
// the article extracted from the web page (when fetched).
type RSSArticle struct {
	ID          string     `json:"id"`
	FeedID      string     `json:"feed_id"`
	GUID        string     `json:"guid"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	TitleZh     string     `json:"title_zh,omitempty"`
	Author      string     `json:"author,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	// SortAt orders the list: the publish time, or the time first seen when it is missing or in
	// the future.
	SortAt      time.Time  `json:"sort_at"`
	Image       string     `json:"image,omitempty"`
	Audio       string     `json:"audio,omitempty"`
	MediaKind   string     `json:"media_kind,omitempty"` // "" | "video"
	VideoID     string     `json:"video_id,omitempty"`   // "youtube:<id>" | "bilibili:<BV...>"
	DurationS   int        `json:"duration_s,omitempty"`
	Summary     string     `json:"summary"`
	Content     string     `json:"content,omitempty"`
	FullContent string     `json:"full_content,omitempty"`
	FullError   string     `json:"full_error,omitempty"`
	Read        bool       `json:"read"`
	Starred     bool       `json:"starred"`
	Later       bool       `json:"later"`
	LaterAt     *time.Time `json:"later_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	// FeedTitle and FeedKind are joined from the feed in list and get responses.
	FeedTitle string `json:"feed_title"`
	FeedKind  string `json:"feed_kind"`
}

// RSSFilter selects articles. Empty fields do not filter.
type RSSFilter struct {
	FeedID  string
	Folder  string // "" = any; use FolderNone for feeds without a folder
	Unread  bool
	Starred bool
	Later   bool
	Query   string
	// Before is a cursor: articles strictly older than (SortAt, ID).
	BeforeAt time.Time
	BeforeID string
	Limit    int
}

// FolderNone selects feeds without a folder in RSSFilter.Folder.
const FolderNone = "\x00none"

// RSSSettings configure the reader (one app_settings row).
type RSSSettings struct {
	RefreshMinutes int    `json:"refresh_minutes"`
	RetentionDays  int    `json:"retention_days"`
	QiaomuOrigin   string `json:"qiaomu_origin"`
	// FontSize and Width are reading appearance preferences.
	FontSize int    `json:"font_size"`
	Width    string `json:"width"` // normal | wide
	// Theme is a note typography theme (default, github, notion, serif, paper, dark).
	Theme         string `json:"theme"`
	SubtitleLangs string `json:"subtitle_langs,omitempty"`
	// SubtitleView is how the video workbench shows subtitles: "" (original) | translated |
	// bilingual; SubtitleTarget is the translation language ("" = zh-CN). Portable preferences,
	// synced with the rss module.
	SubtitleView   string `json:"subtitle_view,omitempty"`
	SubtitleTarget string `json:"subtitle_target,omitempty"`
	// ListenRate is the 听书 playback speed (0 = 1×). A portable preference synced with rss; the
	// voice itself lives in the AI settings (preferences) and the browser-voice pick stays per
	// device (browser voice lists differ between machines).
	ListenRate float64 `json:"listen_rate,omitempty"`
}

// RSSLocalSettings holds machine-local paths (explicitly excluded from multi-device sync).
type RSSLocalSettings struct {
	YtDlpPath string `json:"yt_dlp_path"`
}

const (
	rssSettingsKey      = "rss"
	rssLocalSettingsKey = "rss_local"
)

// DefaultRSSSettings is used until the user saves settings.
func DefaultRSSSettings() RSSSettings {
	return RSSSettings{RefreshMinutes: 30, RetentionDays: 30, QiaomuOrigin: "https://rss.qiaomu.ai", FontSize: 16, Width: "normal", Theme: "default", SubtitleLangs: "zh.*,en.*"}
}

const (
	maxFeedTitle     = 300
	MaxArticlesFeed  = 500
	maxArticleRunes  = 400
	maxArticleHTML   = 2 << 20
	rssDefaultLimit  = 50
	rssMaxLimit      = 200
	maxRSSFolderName = 60
)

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
	// Video notes & watch/read later columns (idempotent ALTER TABLE for existing DBs).
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN media_kind TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN video_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN duration_s INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE rss_articles ADD COLUMN later_at DATETIME`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_rss_articles_later ON rss_articles(later, later_at DESC)`)
	return s.migrateRSSColdHot()
}

// migrateRSSColdHot moves legacy inline HTML bodies (rss_articles.content/full_content) and
// rss_article_ai rows from dashbord.db into cache.db (gzipped), populates rss_starred_snapshots
// for starred articles, and runs VACUUM on dashbord.db once if legacy heavy data was migrated.
func (s *Store) migrateRSSColdHot() error {
	if s.cacheDB == nil {
		return nil
	}
	migrated := false
	now := time.Now().UTC()

	// 1. Migrate legacy inline bodies from rss_articles in dashbord.db.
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

	// 2. Migrate legacy rss_article_ai table from dashbord.db to cache.db and drop it from main db.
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

	// 3. Reclaim freed space in dashbord.db immediately after migrating legacy heavy RSS data.
	if migrated && s.dbPath != "" && s.dbPath != ":memory:" {
		_, _ = s.db.Exec(`VACUUM`)
	}
	return nil
}

// ---------------------------------------------------------------- settings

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

// GetRSSSettings returns the saved reader settings merged over the defaults.
func (s *Store) GetRSSSettings() (RSSSettings, error) {
	out := DefaultRSSSettings()
	if _, err := s.getEncryptedSetting(rssSettingsKey, &out); err != nil {
		return DefaultRSSSettings(), err
	}
	return out.normalized(), nil
}

func (r RSSSettings) normalized() RSSSettings {
	d := DefaultRSSSettings()
	if r.RefreshMinutes < 5 || r.RefreshMinutes > 24*60 {
		r.RefreshMinutes = d.RefreshMinutes
	}
	if r.RetentionDays < 1 || r.RetentionDays > 3650 {
		r.RetentionDays = d.RetentionDays
	}
	if strings.TrimSpace(r.QiaomuOrigin) == "" {
		r.QiaomuOrigin = d.QiaomuOrigin
	}
	r.QiaomuOrigin = strings.TrimRight(strings.TrimSpace(r.QiaomuOrigin), "/")
	if r.FontSize < 12 || r.FontSize > 24 {
		r.FontSize = d.FontSize
	}
	if r.Width != "wide" {
		r.Width = "normal"
	}
	switch r.Theme {
	case "default", "github", "notion", "serif", "paper", "dark":
	default:
		r.Theme = d.Theme
	}
	if r.SubtitleView != "translated" && r.SubtitleView != "bilingual" {
		r.SubtitleView = ""
	}
	if r.SubtitleTarget = strings.TrimSpace(r.SubtitleTarget); r.SubtitleTarget == "zh-CN" || !subtitleLangRe.MatchString(r.SubtitleTarget) {
		r.SubtitleTarget = ""
	}
	if r.ListenRate < 0.5 || r.ListenRate > 3 {
		r.ListenRate = 0
	}
	r.ListenRate = math.Round(r.ListenRate*100) / 100
	if r.ListenRate == 1 {
		r.ListenRate = 0
	}
	return r
}

var subtitleLangRe = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,4})?$`)

// SaveRSSSettings stores the reader settings.
func (s *Store) SaveRSSSettings(r RSSSettings) (RSSSettings, error) {
	r = r.normalized()
	if !strings.HasPrefix(r.QiaomuOrigin, "https://") && !strings.HasPrefix(r.QiaomuOrigin, "http://") {
		return r, errors.New("乔木服务地址必须以 http:// 或 https:// 开头")
	}
	err := s.saveEncryptedSetting(rssSettingsKey, r)
	if err == nil {
		s.RecordSyncChange(SyncModRSS, "settings", "rss", false)
	}
	return r, err
}

// SyncSaveRSSSettings writes reader settings from sync without emitting to outbox.
func (s *Store) SyncSaveRSSSettings(r RSSSettings) error {
	r = r.normalized()
	return s.saveEncryptedSetting(rssSettingsKey, r)
}

// ---------------------------------------------------------------- feeds

const feedCols = `id, kind, url, title, site_url, folder, full_text, etag, last_modified, last_fetched_at, last_error, error_count, next_fetch_at, sort_order, created_at`

func scanFeed(r rowScanner, extra ...any) (RSSFeed, error) {
	var f RSSFeed
	var fetched, next sql.NullTime
	dest := []any{&f.ID, &f.Kind, &f.URL, &f.Title, &f.SiteURL, &f.Folder, &f.FullText, &f.ETag, &f.LastModified, &fetched, &f.LastError, &f.ErrorCount, &next, &f.SortOrder, &f.CreatedAt}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return f, err
	}
	if fetched.Valid {
		v := fetched.Time
		f.LastFetchedAt = &v
	}
	if next.Valid {
		v := next.Time
		f.NextFetchAt = &v
	}
	return f, nil
}

// ListRSSFeeds returns every feed with unread and total article counts, ordered by folder and title.
func (s *Store) ListRSSFeeds() ([]RSSFeed, error) {
	rows, err := s.db.Query(`SELECT ` + prefixed("f.", feedCols) + `,
		COALESCE(SUM(CASE WHEN a.read=0 THEN 1 ELSE 0 END), 0), COUNT(a.id)
		FROM rss_feeds f LEFT JOIN rss_articles a ON a.feed_id=f.id
		GROUP BY f.id ORDER BY f.folder, f.sort_order, f.title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RSSFeed{}
	for rows.Next() {
		var unread, total int
		f, err := scanFeed(rows, &unread, &total)
		if err != nil {
			return nil, err
		}
		f.Unread, f.Total = unread, total
		out = append(out, f)
	}
	return out, rows.Err()
}

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// GetRSSFeed returns one feed.
func (s *Store) GetRSSFeed(id string) (*RSSFeed, error) {
	f, err := scanFeed(s.db.QueryRow(`SELECT `+feedCols+` FROM rss_feeds WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// FindRSSFeed returns the feed with this kind and URL, or ErrNotFound.
func (s *Store) FindRSSFeed(kind, url string) (*RSSFeed, error) {
	f, err := scanFeed(s.db.QueryRow(`SELECT `+feedCols+` FROM rss_feeds WHERE kind=? AND url=?`, kind, url))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// ErrFeedExists is returned when subscribing to a feed twice.
var ErrFeedExists = errors.New("已经订阅过这个源")

func cleanFolder(v string) (string, error) {
	v = strings.TrimSpace(v)
	if len([]rune(v)) > maxRSSFolderName {
		return "", fmt.Errorf("分组名不能超过 %d 个字符", maxRSSFolderName)
	}
	return v, nil
}

func clipRunes(v string, n int) string {
	v = strings.TrimSpace(v)
	r := []rune(v)
	if len(r) > n {
		return string(r[:n])
	}
	return v
}

// CreateRSSFeed inserts a subscription.
func (s *Store) CreateRSSFeed(f RSSFeed) (*RSSFeed, error) {
	if f.Kind == "" {
		f.Kind = FeedKindRSS
	}
	if f.Kind != FeedKindRSS && f.Kind != FeedKindQiaomu && f.Kind != FeedKindYouTube && f.Kind != FeedKindBilibili && f.Kind != FeedKindVideoInbox && f.Kind != FeedKindPush {
		return nil, fmt.Errorf("未知的订阅类型 %q", f.Kind)
	}
	f.URL = strings.TrimSpace(f.URL)
	if f.URL == "" {
		return nil, errors.New("订阅地址不能为空")
	}
	if f.FullText == "" {
		f.FullText = FullTextAuto
	}
	if !validFullText[f.FullText] {
		return nil, errors.New("全文策略无效")
	}
	if f.Kind == FeedKindPush {
		f.FullText = FullTextNever // pushed articles have no page to extract from
	}
	var err error
	if f.Folder, err = cleanFolder(f.Folder); err != nil {
		return nil, err
	}
	f.Title = clipRunes(f.Title, maxFeedTitle)
	if _, err := s.FindRSSFeed(f.Kind, f.URL); err == nil {
		return nil, ErrFeedExists
	}
	f.ID = uuid.NewString()
	f.CreatedAt = time.Now().UTC()
	_, err = s.db.Exec(`INSERT INTO rss_feeds (id, kind, url, title, site_url, folder, full_text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Kind, f.URL, f.Title, f.SiteURL, f.Folder, f.FullText, f.CreatedAt)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModRSS, "feed", RSSFeedSyncID(f.Kind, f.URL), false)
	return &f, nil
}

// UpdateRSSFeed applies p.
func (s *Store) UpdateRSSFeed(id string, p RSSFeedPatch) (*RSSFeed, error) {
	f, err := s.GetRSSFeed(id)
	if err != nil {
		return nil, err
	}
	if p.Title != nil {
		f.Title = clipRunes(*p.Title, maxFeedTitle)
	}
	if p.Folder != nil {
		if f.Folder, err = cleanFolder(*p.Folder); err != nil {
			return nil, err
		}
	}
	if p.FullText != nil {
		if !validFullText[*p.FullText] {
			return nil, errors.New("全文策略无效")
		}
		f.FullText = *p.FullText
	}
	if f.Kind == FeedKindPush {
		f.FullText = FullTextNever
	}
	_, err = s.db.Exec(`UPDATE rss_feeds SET title=?, folder=?, full_text=? WHERE id=?`, f.Title, f.Folder, f.FullText, id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModRSS, "feed", RSSFeedSyncID(f.Kind, f.URL), false)
	return f, nil
}

// RenameRSSFolder moves every feed of folder from to folder to ("" removes the folder).
func (s *Store) RenameRSSFolder(from, to string) (int, error) {
	to, err := cleanFolder(to)
	if err != nil {
		return 0, err
	}
	fromTrim := strings.TrimSpace(from)
	type feedKey struct{ kind, url string }
	var affected []feedKey
	if rows, qerr := s.db.Query(`SELECT kind, url FROM rss_feeds WHERE folder=?`, fromTrim); qerr == nil {
		for rows.Next() {
			var fk feedKey
			if rows.Scan(&fk.kind, &fk.url) == nil {
				affected = append(affected, fk)
			}
		}
		_ = rows.Close()
	}
	res, err := s.db.Exec(`UPDATE rss_feeds SET folder=? WHERE folder=?`, to, fromTrim)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		for _, fk := range affected {
			s.RecordSyncChange(SyncModRSS, "feed", RSSFeedSyncID(fk.kind, fk.url), false)
		}
		s.renameRuleFolder(fromTrim, to)
	}
	return int(n), nil
}

// DeleteRSSFeed removes a feed and its articles; it returns the number of articles removed.
func (s *Store) DeleteRSSFeed(id string) (int, error) {
	feed, _ := s.GetRSSFeed(id)
	rows, err := s.db.Query(`SELECT id FROM rss_articles WHERE feed_id=?`, id)
	if err != nil {
		return 0, err
	}
	var articleIDs []string
	for rows.Next() {
		var aid string
		if err := rows.Scan(&aid); err == nil {
			articleIDs = append(articleIDs, aid)
		}
	}
	_ = rows.Close()

	res, err := s.db.Exec(`DELETE FROM rss_feeds WHERE id=?`, id)
	if err != nil {
		return 0, err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return 0, ErrNotFound
	}
	if len(articleIDs) > 0 {
		s.deleteRSSCacheArticles(articleIDs)
	}
	if feed != nil {
		s.RecordSyncChange(SyncModRSS, "feed", RSSFeedSyncID(feed.Kind, feed.URL), true)
	}
	return len(articleIDs), nil
}

func (s *Store) deleteRSSCacheArticles(ids []string) {
	for _, id := range ids {
		_ = s.DeleteReadingChat(RSSChatSubject(id))
	}
	if s.cacheDB == nil || len(ids) == 0 {
		return
	}
	const chunkSize = 200
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return
	}
	for i := 0; i < len(ids); i += chunkSize {
		end := i + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[i:end]
		ph := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for j, id := range chunk {
			args[j] = id
		}
		_, _ = tx.Exec(`DELETE FROM rss_article_bodies WHERE article_id IN (`+ph+`)`, args...)
		_, _ = tx.Exec(`DELETE FROM rss_article_fts WHERE rowid IN (SELECT id FROM rss_article_fts_ids WHERE article_id IN (`+ph+`))`, args...)
		_, _ = tx.Exec(`DELETE FROM rss_article_fts_ids WHERE article_id IN (`+ph+`)`, args...)
		_, _ = tx.Exec(`DELETE FROM rss_article_ai WHERE article_id IN (`+ph+`)`, args...)
	}
	_ = tx.Commit()
}

// RSSFetchResult is what one fetch of a feed learned.
type RSSFetchResult struct {
	Title        string // updates an empty feed title
	SiteURL      string
	ETag         string
	LastModified string
	Err          error
	Next         time.Time
}

// RecordRSSFetch stores the outcome of a fetch.
func (s *Store) RecordRSSFetch(id string, r RSSFetchResult) error {
	now := time.Now().UTC()
	if r.Err != nil {
		msg := clipRunes(r.Err.Error(), 500)
		_, err := s.db.Exec(`UPDATE rss_feeds SET last_fetched_at=?, last_error=?, error_count=error_count+1, next_fetch_at=? WHERE id=?`,
			now, msg, r.Next.UTC(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE rss_feeds SET last_fetched_at=?, last_error='', error_count=0, next_fetch_at=?,
		etag=?, last_modified=?,
		title=CASE WHEN title='' THEN ? ELSE title END,
		site_url=CASE WHEN ?<>'' THEN ? ELSE site_url END
		WHERE id=?`,
		now, r.Next.UTC(), r.ETag, r.LastModified, clipRunes(r.Title, maxFeedTitle), r.SiteURL, r.SiteURL, id)
	return err
}

// ---------------------------------------------------------------- articles

const articleCols = `a.id, a.feed_id, a.guid, a.url, a.title, a.title_zh, a.author, a.published_at, a.sort_at, a.image, a.audio, a.media_kind, a.video_id, a.duration_s, a.summary, a.read, a.starred, a.later, a.later_at, a.created_at, f.title, f.kind`

func scanArticle(r rowScanner, extra ...any) (RSSArticle, error) {
	var a RSSArticle
	var pub, laterAt sql.NullTime
	dest := []any{&a.ID, &a.FeedID, &a.GUID, &a.URL, &a.Title, &a.TitleZh, &a.Author, &pub, &a.SortAt, &a.Image, &a.Audio, &a.MediaKind, &a.VideoID, &a.DurationS, &a.Summary, &a.Read, &a.Starred, &a.Later, &laterAt, &a.CreatedAt, &a.FeedTitle, &a.FeedKind}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return a, err
	}
	if pub.Valid {
		v := pub.Time
		a.PublishedAt = &v
	}
	if laterAt.Valid {
		v := laterAt.Time.UTC()
		a.LaterAt = &v
	}
	return a, nil
}

// UpsertRSSArticles stores the entries of a feed. Existing entries keep their read / starred
// state and extracted full text; new entries are returned. Heavy HTML bodies are gzip-compressed
// and written to cache.db rather than dashbord.db.
func (s *Store) UpsertRSSArticles(feedID string, list []RSSArticle) ([]RSSArticle, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var added []RSSArticle
	type bodyWrite struct {
		id      string
		content string
		starred bool
	}
	var bodies []bodyWrite

	for _, a := range list {
		a.GUID = strings.TrimSpace(a.GUID)
		if a.GUID == "" {
			continue
		}
		a.Title = clipRunes(a.Title, maxArticleRunes)
		a.Summary = clipRunes(a.Summary, maxArticleRunes)
		if len(a.Content) > maxArticleHTML {
			a.Content = a.Content[:maxArticleHTML]
		}
		a.SortAt = now
		if a.PublishedAt != nil {
			p := a.PublishedAt.UTC()
			a.PublishedAt = &p
			if p.Before(now) {
				a.SortAt = p
			}
		}
		var existing string
		var starred bool
		err := tx.QueryRow(`SELECT id, starred FROM rss_articles WHERE feed_id=? AND guid=?`, feedID, a.GUID).Scan(&existing, &starred)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			a.ID = uuid.NewString()
			a.FeedID = feedID
			a.CreatedAt = now
			_, err = tx.Exec(`INSERT INTO rss_articles (id, feed_id, guid, url, title, title_zh, author, published_at, sort_at, image, audio, media_kind, video_id, duration_s, summary, content, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
				a.ID, feedID, a.GUID, a.URL, a.Title, a.TitleZh, a.Author, nullTime(a.PublishedAt), a.SortAt, a.Image, a.Audio, a.MediaKind, a.VideoID, a.DurationS, a.Summary, now)
			if err != nil {
				return nil, err
			}
			if a.Content != "" {
				bodies = append(bodies, bodyWrite{id: a.ID, content: a.Content})
			}
			added = append(added, a)
		case err != nil:
			return nil, err
		default:
			// Keep sort_at stable so updated entries do not jump to the top of the list.
			_, err = tx.Exec(`UPDATE rss_articles SET url=?, title=?, title_zh=?, author=?, published_at=?, image=?, audio=?, media_kind=CASE WHEN ?!='' THEN ? ELSE media_kind END, video_id=CASE WHEN ?!='' THEN ? ELSE video_id END, duration_s=CASE WHEN ?>0 THEN ? ELSE duration_s END, summary=? WHERE id=?`,
				a.URL, a.Title, a.TitleZh, a.Author, nullTime(a.PublishedAt), a.Image, a.Audio, a.MediaKind, a.MediaKind, a.VideoID, a.VideoID, a.DurationS, a.DurationS, a.Summary, existing)
			if err != nil {
				return nil, err
			}
			if a.Content != "" {
				bodies = append(bodies, bodyWrite{id: existing, content: a.Content, starred: starred})
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	if len(bodies) > 0 && s.cacheDB != nil {
		ctxTx, err := s.cacheDB.Begin()
		if err != nil {
			return added, err
		}
		var starredUpdates []struct {
			id  string
			cGz []byte
		}
		for _, b := range bodies {
			cGz, err := gzipCompress(b.content)
			if err != nil {
				_ = ctxTx.Rollback()
				return added, err
			}
			if _, err := ctxTx.Exec(`
				INSERT INTO rss_article_bodies (article_id, content_gz, full_content_gz, full_error, updated_at)
				VALUES (?, ?, x'', '', ?)
				ON CONFLICT(article_id) DO UPDATE SET content_gz=excluded.content_gz, updated_at=excluded.updated_at
			`, b.id, cGz, now); err != nil {
				_ = ctxTx.Rollback()
				return added, err
			}
			if b.starred {
				starredUpdates = append(starredUpdates, struct {
					id  string
					cGz []byte
				}{id: b.id, cGz: cGz})
			}
		}
		if err := ctxTx.Commit(); err != nil {
			return added, err
		}
		for _, su := range starredUpdates {
			_, _ = s.db.Exec(`
				INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
				VALUES (?, ?, x'', ?)
				ON CONFLICT(article_id) DO UPDATE SET content_gz=excluded.content_gz, updated_at=excluded.updated_at
			`, su.id, su.cGz, now)
		}
	}
	return added, nil
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

// rssFilterSQL is the WHERE conditions (over rss_articles a JOIN rss_feeds f) and the order column of
// f, without its cursor. Listing and "mark all read" share it, so what is marked is what is listed.
func (s *Store) rssFilterSQL(f RSSFilter) (where []string, args []any, orderCol string) {
	if f.FeedID != "" {
		where = append(where, `a.feed_id=?`)
		args = append(args, f.FeedID)
	}
	if f.Folder == FolderNone {
		where = append(where, `f.folder=''`)
	} else if f.Folder != "" {
		where = append(where, `f.folder=?`)
		args = append(args, f.Folder)
	}
	if f.Unread {
		where = append(where, `a.read=0`)
	}
	if f.Starred {
		where = append(where, `a.starred=1`)
	}
	if f.Later {
		where = append(where, `a.later=1`)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		cond := `a.title LIKE ? ESCAPE '\' OR a.title_zh LIKE ? ESCAPE '\' OR a.summary LIKE ? ESCAPE '\' OR a.author LIKE ? ESCAPE '\'`
		l := likeArg(q)
		args = append(args, l, l, l, l)
		if ids := s.searchRSSBodies(q); len(ids) > 0 {
			cond += ` OR a.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`
			args = append(args, ids...)
		}
		where = append(where, `(`+cond+`)`)
	}
	orderCol = `a.sort_at`
	if f.Later {
		orderCol = `COALESCE(a.later_at, a.sort_at)`
	}
	return where, args, orderCol
}

// ListRSSArticles returns articles (without content) matching f, newest first.
func (s *Store) ListRSSArticles(f RSSFilter) ([]RSSArticle, error) {
	where, args, orderCol := s.rssFilterSQL(f)
	if !f.BeforeAt.IsZero() {
		where = append(where, `(`+orderCol+` < ? OR (`+orderCol+` = ? AND a.id < ?))`)
		args = append(args, f.BeforeAt.UTC(), f.BeforeAt.UTC(), f.BeforeID)
	}
	query := `SELECT ` + articleCols + ` FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, ` AND `)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = rssDefaultLimit
	}
	if limit > rssMaxLimit {
		limit = rssMaxLimit
	}
	query += fmt.Sprintf(` ORDER BY %s DESC, a.id DESC LIMIT %d`, orderCol, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RSSArticle{}
	for rows.Next() {
		a, err := scanArticle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetRSSArticle returns one article with its content loaded from cache.db (or starred snapshot fallback).
func (s *Store) GetRSSArticle(id string) (*RSSArticle, error) {
	a, err := scanArticle(s.db.QueryRow(`SELECT `+articleCols+` FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var cGz, fGz []byte
	var fullErr string
	if s.cacheDB != nil {
		_ = s.cacheDB.QueryRow(`SELECT content_gz, full_content_gz, full_error FROM rss_article_bodies WHERE article_id=?`, id).Scan(&cGz, &fGz, &fullErr)
	}
	if a.FeedKind == FeedKindPush {
		if body, ok := s.pushBody(id); ok {
			a.Content = body
			return &a, nil
		}
	}
	if len(cGz) == 0 && len(fGz) == 0 && a.Starred {
		_ = s.db.QueryRow(`SELECT content_gz, full_content_gz FROM rss_starred_snapshots WHERE article_id=?`, id).Scan(&cGz, &fGz)
	}
	if len(cGz) > 0 {
		if v, err := gzipDecompress(cGz); err == nil {
			a.Content = v
		}
	}
	if len(fGz) > 0 {
		if v, err := gzipDecompress(fGz); err == nil {
			a.FullContent = v
		}
	}
	a.FullError = fullErr
	return &a, nil
}

// SetRSSArticleState changes the read and / or starred flags, maintaining rss_starred_snapshots.
func (s *Store) SetRSSArticleState(id string, read, starred *bool) error {
	return s.SetRSSArticleFlags(id, read, starred, nil)
}

// SetRSSArticleFlags changes read, starred, and / or later flags, maintaining rss_starred_snapshots and sync outbox.
func (s *Store) SetRSSArticleFlags(id string, read, starred, later *bool) error {
	var sets []string
	var args []any
	if read != nil {
		sets = append(sets, `read=?`)
		args = append(args, *read)
	}
	if starred != nil {
		sets = append(sets, `starred=?`)
		args = append(args, *starred)
	}
	if later != nil {
		sets = append(sets, `later=?`)
		args = append(args, *later)
		if *later {
			sets = append(sets, `later_at=?`)
			args = append(args, time.Now().UTC().Truncate(time.Second))
		} else {
			sets = append(sets, `later_at=NULL`)
		}
	}
	if len(sets) == 0 {
		return nil
	}
	res, err := s.db.Exec(`UPDATE rss_articles SET `+strings.Join(sets, ", ")+` WHERE id=?`, append(args, id)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if starred != nil {
		if *starred {
			s.syncStarredSnapshotFromCache(id)
		} else {
			_, _ = s.db.Exec(`DELETE FROM rss_starred_snapshots WHERE article_id=?`, id)
		}
	}
	var fk, fu, guid string
	if err := s.db.QueryRow(`SELECT f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, id).Scan(&fk, &fu, &guid); err == nil && guid != "" {
		s.RecordSyncChange(SyncModRSS, "article_state", RSSArticleSyncID(fk, fu, guid), false)
	}
	return nil
}

func (s *Store) syncStarredSnapshotFromCache(id string) {
	if s.cacheDB == nil {
		return
	}
	var cGz, fGz []byte
	if err := s.cacheDB.QueryRow(`SELECT content_gz, full_content_gz FROM rss_article_bodies WHERE article_id=?`, id).Scan(&cGz, &fGz); err != nil {
		return
	}
	if len(cGz) == 0 && len(fGz) == 0 {
		return
	}
	_, _ = s.db.Exec(`
		INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(article_id) DO UPDATE SET content_gz=excluded.content_gz, full_content_gz=excluded.full_content_gz, updated_at=excluded.updated_at
	`, id, cGz, fGz, time.Now().UTC())
}

// MarkRSSRead marks every unread article matching f as read and returns their IDs (for undo).
// BeforeAt is inclusive here and compares the view's own order column (later_at for 稍后查看).
func (s *Store) MarkRSSRead(f RSSFilter) ([]string, error) {
	where, args, orderCol := s.rssFilterSQL(f)
	where = append(where, `a.read=0`)
	if !f.BeforeAt.IsZero() {
		where = append(where, orderCol+` <= ?`)
		args = append(args, f.BeforeAt.UTC())
	}
	rows, err := s.db.Query(`SELECT a.id FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE `+strings.Join(where, ` AND `), args...)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, s.SetRSSReadBulk(ids, true)
}

// SetRSSReadBulk sets the read flag of many articles; unknown IDs are ignored.
func (s *Store) SetRSSReadBulk(ids []string, read bool) error {
	const chunk = 500
	for len(ids) > 0 {
		part := ids[:min(chunk, len(ids))]
		ids = ids[len(part):]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(part)), ",")
		args := make([]any, 0, len(part)+1)
		args = append(args, read)
		for _, id := range part {
			args = append(args, id)
		}
		if _, err := s.db.Exec(`UPDATE rss_articles SET read=? WHERE id IN (`+marks+`)`, args...); err != nil {
			return err
		}
		rows, err := s.db.Query(`SELECT f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.guid<>'' AND a.id IN (`+marks+`)`, args[1:]...)
		if err != nil {
			return err
		}
		var keys []string
		for rows.Next() {
			var kind, url, guid string
			if rows.Scan(&kind, &url, &guid) == nil {
				keys = append(keys, RSSArticleSyncID(kind, url, guid))
			}
		}
		rows.Close()
		for _, k := range keys {
			s.RecordSyncChange(SyncModRSS, "article_state", k, false)
		}
	}
	return nil
}

// SetRSSFullContent stores the extracted article (or why extraction failed) in cache.db.
func (s *Store) SetRSSFullContent(id, html string, extractErr error) error {
	msg := ""
	if extractErr != nil {
		msg = clipRunes(extractErr.Error(), 300)
	}
	if len(html) > maxArticleHTML {
		html = html[:maxArticleHTML]
	}
	fGz, err := gzipCompress(html)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if s.cacheDB != nil {
		_, err = s.cacheDB.Exec(`
			INSERT INTO rss_article_bodies (article_id, content_gz, full_content_gz, full_error, updated_at)
			VALUES (?, x'', ?, ?, ?)
			ON CONFLICT(article_id) DO UPDATE SET full_content_gz=excluded.full_content_gz, full_error=excluded.full_error, updated_at=excluded.updated_at
		`, id, fGz, msg, now)
		if err != nil {
			return err
		}
	}
	var starred bool
	if err := s.db.QueryRow(`SELECT starred FROM rss_articles WHERE id=?`, id).Scan(&starred); err == nil && starred && len(fGz) > 0 {
		_, _ = s.db.Exec(`
			INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
			VALUES (?, x'', ?, ?)
			ON CONFLICT(article_id) DO UPDATE SET full_content_gz=excluded.full_content_gz, updated_at=excluded.updated_at
		`, id, fGz, now)
	}
	return nil
}

// RSSCounts are the totals shown on the workbench.
type RSSCounts struct {
	Feeds   int
	Failed  int
	Unread  int
	Starred int
	Later   int
}

// RSSCounts returns the reader totals.
func (s *Store) RSSCounts() (RSSCounts, error) {
	var c RSSCounts
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM rss_feeds),
		(SELECT COUNT(*) FROM rss_feeds WHERE last_error<>''),
		(SELECT COUNT(*) FROM rss_articles WHERE read=0),
		(SELECT COUNT(*) FROM rss_articles WHERE starred=1),
		(SELECT COUNT(*) FROM rss_articles WHERE later=1)`).Scan(&c.Feeds, &c.Failed, &c.Unread, &c.Starred, &c.Later)
	return c, err
}

// PruneRSS deletes read unstarred articles older than retention,
// keeps at most MaxArticlesFeed read unstarred articles per feed (leaving unread,
// starred, later, and collected articles untouched), removes deleted and
// orphaned rows from cache.db, and runs incremental_vacuum on cache.db.
func (s *Store) PruneRSS(retention time.Duration) (int, error) {
	now := time.Now().UTC()
	var removedIDs []string

	collectIDs := func(query string, args ...any) ([]string, error) {
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}

	// Articles collected into 收藏 (rss:<natural id> sources) are kept like starred ones.
	keepSQL, keepArgs := s.collectedRSSArticleFilter()
	keepSQL += rssAnnotatedKeep

	var n1 int64
	if retention > 0 {
		cutoff := now.Add(-retention)
		if ids, err := collectIDs(`SELECT id FROM rss_articles WHERE read=1 AND starred=0 AND later=0 AND sort_at < ?`+keepSQL, append([]any{cutoff}, keepArgs...)...); err == nil {
			removedIDs = append(removedIDs, ids...)
		}
		res, err := s.db.Exec(`DELETE FROM rss_articles WHERE read=1 AND starred=0 AND later=0 AND sort_at < ?`+keepSQL, append([]any{cutoff}, keepArgs...)...)
		if err != nil {
			return 0, err
		}
		n1, _ = res.RowsAffected()
	}

	capSQL := `SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY feed_id ORDER BY sort_at DESC, id DESC) AS rn FROM rss_articles) WHERE rn > ?`
	if ids, err := collectIDs(`SELECT id FROM rss_articles WHERE read=1 AND starred=0 AND later=0 AND id IN (`+capSQL+`)`+keepSQL, append([]any{MaxArticlesFeed}, keepArgs...)...); err == nil {
		removedIDs = append(removedIDs, ids...)
	}
	res, err := s.db.Exec(`DELETE FROM rss_articles WHERE read=1 AND starred=0 AND later=0 AND id IN (`+capSQL+`)`+keepSQL, append([]any{MaxArticlesFeed}, keepArgs...)...)
	if err != nil {
		if len(removedIDs) > 0 {
			s.deleteRSSCacheArticles(removedIDs)
		}
		return int(n1), err
	}
	n2, _ := res.RowsAffected()

	if len(removedIDs) > 0 {
		s.deleteRSSCacheArticles(removedIDs)
	}
	orphans := s.pruneOrphanedRSSCache()
	if len(removedIDs) > 0 || orphans > 0 {
		s.incrementalVacuumCache(0)
	}
	return int(n1 + n2), nil
}

// pruneOrphanedRSSCache removes cache.db rows whose article_id no longer exists in rss_articles.
// It queries cache.db before rss_articles so concurrently inserted articles (which commit to
// rss_articles before writing cache.db) are never mistaken for orphans.
func (s *Store) pruneOrphanedRSSCache() int {
	if s.cacheDB == nil {
		return 0
	}
	crows, err := s.cacheDB.Query(`SELECT article_id FROM rss_article_bodies UNION SELECT article_id FROM rss_article_ai UNION SELECT article_id FROM rss_article_fts_ids`)
	if err != nil {
		return 0
	}
	var cachedIDs []string
	for crows.Next() {
		var id string
		if err := crows.Scan(&id); err == nil {
			cachedIDs = append(cachedIDs, id)
		}
	}
	_ = crows.Close()
	if crows.Err() != nil || len(cachedIDs) == 0 {
		return 0
	}

	rows, err := s.db.Query(`SELECT id FROM rss_articles`)
	if err != nil {
		return 0
	}
	existing := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			existing[id] = struct{}{}
		}
	}
	_ = rows.Close()
	if rows.Err() != nil {
		return 0
	}

	var orphans []string
	for _, id := range cachedIDs {
		if _, ok := existing[id]; !ok {
			orphans = append(orphans, id)
		}
	}
	if len(orphans) > 0 {
		s.deleteRSSCacheArticles(orphans)
	}
	return len(orphans)
}

// ---------------------------------------------------------------- AI results

// RSSAIResult is a cached AI output for an article (e.g. a full translation).
type RSSAIResult struct {
	Kind      string    `json:"kind"`
	Content   string    `json:"content"`
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"created_at"`
}

// GetRSSAI returns a cached AI result from cache.db, or ErrNotFound.
func (s *Store) GetRSSAI(articleID, kind string) (*RSSAIResult, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	r := RSSAIResult{Kind: kind}
	var gz []byte
	err := s.cacheDB.QueryRow(`SELECT content_gz, model, created_at FROM rss_article_ai WHERE article_id=? AND kind=?`, articleID, kind).Scan(&gz, &r.Model, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Content, err = gzipDecompress(gz)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// SaveRSSAI caches a gzip-compressed AI result in cache.db.
func (s *Store) SaveRSSAI(articleID, kind, content, model string) error {
	if s.cacheDB == nil {
		return errors.New("cache database unavailable")
	}
	gz, err := gzipCompress(content)
	if err != nil {
		return err
	}
	_, err = s.cacheDB.Exec(`INSERT INTO rss_article_ai (article_id, kind, content_gz, model, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(article_id, kind) DO UPDATE SET content_gz=excluded.content_gz, model=excluded.model, created_at=excluded.created_at`,
		articleID, kind, gz, model, time.Now().UTC())
	return err
}

// DeleteRSSAI removes a cached AI result from cache.db.
func (s *Store) DeleteRSSAI(articleID, kind string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`DELETE FROM rss_article_ai WHERE article_id=? AND kind=?`, articleID, kind)
	return err
}

// GetRSSStarredSnapshot returns the gzip-decompressed content and full content saved for a starred article.
func (s *Store) GetRSSStarredSnapshot(articleID string) (content, fullContent string, ok bool) {
	var cGz, fGz []byte
	err := s.db.QueryRow(`SELECT content_gz, full_content_gz FROM rss_starred_snapshots WHERE article_id=?`, articleID).Scan(&cGz, &fGz)
	if err != nil {
		return "", "", false
	}
	c, _ := gzipDecompress(cGz)
	f, _ := gzipDecompress(fGz)
	return c, f, true
}

// SaveRSSStarredSnapshot saves gzip-compressed content for a starred article in dashbord.db and cache.db.
func (s *Store) SaveRSSStarredSnapshot(articleID, content, fullContent string) error {
	cGz, err := gzipCompress(content)
	if err != nil {
		return err
	}
	fGz, err := gzipCompress(fullContent)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := s.db.Exec(`
		INSERT INTO rss_starred_snapshots (article_id, content_gz, full_content_gz, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(article_id) DO UPDATE SET content_gz=excluded.content_gz, full_content_gz=excluded.full_content_gz, updated_at=excluded.updated_at
	`, articleID, cGz, fGz, now); err != nil {
		return err
	}
	if s.cacheDB != nil {
		_, _ = s.cacheDB.Exec(`
			INSERT INTO rss_article_bodies (article_id, content_gz, full_content_gz, full_error, updated_at)
			VALUES (?, ?, ?, '', ?)
			ON CONFLICT(article_id) DO UPDATE SET
				content_gz=CASE WHEN length(excluded.content_gz)>0 THEN excluded.content_gz ELSE rss_article_bodies.content_gz END,
				full_content_gz=CASE WHEN length(excluded.full_content_gz)>0 THEN excluded.full_content_gz ELSE rss_article_bodies.full_content_gz END,
				updated_at=excluded.updated_at
		`, articleID, cGz, fGz, now)
	}
	return nil
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// RSSArticleStateSync is the portable state layer for a read, starred, or view-later article.
// Unstarred articles never include HTML bodies; starred articles carry their snapshot content;
// view-later and video_inbox items preserve lightweight metadata/media URLs so remote devices can play/read immediately.
type RSSArticleStateSync struct {
	FeedKind    string     `json:"feed_kind"`
	FeedURL     string     `json:"feed_url"`
	GUID        string     `json:"guid"`
	URL         string     `json:"url,omitempty"`
	Title       string     `json:"title,omitempty"`
	TitleZh     string     `json:"title_zh,omitempty"`
	Author      string     `json:"author,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	SortAt      time.Time  `json:"sort_at"`
	Image       string     `json:"image,omitempty"`
	Audio       string     `json:"audio,omitempty"`
	MediaKind   string     `json:"media_kind,omitempty"`
	VideoID     string     `json:"video_id,omitempty"`
	DurationS   int        `json:"duration_s,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	Read        bool       `json:"read"`
	Starred     bool       `json:"starred"`
	Later       bool       `json:"later,omitempty"`
	LaterAt     *time.Time `json:"later_at,omitempty"`
	// Only populated when Starred == true.
	Content     string `json:"content,omitempty"`
	FullContent string `json:"full_content,omitempty"`
}

// SyncUpsertRSSFeed upserts a feed by natural key (kind, url) without emitting to outbox.
func (s *Store) SyncUpsertRSSFeed(f RSSFeed) (*RSSFeed, error) {
	if f.Kind == "" {
		f.Kind = FeedKindRSS
	}
	if f.FullText == "" || !validFullText[f.FullText] {
		f.FullText = FullTextAuto
	}
	if f.Kind == FeedKindPush {
		f.FullText = FullTextNever
	}
	existing, err := s.FindRSSFeed(f.Kind, f.URL)
	if err == nil {
		_, err = s.db.Exec(`UPDATE rss_feeds SET title=?, site_url=?, folder=?, full_text=?, sort_order=? WHERE id=?`,
			f.Title, f.SiteURL, f.Folder, f.FullText, f.SortOrder, existing.ID)
		if err != nil {
			return nil, err
		}
		return s.GetRSSFeed(existing.ID)
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if f.ID == "" {
		f.ID = uuid.NewString()
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now().UTC()
	}
	_, err = s.db.Exec(`INSERT INTO rss_feeds (id, kind, url, title, site_url, folder, full_text, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Kind, f.URL, f.Title, f.SiteURL, f.Folder, f.FullText, f.SortOrder, f.CreatedAt.UTC())
	if err != nil {
		return nil, err
	}
	return s.GetRSSFeed(f.ID)
}

// SyncDeleteRSSFeedByNaturalKey deletes a feed by (kind, url) without emitting to outbox.
func (s *Store) SyncDeleteRSSFeedByNaturalKey(kind, url string) error {
	f, err := s.FindRSSFeed(kind, url)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, _ := s.db.Query(`SELECT id FROM rss_articles WHERE feed_id=?`, f.ID)
	var aids []string
	if rows != nil {
		for rows.Next() {
			var aid string
			if rows.Scan(&aid) == nil {
				aids = append(aids, aid)
			}
		}
		_ = rows.Close()
	}
	_, err = s.db.Exec(`DELETE FROM rss_feeds WHERE id=?`, f.ID)
	if len(aids) > 0 {
		s.deleteRSSCacheArticles(aids)
	}
	return err
}

// ListRSSArticleStatesForSync exports all starred articles (with snapshots), view-later items,
// pasted video_inbox items, plus read articles newer than readSince.
func (s *Store) ListRSSArticleStatesForSync(readSince time.Time) ([]RSSArticleStateSync, error) {
	rows, err := s.db.Query(`
		SELECT a.id, f.kind, f.url, a.guid, a.url, a.title, a.title_zh, a.author, a.published_at, a.sort_at, a.image, a.audio, a.media_kind, a.video_id, a.duration_s, a.summary, a.read, a.starred, a.later, a.later_at
		FROM rss_articles a JOIN rss_feeds f ON f.id = a.feed_id
		WHERE a.starred = 1 OR a.later = 1 OR f.kind = 'video_inbox' OR (a.read = 1 AND a.sort_at >= ?)
		ORDER BY f.kind, f.url, a.guid
	`, readSince.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rowItem struct {
		id string
		st RSSArticleStateSync
	}
	var items []rowItem
	for rows.Next() {
		var r rowItem
		var pub, laterAt sql.NullTime
		if err := rows.Scan(&r.id, &r.st.FeedKind, &r.st.FeedURL, &r.st.GUID, &r.st.URL, &r.st.Title, &r.st.TitleZh, &r.st.Author, &pub, &r.st.SortAt, &r.st.Image, &r.st.Audio, &r.st.MediaKind, &r.st.VideoID, &r.st.DurationS, &r.st.Summary, &r.st.Read, &r.st.Starred, &r.st.Later, &laterAt); err != nil {
			return nil, err
		}
		if pub.Valid {
			t := pub.Time.UTC()
			r.st.PublishedAt = &t
		}
		if laterAt.Valid && r.st.Later {
			t := laterAt.Time.UTC().Truncate(time.Second)
			r.st.LaterAt = &t
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]RSSArticleStateSync, 0, len(items))
	for _, it := range items {
		if it.st.Starred {
			if c, f, ok := s.GetRSSStarredSnapshot(it.id); ok {
				it.st.Content, it.st.FullContent = c, f
			} else if fullArt, err := s.GetRSSArticle(it.id); err == nil {
				it.st.Content, it.st.FullContent = fullArt.Content, fullArt.FullContent
			}
		} else if !it.st.Later && it.st.FeedKind != FeedKindVideoInbox {
			// For read-only state sync, keep payload tiny (omit metadata/body).
			it.st.URL, it.st.Title, it.st.TitleZh, it.st.Author, it.st.Summary, it.st.Image, it.st.Audio = "", "", "", "", "", "", ""
		}
		out = append(out, it.st)
	}
	return out, nil
}

// ListClearedRSSArticleStatesForSync returns minimal false-flag sync records for previously-synced
// article_state IDs whose underlying article still exists in rss_articles (i.e. feed was NOT deleted,
// the user simply cleared later/starred/read back to false).
func (s *Store) ListClearedRSSArticleStatesForSync(trackedSyncIDs map[string]bool) ([]RSSArticleStateSync, error) {
	if len(trackedSyncIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT f.kind, f.url, a.guid, a.sort_at, a.media_kind, a.video_id, a.duration_s
		FROM rss_articles a JOIN rss_feeds f ON f.id = a.feed_id
		WHERE a.starred = 0 AND a.later = 0 AND a.read = 0 AND f.kind <> 'video_inbox'
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RSSArticleStateSync
	for rows.Next() {
		var st RSSArticleStateSync
		if err := rows.Scan(&st.FeedKind, &st.FeedURL, &st.GUID, &st.SortAt, &st.MediaKind, &st.VideoID, &st.DurationS); err != nil {
			return nil, err
		}
		if trackedSyncIDs[RSSArticleSyncID(st.FeedKind, st.FeedURL, st.GUID)] {
			st.SortAt = st.SortAt.UTC().Truncate(time.Second)
			out = append(out, st)
		}
	}
	return out, rows.Err()
}

// FindRSSArticleByNaturalKey looks up an article by (feed_kind, feed_url, guid).
func (s *Store) FindRSSArticleByNaturalKey(feedKind, feedURL, guid string) (*RSSArticle, error) {
	a, err := scanArticle(s.db.QueryRow(`
		SELECT `+articleCols+` FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id
		WHERE f.kind=? AND f.url=? AND a.guid=?
	`, feedKind, feedURL, guid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// SyncUpsertRSSArticleState applies remote read/starred/later state (and starred snapshot) without emitting to outbox.
func (s *Store) SyncUpsertRSSArticleState(st RSSArticleStateSync) error {
	feed, err := s.FindRSSFeed(st.FeedKind, st.FeedURL)
	if errors.Is(err, ErrNotFound) {
		// If the feed hasn't been created yet locally, create a stub feed for starred, view-later, or video_inbox items.
		if !st.Starred && !st.Later && st.FeedKind != FeedKindVideoInbox {
			return nil
		}
		title := st.FeedURL
		if st.FeedKind == FeedKindVideoInbox {
			title = "单个视频"
		}
		feed, err = s.SyncUpsertRSSFeed(RSSFeed{Kind: st.FeedKind, URL: st.FeedURL, Title: title})
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	var laterAt any
	if st.Later {
		if st.LaterAt != nil && !st.LaterAt.IsZero() {
			laterAt = st.LaterAt.UTC().Truncate(time.Second)
		} else {
			laterAt = time.Now().UTC().Truncate(time.Second)
		}
	}

	var existingID string
	err = s.db.QueryRow(`SELECT id FROM rss_articles WHERE feed_id=? AND guid=?`, feed.ID, st.GUID).Scan(&existingID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !st.Starred && !st.Later && !st.Read && st.FeedKind != FeedKindVideoInbox {
			return nil
		}
		aid := uuid.NewString()
		sortAt := st.SortAt.UTC()
		if sortAt.IsZero() {
			sortAt = time.Now().UTC()
		}
		_, err = s.db.Exec(`
			INSERT INTO rss_articles (id, feed_id, guid, url, title, title_zh, author, published_at, sort_at, image, audio, media_kind, video_id, duration_s, summary, read, starred, later, later_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, aid, feed.ID, st.GUID, st.URL, st.Title, st.TitleZh, st.Author, nullTime(st.PublishedAt), sortAt, st.Image, st.Audio, st.MediaKind, st.VideoID, st.DurationS, st.Summary, st.Read, st.Starred, st.Later, laterAt, time.Now().UTC())
		if err != nil {
			return err
		}
		if st.Starred && (st.Content != "" || st.FullContent != "") {
			_ = s.SaveRSSStarredSnapshot(aid, st.Content, st.FullContent)
		}
		return nil
	case err != nil:
		return err
	default:
		_, err = s.db.Exec(`UPDATE rss_articles SET read=?, starred=?, later=?, later_at=?, sort_at=CASE WHEN ?=? THEN ? ELSE sort_at END, audio=CASE WHEN ?!='' THEN ? ELSE audio END, media_kind=CASE WHEN ?!='' THEN ? ELSE media_kind END, video_id=CASE WHEN ?!='' THEN ? ELSE video_id END, duration_s=CASE WHEN ?>0 THEN ? ELSE duration_s END, image=CASE WHEN ?!='' THEN ? ELSE image END WHERE id=?`,
			st.Read, st.Starred, st.Later, laterAt, st.FeedKind, FeedKindVideoInbox, st.SortAt.UTC(), st.Audio, st.Audio, st.MediaKind, st.MediaKind, st.VideoID, st.VideoID, st.DurationS, st.DurationS, st.Image, st.Image, existingID)
		if err != nil {
			return err
		}
		if st.Starred {
			if st.Content != "" || st.FullContent != "" {
				_ = s.SaveRSSStarredSnapshot(existingID, st.Content, st.FullContent)
			} else {
				s.syncStarredSnapshotFromCache(existingID)
			}
		} else {
			_, _ = s.db.Exec(`DELETE FROM rss_starred_snapshots WHERE article_id=?`, existingID)
		}
		return nil
	}
}

// collectedRSSArticleFilter returns an " AND id NOT IN (...)" clause protecting local articles that
// have a 收藏 item (their source is the natural-key UUID, so the match is computed here).
func (s *Store) collectedRSSArticleFilter() (string, []any) {
	sources := s.CollectedRSSSources()
	if len(sources) == 0 {
		return "", nil
	}
	rows, err := s.db.Query(`SELECT a.id, f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.starred=0`)
	if err != nil {
		return "", nil
	}
	defer rows.Close()
	var keep []any
	for rows.Next() {
		var id, kind, url, guid string
		if rows.Scan(&id, &kind, &url, &guid) == nil && sources[CollectRSSSource(kind, url, guid)] {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 || len(keep) > 30000 {
		return "", nil
	}
	return ` AND id NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",") + `)`, keep
}
