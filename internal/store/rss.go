package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Feed kinds.
const (
	FeedKindRSS    = "rss"    // RSS / Atom document fetched by the panel
	FeedKindQiaomu = "qiaomu" // a source of the public Qiaomu reader API; URL is the source id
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
	SortAt      time.Time `json:"sort_at"`
	Image       string    `json:"image,omitempty"`
	Audio       string    `json:"audio,omitempty"`
	Summary     string    `json:"summary"`
	Content     string    `json:"content,omitempty"`
	FullContent string    `json:"full_content,omitempty"`
	FullError   string    `json:"full_error,omitempty"`
	Read        bool      `json:"read"`
	Starred     bool      `json:"starred"`
	CreatedAt   time.Time `json:"created_at"`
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
	Theme string `json:"theme"`
}

const rssSettingsKey = "rss"

// DefaultRSSSettings is used until the user saves settings.
func DefaultRSSSettings() RSSSettings {
	return RSSSettings{RefreshMinutes: 30, RetentionDays: 30, QiaomuOrigin: "https://rss.qiaomu.ai", FontSize: 16, Width: "normal", Theme: "default"}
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
CREATE TABLE IF NOT EXISTS rss_article_ai (
	article_id TEXT NOT NULL REFERENCES rss_articles(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	content TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	PRIMARY KEY(article_id, kind)
);
`)
	return err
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
	return r
}

// SaveRSSSettings stores the reader settings.
func (s *Store) SaveRSSSettings(r RSSSettings) (RSSSettings, error) {
	r = r.normalized()
	if !strings.HasPrefix(r.QiaomuOrigin, "https://") && !strings.HasPrefix(r.QiaomuOrigin, "http://") {
		return r, errors.New("乔木服务地址必须以 http:// 或 https:// 开头")
	}
	return r, s.saveEncryptedSetting(rssSettingsKey, r)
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
	if f.Kind != FeedKindRSS && f.Kind != FeedKindQiaomu {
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
	_, err = s.db.Exec(`UPDATE rss_feeds SET title=?, folder=?, full_text=? WHERE id=?`, f.Title, f.Folder, f.FullText, id)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// RenameRSSFolder moves every feed of folder from to folder to ("" removes the folder).
func (s *Store) RenameRSSFolder(from, to string) (int, error) {
	to, err := cleanFolder(to)
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`UPDATE rss_feeds SET folder=? WHERE folder=?`, to, strings.TrimSpace(from))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteRSSFeed removes a feed and its articles; it returns the number of articles removed.
func (s *Store) DeleteRSSFeed(id string) (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rss_articles WHERE feed_id=?`, id).Scan(&n); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`DELETE FROM rss_feeds WHERE id=?`, id)
	if err != nil {
		return 0, err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return 0, ErrNotFound
	}
	return n, nil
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

const articleCols = `a.id, a.feed_id, a.guid, a.url, a.title, a.title_zh, a.author, a.published_at, a.sort_at, a.image, a.audio, a.summary, a.read, a.starred, a.created_at, f.title, f.kind`

func scanArticle(r rowScanner, extra ...any) (RSSArticle, error) {
	var a RSSArticle
	var pub sql.NullTime
	dest := []any{&a.ID, &a.FeedID, &a.GUID, &a.URL, &a.Title, &a.TitleZh, &a.Author, &pub, &a.SortAt, &a.Image, &a.Audio, &a.Summary, &a.Read, &a.Starred, &a.CreatedAt, &a.FeedTitle, &a.FeedKind}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return a, err
	}
	if pub.Valid {
		v := pub.Time
		a.PublishedAt = &v
	}
	return a, nil
}

