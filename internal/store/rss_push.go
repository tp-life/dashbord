package store

// Push feeds (推送源): external programs (an AI daily digest job, a crawler, a script…) write
// articles into the reader through /api/inbound with a scoped API token instead of the panel
// fetching a URL. Pushed bodies cannot be re-fetched from anywhere, so unlike ordinary article
// bodies (regenerable cache in cache.db) they are kept in dashbord.db (rss_push_bodies) and synced
// as full "push_item" entities of the rss module.

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// FeedKindPush is a feed whose articles are written by external programs.
	FeedKindPush = "push"
	// PushFeedURLPrefix prefixes the slug to form the feed's natural key (kind, url).
	PushFeedURLPrefix = "push://"
	// MaxPushContentBytes caps one pushed body (the sync layer rejects entities over 2 MiB).
	MaxPushContentBytes = 1 << 20
	// MaxPushBatch caps the items of one inbound request.
	MaxPushBatch = 50
)

var pushSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// ValidPushSlug reports whether s can identify a push feed (lowercase letters, digits, - and _).
func ValidPushSlug(s string) bool { return pushSlugRe.MatchString(s) }

// PushFeedURL returns the natural-key URL of the push feed with this slug.
func PushFeedURL(slug string) string { return PushFeedURLPrefix + slug }

// PushFeedSlug returns the slug of a push feed URL ("" when it is not one).
func PushFeedSlug(url string) string {
	if !strings.HasPrefix(url, PushFeedURLPrefix) {
		return ""
	}
	return strings.TrimPrefix(url, PushFeedURLPrefix)
}

// PushItem is one article written by an external program. Content is sanitized HTML.
type PushItem struct {
	GUID        string     `json:"guid"`
	URL         string     `json:"url,omitempty"`
	Title       string     `json:"title"`
	Author      string     `json:"author,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Image       string     `json:"image,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	Content     string     `json:"content"`
}

// PushResult reports what happened to one pushed item.
type PushResult struct {
	ID      string `json:"id"`
	GUID    string `json:"external_id"`
	Created bool   `json:"created"`
	Changed bool   `json:"changed"`
}

