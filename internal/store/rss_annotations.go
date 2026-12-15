package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// RSSAnnotation is a highlight (optionally with a note) in an article of 阅读.
//
// The article is a weak reference by its natural key (feed kind + url + guid), with the title and
// link copied in: highlights outlive the article, its feed, and devices that never fetched it.
//
// Sync: module "rss", entity "annotation", entity ID = the annotation's UUID.
type RSSAnnotation struct {
	ID        string `json:"id"`
	FeedKind  string `json:"feed_kind"`
	FeedURL   string `json:"feed_url"`
	GUID      string `json:"guid"`
	FeedTitle string `json:"feed_title"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	// Version is the reading version the text was marked in: original, translation or rewrite.
	Version   string    `json:"version"`
	Exact     string    `json:"exact"`
	Prefix    string    `json:"prefix"`
	Suffix    string    `json:"suffix"`
	Color     string    `json:"color"`
	Style     string    `json:"style"`
	Note      string    `json:"note"`
	Pos       float64   `json:"pos"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RSSVersions are the reading versions of an article; the first is the default.
var RSSVersions = []string{"original", "translation", "rewrite"}

// ErrRSSInvalid marks user input errors of annotations and rules.
var ErrRSSInvalid = errors.New("阅读数据无效")

// RSSInputError is an input error with a message for the user.
type RSSInputError struct{ Msg string }

func (e RSSInputError) Error() string        { return e.Msg }
func (e RSSInputError) Is(target error) bool { return target == ErrRSSInvalid }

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

// rssAnnotatedKeep protects articles with highlights or a saved AI conversation from PruneRSS.
const rssAnnotatedKeep = ` AND NOT EXISTS (SELECT 1 FROM rss_annotations n JOIN rss_feeds nf ON nf.kind=n.feed_kind AND nf.url=n.feed_url
	WHERE nf.id=rss_articles.feed_id AND n.guid=rss_articles.guid)
	AND NOT EXISTS (SELECT 1 FROM reading_chats c WHERE c.subject='rss:' || rss_articles.id)`

func normalizeRSSAnnotation(a *RSSAnnotation) error {
	a.Version = pick(a.Version, RSSVersions)
	a.Color = pick(a.Color, BookColors)
	a.Style = pick(a.Style, BookStyles)
	a.Pos = roundPct(a.Pos)
	a.Exact = clipRunes(a.Exact, bookExactMax)
	a.Prefix = lastRunes(a.Prefix, bookContextMax)
	if r := []rune(a.Suffix); len(r) > bookContextMax {
		a.Suffix = string(r[:bookContextMax])
	}
	if len([]rune(a.Note)) > bookNoteMax {
		return RSSInputError{"批注过长"}
	}
	a.Note = strings.TrimRight(a.Note, " \n\t")
	a.Title = clipRunes(a.Title, 500)
	a.FeedTitle = clipRunes(a.FeedTitle, maxFeedTitle)
	a.CreatedAt = a.CreatedAt.UTC().Truncate(time.Second)
	a.UpdatedAt = a.UpdatedAt.UTC().Truncate(time.Second)
	if strings.TrimSpace(a.Exact) == "" {
		return RSSInputError{"划线缺少文字"}
	}
	if a.GUID == "" || a.FeedURL == "" {
		return RSSInputError{"划线缺少文章"}
	}
	return nil
}

const rssAnnCols = `id, feed_kind, feed_url, guid, feed_title, title, url, version, exact, prefix, suffix, color, style, note, pos, created_at, updated_at`

func scanRSSAnnotation(r rowScanner) (RSSAnnotation, error) {
	var a RSSAnnotation
	err := r.Scan(&a.ID, &a.FeedKind, &a.FeedURL, &a.GUID, &a.FeedTitle, &a.Title, &a.URL, &a.Version, &a.Exact, &a.Prefix,
		&a.Suffix, &a.Color, &a.Style, &a.Note, &a.Pos, &a.CreatedAt, &a.UpdatedAt)
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	return a, err
}

func (s *Store) writeRSSAnnotation(a RSSAnnotation) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO rss_annotations (`+rssAnnCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.FeedKind, a.FeedURL, a.GUID, a.FeedTitle, a.Title, a.URL, a.Version, a.Exact, a.Prefix, a.Suffix,
		a.Color, a.Style, a.Note, a.Pos, a.CreatedAt, a.UpdatedAt)
	return err
}

func (s *Store) queryRSSAnnotations(where string, args ...any) ([]RSSAnnotation, error) {
	rows, err := s.db.Query(`SELECT `+rssAnnCols+` FROM rss_annotations `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RSSAnnotation{}
	for rows.Next() {
		a, err := scanRSSAnnotation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetRSSAnnotation returns one highlight.
func (s *Store) GetRSSAnnotation(id string) (*RSSAnnotation, error) {
	a, err := scanRSSAnnotation(s.db.QueryRow(`SELECT `+rssAnnCols+` FROM rss_annotations WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// rssArticleKey returns an article with its feed's natural key.
func (s *Store) rssArticleKey(articleID string) (a RSSAnnotation, err error) {
	var titleZh string
	err = s.db.QueryRow(`SELECT f.kind, f.url, f.title, a.guid, a.title, a.title_zh, a.url FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).
		Scan(&a.FeedKind, &a.FeedURL, &a.FeedTitle, &a.GUID, &a.Title, &titleZh, &a.URL)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if titleZh != "" {
		a.Title = titleZh
	}
	return a, err
}

// ListRSSAnnotations returns an article's highlights (of every reading version) in reading order.
func (s *Store) ListRSSAnnotations(articleID string) ([]RSSAnnotation, error) {
	k, err := s.rssArticleKey(articleID)
	if err != nil {
		return nil, err
	}
	return s.queryRSSAnnotations(`WHERE feed_kind=? AND feed_url=? AND guid=? ORDER BY pos, created_at, id`, k.FeedKind, k.FeedURL, k.GUID)
}

// CreateRSSAnnotation adds a highlight to a local article.
func (s *Store) CreateRSSAnnotation(articleID string, a RSSAnnotation) (*RSSAnnotation, error) {
	k, err := s.rssArticleKey(articleID)
	if err != nil {
		return nil, err
	}
	a.FeedKind, a.FeedURL, a.GUID, a.FeedTitle, a.Title, a.URL = k.FeedKind, k.FeedURL, k.GUID, k.FeedTitle, k.Title, k.URL
	a.ID = uuid.NewString()
	a.CreatedAt = time.Now()
	a.UpdatedAt = a.CreatedAt
	if err := normalizeRSSAnnotation(&a); err != nil {
		return nil, err
	}
	if err := s.writeRSSAnnotation(a); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModRSS, "annotation", a.ID, false)
	return &a, nil
}

// UpdateRSSAnnotation changes a highlight's color, style or note.
func (s *Store) UpdateRSSAnnotation(id string, p BookAnnotationPatch) (*RSSAnnotation, error) {
	cur, err := s.GetRSSAnnotation(id)
	if err != nil {
		return nil, err
	}
	next := *cur
	if p.Color != nil {
		next.Color = *p.Color
	}
	if p.Style != nil {
		next.Style = *p.Style
	}
	if p.Note != nil {
		next.Note = *p.Note
	}
	if err := normalizeRSSAnnotation(&next); err != nil {
		return nil, err
	}
	if next == *cur {
		return cur, nil
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	if err := s.writeRSSAnnotation(next); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModRSS, "annotation", id, false)
	return &next, nil
}

// DeleteRSSAnnotation removes a highlight.
func (s *Store) DeleteRSSAnnotation(id string) error {
	if _, err := s.GetRSSAnnotation(id); err != nil {
		return err
	}
	if err := s.SyncDeleteRSSAnnotation(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModRSS, "annotation", id, true)
	return nil
}

// ---------------------------------------------------------------- sync (never emits to the outbox)

// RSSAnnotationSync is the portable payload: the annotation without its ID.
type RSSAnnotationSync struct {
	FeedKind  string    `json:"feed_kind"`
	FeedURL   string    `json:"feed_url"`
	GUID      string    `json:"guid"`
	FeedTitle string    `json:"feed_title"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Version   string    `json:"version"`
	Exact     string    `json:"exact"`
	Prefix    string    `json:"prefix"`
	Suffix    string    `json:"suffix"`
	Color     string    `json:"color"`
	Style     string    `json:"style"`
	Note      string    `json:"note"`
	Pos       float64   `json:"pos"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RSSAnnotationSyncFrom converts an annotation to its canonical payload.
func RSSAnnotationSyncFrom(a RSSAnnotation) RSSAnnotationSync {
	_ = normalizeRSSAnnotation(&a)
	return RSSAnnotationSync{
		FeedKind: a.FeedKind, FeedURL: a.FeedURL, GUID: a.GUID, FeedTitle: a.FeedTitle, Title: a.Title, URL: a.URL,
		Version: a.Version, Exact: a.Exact, Prefix: a.Prefix, Suffix: a.Suffix, Color: a.Color, Style: a.Style,
		Note: a.Note, Pos: a.Pos, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

// ListRSSAnnotationsForSync returns every highlight.
func (s *Store) ListRSSAnnotationsForSync() ([]RSSAnnotation, error) {
	return s.queryRSSAnnotations(`ORDER BY id`)
}

// SyncUpsertRSSAnnotation writes a highlight from sync / restore. Its article may not exist here.
func (s *Store) SyncUpsertRSSAnnotation(id string, p RSSAnnotationSync) error {
	a := RSSAnnotation{
		ID: id, FeedKind: p.FeedKind, FeedURL: p.FeedURL, GUID: p.GUID, FeedTitle: p.FeedTitle, Title: p.Title, URL: p.URL,
		Version: p.Version, Exact: p.Exact, Prefix: p.Prefix, Suffix: p.Suffix, Color: p.Color, Style: p.Style,
		Note: p.Note, Pos: p.Pos, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if err := normalizeRSSAnnotation(&a); err != nil {
		return err
	}
	return s.writeRSSAnnotation(a)
}

// SyncDeleteRSSAnnotation removes a highlight from sync.
func (s *Store) SyncDeleteRSSAnnotation(id string) error {
	_, err := s.db.Exec(`DELETE FROM rss_annotations WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- highlights of articles and books

// ReadingHighlight is a highlight of an article or a shelf book.
type ReadingHighlight struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // article | book
	// SourceID is the local article or book; "" when it is not on this device.
	SourceID string `json:"source_id"`
	Title    string `json:"title"`
	// Sub is the feed title, or the book's chapter.
	Sub       string    `json:"sub"`
	URL       string    `json:"url,omitempty"`
	Version   string    `json:"version,omitempty"`
	Locator   string    `json:"locator,omitempty"`
	Exact     string    `json:"exact"`
	Note      string    `json:"note"`
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"created_at"`
}

// HighlightFilter selects highlights; zero values match everything.
type HighlightFilter struct {
	Kind, Color, Query string
	Limit              int
}

// ListReadingHighlights returns the highlights of articles and books, newest first.
func (s *Store) ListReadingHighlights(f HighlightFilter) ([]ReadingHighlight, error) {
	out := []ReadingHighlight{}
	tail := ` ORDER BY n.created_at DESC, n.id`
	var limit []any
	if f.Limit > 0 {
		tail += ` LIMIT ?`
		limit = []any{f.Limit}
	}
	read := func(kind, query string, searched []string) error {
		where, args := "", []any{}
		if f.Color != "" {
			where += ` AND n.color=?`
			args = append(args, f.Color)
		}
		if q := strings.TrimSpace(f.Query); q != "" {
			var or []string
			for _, c := range searched {
				or = append(or, c+` LIKE ? ESCAPE '\'`)
				args = append(args, likeArg(q))
			}
			where += ` AND (` + strings.Join(or, " OR ") + `)`
		}
		rows, err := s.db.Query(query+where+tail, append(args, limit...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			h := ReadingHighlight{Kind: kind}
			if err := rows.Scan(&h.ID, &h.SourceID, &h.Title, &h.Sub, &h.URL, &h.Version, &h.Locator, &h.Exact, &h.Note, &h.Color, &h.CreatedAt); err != nil {
				return err
			}
			h.CreatedAt = h.CreatedAt.UTC()
			out = append(out, h)
		}
		return rows.Err()
	}
	if f.Kind != "book" {
		if err := read("article", `SELECT n.id, COALESCE((SELECT a.id FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE f.kind=n.feed_kind AND f.url=n.feed_url AND a.guid=n.guid), ''),
			n.title, n.feed_title, n.url, n.version, '', n.exact, n.note, n.color, n.created_at FROM rss_annotations n WHERE 1=1`,
			[]string{"n.exact", "n.note", "n.title"}); err != nil {
			return nil, err
		}
	}
	if f.Kind != "article" {
		if err := read("book", `SELECT n.id, b.id, b.title, n.chapter, '', '', n.locator, n.exact, n.note, n.color, n.created_at
			FROM book_annotations n JOIN books b ON b.id=n.book_id WHERE n.kind='highlight' AND n.exact<>''`,
			[]string{"n.exact", "n.note", "b.title"}); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// ReviewHighlights picks n highlights for a day. The choice depends only on the date and the
// highlights themselves, so synced devices show the same ones and no state has to be stored.
func (s *Store) ReviewHighlights(date string, n int) ([]ReadingHighlight, error) {
	all, err := s.ListReadingHighlights(HighlightFilter{})
	if err != nil {
		return nil, err
	}
	rank := func(id string) uint64 {
		sum := sha256.Sum256([]byte(date + "|" + id))
		return binary.BigEndian.Uint64(sum[:8])
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := rank(all[i].ID), rank(all[j].ID)
		return a < b || (a == b && all[i].ID < all[j].ID)
	})
	return all[:min(n, len(all))], nil
}