// UpsertRSSArticles stores the entries of a feed. Existing entries keep their read / starred
// state and extracted full text; new entries are returned.
func (s *Store) UpsertRSSArticles(feedID string, list []RSSArticle) ([]RSSArticle, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var added []RSSArticle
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
		err := tx.QueryRow(`SELECT id FROM rss_articles WHERE feed_id=? AND guid=?`, feedID, a.GUID).Scan(&existing)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			a.ID = uuid.NewString()
			a.FeedID = feedID
			a.CreatedAt = now
			_, err = tx.Exec(`INSERT INTO rss_articles (id, feed_id, guid, url, title, title_zh, author, published_at, sort_at, image, audio, summary, content, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				a.ID, feedID, a.GUID, a.URL, a.Title, a.TitleZh, a.Author, nullTime(a.PublishedAt), a.SortAt, a.Image, a.Audio, a.Summary, a.Content, now)
			if err != nil {
				return nil, err
			}
			added = append(added, a)
		case err != nil:
			return nil, err
		default:
			// Keep sort_at stable so updated entries do not jump to the top of the list.
			_, err = tx.Exec(`UPDATE rss_articles SET url=?, title=?, title_zh=?, author=?, published_at=?, image=?, audio=?, summary=?,
				content=CASE WHEN ?<>'' THEN ? ELSE content END WHERE id=?`,
				a.URL, a.Title, a.TitleZh, a.Author, nullTime(a.PublishedAt), a.Image, a.Audio, a.Summary, a.Content, a.Content, existing)
			if err != nil {
				return nil, err
			}
		}
	}
	return added, tx.Commit()
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

// ListRSSArticles returns articles (without content) matching f, newest first.
func (s *Store) ListRSSArticles(f RSSFilter) ([]RSSArticle, error) {
	var where []string
	var args []any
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
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, `(a.title LIKE ? ESCAPE '\' OR a.title_zh LIKE ? ESCAPE '\' OR a.summary LIKE ? ESCAPE '\' OR a.author LIKE ? ESCAPE '\')`)
		l := likeArg(q)
		args = append(args, l, l, l, l)
	}
	if !f.BeforeAt.IsZero() {
		where = append(where, `(a.sort_at < ? OR (a.sort_at = ? AND a.id < ?))`)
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
	query += fmt.Sprintf(` ORDER BY a.sort_at DESC, a.id DESC LIMIT %d`, limit)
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

// GetRSSArticle returns one article with its content.
func (s *Store) GetRSSArticle(id string) (*RSSArticle, error) {
	var content, full, fullErr string
	a, err := scanArticle(s.db.QueryRow(`SELECT `+articleCols+`, a.content, a.full_content, a.full_error FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, id), &content, &full, &fullErr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Content, a.FullContent, a.FullError = content, full, fullErr
	return &a, nil
}

// SetRSSArticleState changes the read and / or starred flags.
func (s *Store) SetRSSArticleState(id string, read, starred *bool) error {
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
	return nil
}

// MarkRSSRead marks every unread article matching f (feed / folder / starred / before) as read.
func (s *Store) MarkRSSRead(f RSSFilter) (int, error) {
	where := []string{`read=0`}
	var args []any
	if f.FeedID != "" {
		where = append(where, `feed_id=?`)
		args = append(args, f.FeedID)
	}
	if f.Folder == FolderNone {
		where = append(where, `feed_id IN (SELECT id FROM rss_feeds WHERE folder='')`)
	} else if f.Folder != "" {
		where = append(where, `feed_id IN (SELECT id FROM rss_feeds WHERE folder=?)`)
		args = append(args, f.Folder)
	}
	if f.Starred {
		where = append(where, `starred=1`)
	}
	if !f.BeforeAt.IsZero() {
		where = append(where, `sort_at <= ?`)
		args = append(args, f.BeforeAt.UTC())
	}
	res, err := s.db.Exec(`UPDATE rss_articles SET read=1 WHERE `+strings.Join(where, ` AND `), args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// SetRSSFullContent stores the extracted article (or why extraction failed).
func (s *Store) SetRSSFullContent(id, html string, extractErr error) error {
	msg := ""
	if extractErr != nil {
		msg = clipRunes(extractErr.Error(), 300)
	}
	if len(html) > maxArticleHTML {
		html = html[:maxArticleHTML]
	}
	_, err := s.db.Exec(`UPDATE rss_articles SET full_content=?, full_error=? WHERE id=?`, html, msg, id)
	return err
}

// RSSCounts are the totals shown on the workbench.
type RSSCounts struct {
	Feeds   int
	Failed  int
	Unread  int
	Starred int
}

// RSSCounts returns the reader totals.
func (s *Store) RSSCounts() (RSSCounts, error) {
	var c RSSCounts
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM rss_feeds),
		(SELECT COUNT(*) FROM rss_feeds WHERE last_error<>''),
		(SELECT COUNT(*) FROM rss_articles WHERE read=0),
		(SELECT COUNT(*) FROM rss_articles WHERE starred=1)`).Scan(&c.Feeds, &c.Failed, &c.Unread, &c.Starred)
	return c, err
}

// PruneRSS deletes read, unstarred articles older than retention, and keeps at most
// MaxArticlesFeed unstarred articles per feed. Unread articles are only removed by the per-feed cap.
func (s *Store) PruneRSS(retention time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-retention)
	res, err := s.db.Exec(`DELETE FROM rss_articles WHERE read=1 AND starred=0 AND sort_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n1, _ := res.RowsAffected()
	res, err = s.db.Exec(`DELETE FROM rss_articles WHERE starred=0 AND id IN (
		SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY feed_id ORDER BY sort_at DESC, id DESC) AS rn FROM rss_articles) WHERE rn > ?)`, MaxArticlesFeed)
	if err != nil {
		return int(n1), err
	}
	n2, _ := res.RowsAffected()
	return int(n1 + n2), nil
}

// ---------------------------------------------------------------- AI results

// RSSAIResult is a cached AI output for an article (e.g. a full translation).
type RSSAIResult struct {
	Kind      string    `json:"kind"`
	Content   string    `json:"content"`
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"created_at"`
}

// GetRSSAI returns a cached AI result, or ErrNotFound.
func (s *Store) GetRSSAI(articleID, kind string) (*RSSAIResult, error) {
	r := RSSAIResult{Kind: kind}
	err := s.db.QueryRow(`SELECT content, model, created_at FROM rss_article_ai WHERE article_id=? AND kind=?`, articleID, kind).Scan(&r.Content, &r.Model, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// SaveRSSAI caches an AI result.
func (s *Store) SaveRSSAI(articleID, kind, content, model string) error {
	_, err := s.db.Exec(`INSERT INTO rss_article_ai (article_id, kind, content, model, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(article_id, kind) DO UPDATE SET content=excluded.content, model=excluded.model, created_at=excluded.created_at`,
		articleID, kind, content, model, time.Now().UTC())
	return err
}

// DeleteRSSAI removes a cached AI result.
func (s *Store) DeleteRSSAI(articleID, kind string) error {
	_, err := s.db.Exec(`DELETE FROM rss_article_ai WHERE article_id=? AND kind=?`, articleID, kind)
	return err
}