// PushItemSync is the portable form of a pushed article (metadata + body; flags travel in
// article_state like every other article).
type PushItemSync struct {
	FeedURL     string     `json:"feed_url"`
	GUID        string     `json:"guid"`
	URL         string     `json:"url,omitempty"`
	Title       string     `json:"title"`
	Author      string     `json:"author,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	SortAt      time.Time  `json:"sort_at"`
	Image       string     `json:"image,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	Content     string     `json:"content"`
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

// CreatePushFeed adds a push feed identified by slug.
func (s *Store) CreatePushFeed(slug, title, folder string) (*RSSFeed, error) {
	slug = strings.TrimSpace(slug)
	if !ValidPushSlug(slug) {
		return nil, errors.New("标识只能包含小写字母、数字、- 和 _，且不超过 48 个字符")
	}
	if strings.TrimSpace(title) == "" {
		title = slug
	}
	return s.CreateRSSFeed(RSSFeed{Kind: FeedKindPush, URL: PushFeedURL(slug), Title: title, Folder: folder, FullText: FullTextNever})
}

func normalizePushItem(it PushItem, now time.Time) (PushItem, time.Time, error) {
	it.GUID = strings.TrimSpace(it.GUID)
	if it.GUID == "" {
		return it, now, errors.New("external_id 不能为空")
	}
	if len(it.GUID) > 200 {
		return it, now, errors.New("external_id 不能超过 200 个字符")
	}
	it.Title = clipRunes(it.Title, maxArticleRunes)
	if it.Title == "" {
		return it, now, errors.New("title 不能为空")
	}
	it.Author = clipRunes(it.Author, 200)
	it.Summary = clipRunes(it.Summary, maxArticleRunes)
	it.URL = strings.TrimSpace(it.URL)
	it.Image = strings.TrimSpace(it.Image)
	if len(it.Content) > MaxPushContentBytes {
		return it, now, fmt.Errorf("正文超过 %d KB 上限", MaxPushContentBytes>>10)
	}
	sortAt := now
	if it.PublishedAt != nil {
		p := it.PublishedAt.UTC().Truncate(time.Second)
		it.PublishedAt = &p
		if p.Before(now) {
			sortAt = p
		}
	}
	return it, sortAt, nil
}

// UpsertPushItems stores items in push feed feedID. Re-pushing the same external id updates the
// article in place (keeping its read / starred / later state). Local user write: records sync changes.
func (s *Store) UpsertPushItems(feedID string, items []PushItem) ([]PushResult, error) {
	feed, err := s.GetRSSFeed(feedID)
	if err != nil {
		return nil, err
	}
	if feed.Kind != FeedKindPush {
		return nil, errors.New("不是推送源")
	}
	if len(items) == 0 {
		return nil, errors.New("items 不能为空")
	}
	if len(items) > MaxPushBatch {
		return nil, fmt.Errorf("一次最多推送 %d 条", MaxPushBatch)
	}
	now := time.Now().UTC().Truncate(time.Second)
	norm := make([]PushItem, len(items))
	sorts := make([]time.Time, len(items))
	for i, it := range items {
		n, sortAt, err := normalizePushItem(it, now)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条：%w", i+1, err)
		}
		norm[i], sorts[i] = n, sortAt
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := make([]PushResult, 0, len(norm))
	for i, it := range norm {
		res, err := upsertPushItemTx(tx, feed.ID, it, sorts[i], now, false)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, r := range out {
		if r.Created || r.Changed {
			s.RecordSyncChange(SyncModRSS, "push_item", RSSArticleSyncID(FeedKindPush, feed.URL, r.GUID), false)
		}
	}
	return out, nil
}

// upsertPushItemTx writes one item. keepSortAt=false keeps an existing article's sort_at (local
// re-push must not move it); sync applies pass true to converge on the remote sort time.
func upsertPushItemTx(tx *sql.Tx, feedID string, it PushItem, sortAt, now time.Time, syncSortAt bool) (PushResult, error) {
	res := PushResult{GUID: it.GUID}
	var id, oldURL, oldTitle, oldAuthor, oldImage, oldSummary string
	var oldPub sql.NullTime
	err := tx.QueryRow(`SELECT id, url, title, author, image, summary, published_at FROM rss_articles WHERE feed_id=? AND guid=?`, feedID, it.GUID).
		Scan(&id, &oldURL, &oldTitle, &oldAuthor, &oldImage, &oldSummary, &oldPub)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id = uuid.NewString()
		if _, err := tx.Exec(`INSERT INTO rss_articles (id, feed_id, guid, url, title, author, published_at, sort_at, image, summary, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, feedID, it.GUID, it.URL, it.Title, it.Author, nullTime(it.PublishedAt), sortAt, it.Image, it.Summary, now); err != nil {
			return res, err
		}
		res.Created = true
	case err != nil:
		return res, err
	default:
		var oldBody string
		_ = tx.QueryRow(`SELECT content FROM rss_push_bodies WHERE article_id=?`, id).Scan(&oldBody)
		samePub := (!oldPub.Valid && it.PublishedAt == nil) || (oldPub.Valid && it.PublishedAt != nil && oldPub.Time.UTC().Equal(*it.PublishedAt))
		res.Changed = oldURL != it.URL || oldTitle != it.Title || oldAuthor != it.Author || oldImage != it.Image || oldSummary != it.Summary || !samePub || oldBody != it.Content
		if syncSortAt {
			_, err = tx.Exec(`UPDATE rss_articles SET url=?, title=?, author=?, published_at=?, image=?, summary=?, sort_at=? WHERE id=?`,
				it.URL, it.Title, it.Author, nullTime(it.PublishedAt), it.Image, it.Summary, sortAt, id)
		} else {
			_, err = tx.Exec(`UPDATE rss_articles SET url=?, title=?, author=?, published_at=?, image=?, summary=? WHERE id=?`,
				it.URL, it.Title, it.Author, nullTime(it.PublishedAt), it.Image, it.Summary, id)
		}
		if err != nil {
			return res, err
		}
	}
	res.ID = id
	if _, err := tx.Exec(`INSERT INTO rss_push_bodies (article_id, content, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(article_id) DO UPDATE SET content=excluded.content, updated_at=excluded.updated_at`, id, it.Content, now); err != nil {
		return res, err
	}
	return res, nil
}

// pushBody returns the stored body of a pushed article.
func (s *Store) pushBody(articleID string) (string, bool) {
	var c string
	if err := s.db.QueryRow(`SELECT content FROM rss_push_bodies WHERE article_id=?`, articleID).Scan(&c); err != nil {
		return "", false
	}
	return c, true
}

// ListPushItemsForSync exports every pushed article with its body, ordered by natural key.
func (s *Store) ListPushItemsForSync() ([]PushItemSync, error) {
	rows, err := s.db.Query(`
		SELECT f.url, a.guid, a.url, a.title, a.author, a.published_at, a.sort_at, a.image, a.summary, COALESCE(b.content, '')
		FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id LEFT JOIN rss_push_bodies b ON b.article_id=a.id
		WHERE f.kind=? AND a.title<>''
		ORDER BY f.url, a.guid`, FeedKindPush)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushItemSync
	for rows.Next() {
		var p PushItemSync
		var pub sql.NullTime
		if err := rows.Scan(&p.FeedURL, &p.GUID, &p.URL, &p.Title, &p.Author, &pub, &p.SortAt, &p.Image, &p.Summary, &p.Content); err != nil {
			return nil, err
		}
		if pub.Valid {
			t := pub.Time.UTC().Truncate(time.Second)
			p.PublishedAt = &t
		}
		p.SortAt = p.SortAt.UTC().Truncate(time.Second)
		out = append(out, p)
	}
	return out, rows.Err()
}

// FindPushItemForSync returns the portable form of one pushed article, or ErrNotFound.
func (s *Store) FindPushItemForSync(feedURL, guid string) (*PushItemSync, error) {
	var p PushItemSync
	var pub sql.NullTime
	err := s.db.QueryRow(`
		SELECT f.url, a.guid, a.url, a.title, a.author, a.published_at, a.sort_at, a.image, a.summary, COALESCE(b.content, '')
		FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id LEFT JOIN rss_push_bodies b ON b.article_id=a.id
		WHERE f.kind=? AND f.url=? AND a.guid=? AND a.title<>''`, FeedKindPush, feedURL, guid).
		Scan(&p.FeedURL, &p.GUID, &p.URL, &p.Title, &p.Author, &pub, &p.SortAt, &p.Image, &p.Summary, &p.Content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if pub.Valid {
		t := pub.Time.UTC().Truncate(time.Second)
		p.PublishedAt = &t
	}
	p.SortAt = p.SortAt.UTC().Truncate(time.Second)
	return &p, nil
}

// SyncUpsertPushItem applies a remote pushed article without emitting to the outbox. A missing
// push feed is created as a stub (its feed record fills in title and folder).
func (s *Store) SyncUpsertPushItem(p PushItemSync) error {
	slug := PushFeedSlug(p.FeedURL)
	if slug == "" {
		return fmt.Errorf("无效的推送源地址 %q", p.FeedURL)
	}
	feed, err := s.FindRSSFeed(FeedKindPush, p.FeedURL)
	if errors.Is(err, ErrNotFound) {
		feed, err = s.SyncUpsertRSSFeed(RSSFeed{Kind: FeedKindPush, URL: p.FeedURL, Title: slug, FullText: FullTextNever})
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	sortAt := p.SortAt.UTC()
	if sortAt.IsZero() {
		sortAt = now
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := upsertPushItemTx(tx, feed.ID, PushItem{
		GUID: p.GUID, URL: p.URL, Title: p.Title, Author: p.Author, PublishedAt: p.PublishedAt,
		Image: p.Image, Summary: p.Summary, Content: p.Content,
	}, sortAt, now, true); err != nil {
		return err
	}
	return tx.Commit()
}

// SyncDeletePushItem removes a pushed article without emitting to the outbox.
func (s *Store) SyncDeletePushItem(feedURL, guid string) error {
	feed, err := s.FindRSSFeed(FeedKindPush, feedURL)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var id string
	if err := s.db.QueryRow(`SELECT id FROM rss_articles WHERE feed_id=? AND guid=?`, feed.ID, guid).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM rss_articles WHERE id=?`, id); err != nil {
		return err
	}
	s.deleteRSSCacheArticles([]string{id})
	return nil
}

// DeletePushItem removes a pushed article (local user action; records a sync tombstone).
func (s *Store) DeletePushItem(articleID string) error {
	var kind, url, guid string
	err := s.db.QueryRow(`SELECT f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&kind, &url, &guid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if kind != FeedKindPush {
		return errors.New("只能删除推送源的文章")
	}
	if _, err := s.db.Exec(`DELETE FROM rss_articles WHERE id=?`, articleID); err != nil {
		return err
	}
	s.deleteRSSCacheArticles([]string{articleID})
	id := RSSArticleSyncID(kind, url, guid)
	s.RecordSyncChange(SyncModRSS, "push_item", id, true)
	s.RecordSyncChange(SyncModRSS, "article_state", id, true)
	return nil
}

// FindPushItemBySyncID resolves a push_item natural sync ID (tombstones carry no payload) by
// scanning keys only, then loads that one article.
func (s *Store) FindPushItemBySyncID(entityID string) (*PushItemSync, error) {
	rows, err := s.db.Query(`SELECT f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE f.kind=?`, FeedKindPush)
	if err != nil {
		return nil, err
	}
	var feedURL, guid string
	found := false
	for rows.Next() {
		var u, g string
		if rows.Scan(&u, &g) == nil && RSSArticleSyncID(FeedKindPush, u, g) == entityID {
			feedURL, guid, found = u, g, true
			break
		}
	}
	_ = rows.Close()
	if !found {
		return nil, ErrNotFound
	}
	return s.FindPushItemForSync(feedURL, guid)
}
