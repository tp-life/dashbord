package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	modcollect "github.com/tp-life/dashbord/modules/collect"
)

// Shared helpers retained for internal/store/books.go until books is extracted.
var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

// All Collect domain types and constants are aliased directly from standalone modules/collect
// so flagship callers, broker adapters, and sync tests share one canonical definition.
const (
	CollectKindLink  = modcollect.CollectKindLink
	CollectKindText  = modcollect.CollectKindText
	CollectKindVideo = modcollect.CollectKindVideo
	CollectKindAudio = modcollect.CollectKindAudio
	CollectKindFile  = modcollect.CollectKindFile

	CollectLinkDerived = modcollect.CollectLinkDerived
	CollectLinkEmbed   = modcollect.CollectLinkEmbed

	CollectNoteMaxRunes     = modcollect.CollectNoteMaxRunes
	CollectSnapshotMaxBytes = modcollect.CollectSnapshotMaxBytes
	CollectLocalKey         = modcollect.CollectLocalKey
	collectRSSMigratedKey   = "collect_rss_migrated"

	CollectLinkOK      = modcollect.CollectLinkOK
	CollectLinkDead    = modcollect.CollectLinkDead
	CollectLinkUnknown = modcollect.CollectLinkUnknown
)

var (
	ErrCollectInvalid  = modcollect.ErrCollectInvalid
	ErrCollectTagTaken = modcollect.ErrCollectTagTaken
	HighlightColors    = modcollect.HighlightColors
	CollectBlobURLRe   = modcollect.CollectBlobURLRe
)

type (
	CollectItem          = modcollect.CollectItem
	CollectTag           = modcollect.CollectTag
	CollectBlob          = modcollect.CollectBlob
	CollectNoteLink      = modcollect.CollectNoteLink
	CollectLocalSettings = modcollect.CollectLocalSettings
	CollectFilter        = modcollect.CollectFilter
	CollectItemInput     = modcollect.CollectItemInput
	CollectItemPatch     = modcollect.CollectItemPatch
	CollectTagPatch      = modcollect.CollectTagPatch
	CollectCounts        = modcollect.CollectCounts
	CollectItemSync      = modcollect.CollectItemSync
	CollectTagSync       = modcollect.CollectTagSync
	CollectAIResult      = modcollect.CollectAIResult
	CollectLinkTarget    = modcollect.CollectLinkTarget
	CollectLinkSummary   = modcollect.CollectLinkSummary
	CollectImportItem    = modcollect.CollectImportItem
	CollectImportResult  = modcollect.CollectImportResult
	CollectBatch         = modcollect.CollectBatch
)

func DefaultCollectLocalSettings() CollectLocalSettings { return modcollect.DefaultCollectLocalSettings() }
func NormalizeTagName(name string) string               { return modcollect.NormalizeTagName(name) }
func CollectTagID(name string) string                   { return modcollect.CollectTagID(name) }
func CollectSourceItemID(source string) string          { return modcollect.CollectSourceItemID(source) }
func CollectRSSSource(feedKind, feedURL, guid string) string {
	return modcollect.CollectRSSSource(feedKind, feedURL, guid)
}
func NormalizeCollectURL(raw string) string     { return modcollect.NormalizeCollectURL(raw) }
func CollectIDsInMarkdown(s string) []string    { return modcollect.CollectIDsInMarkdown(s) }
func ParseCollectQuery(q string, f *CollectFilter) { modcollect.ParseCollectQuery(q, f) }

func mapCollectErr(err error) error {
	if errors.Is(err, modcollect.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateCollect preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateCollect() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS collect_items (
	id           TEXT PRIMARY KEY,
	kind         TEXT NOT NULL,
	title        TEXT NOT NULL DEFAULT '',
	url          TEXT NOT NULL DEFAULT '',
	url_norm     TEXT NOT NULL DEFAULT '',
	content      TEXT NOT NULL DEFAULT '',
	note         TEXT NOT NULL DEFAULT '',
	source       TEXT NOT NULL DEFAULT '',
	source_label TEXT NOT NULL DEFAULT '',
	meta         TEXT NOT NULL DEFAULT '{}',
	file_sha256  TEXT NOT NULL DEFAULT '',
	pinned       INTEGER NOT NULL DEFAULT 0,
	archived     INTEGER NOT NULL DEFAULT 0,
	created_at   DATETIME NOT NULL,
	updated_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_items_kind ON collect_items(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_collect_items_url ON collect_items(url_norm);
CREATE INDEX IF NOT EXISTS idx_collect_items_source ON collect_items(source);
CREATE INDEX IF NOT EXISTS idx_collect_items_sha ON collect_items(file_sha256);

CREATE TABLE IF NOT EXISTS collect_tags (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	color      TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_item_tags (
	item_id TEXT NOT NULL,
	tag_id  TEXT NOT NULL,
	PRIMARY KEY (item_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_collect_item_tags_tag ON collect_item_tags(tag_id);

CREATE TABLE IF NOT EXISTS collect_snapshots (
	item_id    TEXT PRIMARY KEY,
	content_gz BLOB NOT NULL DEFAULT x'',
	size       INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);
-- Machine-local cache of the blob URLs inside each snapshot (regenerable; never synced).
CREATE TABLE IF NOT EXISTS collect_snapshot_refs (
	item_id    TEXT PRIMARY KEY,
	updated_at DATETIME NOT NULL,
	shas       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS collect_blobs (
	sha256     TEXT PRIMARY KEY,
	name       TEXT NOT NULL DEFAULT '',
	mime       TEXT NOT NULL DEFAULT '',
	size       INTEGER NOT NULL,
	local      INTEGER NOT NULL DEFAULT 0,
	remote     INTEGER NOT NULL DEFAULT 0,
	orphan_at  DATETIME,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_note_links (
	item_id    TEXT NOT NULL,
	note_id    TEXT NOT NULL,
	kind       TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (item_id, note_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_collect_note_links_note ON collect_note_links(note_id);

CREATE VIRTUAL TABLE IF NOT EXISTS collect_fts USING fts5(
	item_id UNINDEXED, title, content, note, url, source_label, tags,
	tokenize='trigram'
);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("collect_items", "deleted_at", "DATETIME"); err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_collect_items_deleted ON collect_items(deleted_at)`); err != nil {
		return err
	}
	return s.migrateCollectIndexes()
}

func (s *Store) migrateCollectIndexes() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS collect_snapshot_text (
	id      INTEGER PRIMARY KEY,
	item_id TEXT NOT NULL UNIQUE,
	gz_hash TEXT NOT NULL,
	body    TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS collect_snapshot_fts USING fts5(
	body, content='collect_snapshot_text', content_rowid='id', tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ai AFTER INSERT ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ad AFTER DELETE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_au AFTER UPDATE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE TABLE IF NOT EXISTS collect_link_checks (
	item_id    TEXT PRIMARY KEY,
	url_norm   TEXT NOT NULL,
	status     TEXT NOT NULL,
	code       INTEGER NOT NULL DEFAULT 0,
	checked_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_link_checks_status ON collect_link_checks(status);
`)
	return err
}

// CollectStore returns a standalone *modcollect.Store bound to the flagship Workbench store,
// with cross-module notes_pages read hooks attached.
func (s *Store) CollectStore() *modcollect.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("CollectStore: " + err.Error())
	}
	cs := modcollect.NewStore(wb)
	cs.NoteTitleLookup = func(ids []string) map[string]string {
		out := map[string]string{}
		if len(ids) == 0 {
			return out
		}
		ph := strings.Repeat("?,", len(ids))
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT id, title FROM notes_pages WHERE deleted_at IS NULL AND id IN (`+ph[:len(ph)-1]+`)`, args...)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var id, title string
			if rows.Scan(&id, &title) == nil {
				out[id] = title
			}
		}
		return out
	}
	cs.NoteBlobRefs = func() []string {
		var out []string
		rows, err := s.db.Query(`SELECT content FROM notes_pages WHERE content LIKE '%/api/collect/blobs/%'`)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil {
				for _, m := range CollectBlobURLRe.FindAllStringSubmatch(c, -1) {
					out = append(out, m[1])
				}
			}
		}
		return out
	}
	cs.NoteEmbedDocs = func() []modcollect.NoteEmbedDoc {
		var out []modcollect.NoteEmbedDoc
		rows, err := s.db.Query(`SELECT id, content FROM notes_pages WHERE deleted_at IS NULL AND lock_iter=0 AND content LIKE '%data-collect=%'`)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var d modcollect.NoteEmbedDoc
			if rows.Scan(&d.ID, &d.Content) == nil {
				out = append(out, d)
			}
		}
		return out
	}
	return cs
}

// ---------- Thin compatibility forwarders to modules/collect ----------

func (s *Store) GetCollectLocalSettings() CollectLocalSettings {
	return s.CollectStore().GetCollectLocalSettings()
}
func (s *Store) SaveCollectLocalSettings(c CollectLocalSettings) (CollectLocalSettings, error) {
	return s.CollectStore().SaveCollectLocalSettings(c)
}
func (s *Store) GetCollectItem(id string) (*CollectItem, error) {
	it, err := s.CollectStore().GetCollectItem(id)
	return it, mapCollectErr(err)
}
func (s *Store) ListCollectItems(f CollectFilter) ([]CollectItem, string, error) {
	return s.CollectStore().ListCollectItems(f)
}
func (s *Store) CreateCollectItem(in CollectItemInput) (*CollectItem, bool, error) {
	it, existed, err := s.CollectStore().CreateCollectItem(in)
	return it, existed, mapCollectErr(err)
}
func (s *Store) UpdateCollectItem(id string, p CollectItemPatch) (*CollectItem, error) {
	it, err := s.CollectStore().UpdateCollectItem(id, p)
	return it, mapCollectErr(err)
}
func (s *Store) DeleteCollectItem(id string) error {
	return mapCollectErr(s.CollectStore().DeleteCollectItem(id))
}
func (s *Store) RestoreCollectItem(id string) error {
	return mapCollectErr(s.CollectStore().RestoreCollectItem(id))
}
func (s *Store) PurgeCollectItem(id string) error {
	return mapCollectErr(s.CollectStore().PurgeCollectItem(id))
}
func (s *Store) ListCollectTrash(q, cursor string, limit int) ([]CollectItem, string, error) {
	return s.CollectStore().ListCollectTrash(q, cursor, limit)
}
func (s *Store) PurgeCollectTrash(before time.Time) (int, error) {
	return s.CollectStore().PurgeCollectTrash(before)
}
func (s *Store) BatchCollect(b CollectBatch) (int, error) {
	return s.CollectStore().BatchCollect(b)
}
func (s *Store) CountCollect() (CollectCounts, error) {
	return s.CollectStore().CountCollect()
}
func (s *Store) FindCollectByURL(rawURL string) ([]CollectItem, error) {
	return s.CollectStore().FindCollectByURL(rawURL)
}
func (s *Store) LookupCollectSources(sources []string) (map[string]string, error) {
	return s.CollectStore().LookupCollectSources(sources)
}
func (s *Store) CollectReviewIDs(before time.Time) ([]string, error) {
	return s.CollectStore().CollectReviewIDs(before)
}
func (s *Store) ListCollectTags() ([]CollectTag, error) {
	return s.CollectStore().ListCollectTags()
}
func (s *Store) GetCollectTag(id string) (*CollectTag, error) {
	t, err := s.CollectStore().GetCollectTag(id)
	return t, mapCollectErr(err)
}
func (s *Store) CreateCollectTag(name, color string) (*CollectTag, error) {
	t, err := s.CollectStore().CreateCollectTag(name, color)
	return t, mapCollectErr(err)
}
func (s *Store) UpdateCollectTag(id string, p CollectTagPatch) (*CollectTag, error) {
	t, err := s.CollectStore().UpdateCollectTag(id, p)
	return t, mapCollectErr(err)
}
func (s *Store) MergeCollectTag(from, into string) (*CollectTag, error) {
	t, err := s.CollectStore().MergeCollectTag(from, into)
	return t, mapCollectErr(err)
}
func (s *Store) DeleteCollectTag(id string) error {
	return mapCollectErr(s.CollectStore().DeleteCollectTag(id))
}
func (s *Store) ReorderCollectTags(ids []string) error {
	return s.CollectStore().ReorderCollectTags(ids)
}
func (s *Store) SaveCollectSnapshot(itemID, html string) error {
	return mapCollectErr(s.CollectStore().SaveCollectSnapshot(itemID, html))
}
func (s *Store) GetCollectSnapshot(itemID string) (string, error) {
	body, err := s.CollectStore().GetCollectSnapshot(itemID)
	return body, mapCollectErr(err)
}
func (s *Store) RegisterCollectBlob(b CollectBlob) error {
	return s.CollectStore().RegisterCollectBlob(b)
}
func (s *Store) GetCollectBlob(sha string) (*CollectBlob, error) {
	b, err := s.CollectStore().GetCollectBlob(sha)
	return b, mapCollectErr(err)
}
func (s *Store) ListCollectBlobs() ([]CollectBlob, error) {
	return s.CollectStore().ListCollectBlobs()
}
func (s *Store) SetCollectBlobState(sha string, local, remote *bool) error {
	return s.CollectStore().SetCollectBlobState(sha, local, remote)
}
func (s *Store) ReferencedCollectBlobs() map[string]bool {
	return s.CollectStore().ReferencedCollectBlobs()
}
func (s *Store) CollectBlobReferenced(sha string) bool {
	return s.CollectStore().ReferencedCollectBlobs()[sha]
}
func (s *Store) ListCollectNoteLinks(itemID string) ([]CollectNoteLink, error) {
	return s.CollectStore().ListCollectNoteLinks(itemID)
}
func (s *Store) AddCollectDerivedNote(itemID, noteID string) error {
	return s.CollectStore().AddCollectDerivedNote(itemID, noteID)
}
func (s *Store) RebuildCollectNoteEmbeds(noteID, content string) {
	s.CollectStore().RebuildCollectNoteEmbeds(noteID, content)
}
func (s *Store) RebuildAllCollectNoteEmbeds() {
	s.CollectStore().RebuildAllCollectNoteEmbeds()
}
func (s *Store) DetachCollectNote(noteIDs []string) {
	s.CollectStore().DetachCollectNote(noteIDs)
}
func (s *Store) RebuildCollectFTS() error {
	return s.CollectStore().RebuildCollectFTS()
}
func (s *Store) RebuildCollectIndexes() {
	s.CollectStore().RebuildCollectIndexes()
}
func (s *Store) CollectLinkTargets() ([]CollectLinkTarget, error) {
	return s.CollectStore().CollectLinkTargets()
}
func (s *Store) SaveCollectLinkCheck(t CollectLinkTarget, status string, code int) error {
	return s.CollectStore().SaveCollectLinkCheck(t, status, code)
}
func (s *Store) CollectLinkSummary() (CollectLinkSummary, error) {
	return s.CollectStore().CollectLinkSummary()
}
func (s *Store) ImportCollectItems(items []CollectImportItem, dryRun bool) (CollectImportResult, error) {
	return s.CollectStore().ImportCollectItems(items, dryRun)
}
func (s *Store) GetCollectAI(itemID, kind, hash string) (*CollectAIResult, error) {
	r, err := s.CollectStore().GetCollectAI(itemID, kind, hash)
	return r, mapCollectErr(err)
}
func (s *Store) SaveCollectAI(itemID, kind, hash, content, model string) error {
	return s.CollectStore().SaveCollectAI(itemID, kind, hash, content, model)
}
func (s *Store) CollectedRSSSources() map[string]bool {
	return s.CollectStore().CollectedRSSSources()
}

// ---------- Cross-module RSS <-> Collect bridge (kept in flagship store) ----------

// MigrateRSSStarredToCollect copies every starred RSS article into the collect module once per device.
func (s *Store) MigrateRSSStarredToCollect() (int, error) {
	var done bool
	if ok, _ := s.GetAppSettingJSON(collectRSSMigratedKey, &done); ok && done {
		return 0, nil
	}
	n, err := s.migrateRSSStarred()
	if err != nil {
		return n, err
	}
	return n, s.SaveAppSettingJSON(collectRSSMigratedKey, true)
}

func (s *Store) migrateRSSStarred() (int, error) {
	rows, err := s.db.Query(`SELECT a.id, f.kind, f.url, f.title, a.guid, a.url, a.title, a.author, a.published_at, a.sort_at,
		a.image, a.audio, a.media_kind, a.video_id, a.duration_s, a.summary, a.created_at
		FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.starred=1`)
	if err != nil {
		return 0, err
	}
	type row struct {
		id, feedKind, feedURL, feedTitle, guid, url, title, author string
		published                                                  sql.NullTime
		sortAt                                                     time.Time
		image, audio, mediaKind, videoID                           string
		duration                                                   int
		summary                                                    string
		created                                                    time.Time
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.feedKind, &r.feedURL, &r.feedTitle, &r.guid, &r.url, &r.title, &r.author, &r.published, &r.sortAt,
			&r.image, &r.audio, &r.mediaKind, &r.videoID, &r.duration, &r.summary, &r.created); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	rows.Close()
	n := 0
	for _, r := range list {
		src := CollectRSSSource(r.feedKind, r.feedURL, r.guid)
		var dummy string
		if s.db.QueryRow(`SELECT id FROM collect_items WHERE id=?`, CollectSourceItemID(src)).Scan(&dummy) == nil {
			continue // also when it was deleted into the bin
		}
		in := RSSArticleCollectInput(RSSArticle{
			ID: r.id, URL: r.url, Title: r.title, Author: r.author, Image: r.image, Audio: r.audio, MediaKind: r.mediaKind,
			VideoID: r.videoID, DurationS: r.duration, Summary: r.summary, SortAt: r.sortAt, FeedTitle: r.feedTitle, FeedKind: r.feedKind,
		}, r.feedURL, r.guid)
		if r.published.Valid {
			t := r.published.Time
			in.Meta["published_at"] = t.UTC().Format(time.RFC3339)
		}
		created := r.created
		in.CreatedAt = &created
		it, existed, err := s.CreateCollectItem(in)
		if err != nil || existed {
			continue
		}
		if c, f, ok := s.GetRSSStarredSnapshot(r.id); ok {
			body := f
			if len(c) > len(body) {
				body = c
			}
			if body != "" && len(body) <= CollectSnapshotMaxBytes {
				_ = s.SaveCollectSnapshot(it.ID, body)
			}
		}
		n++
	}
	return n, nil
}

// RSSArticleCollectInput maps an RSS article to a collect create payload (deterministic source).
func RSSArticleCollectInput(a RSSArticle, feedURL, guid string) CollectItemInput {
	kind := CollectKindLink
	meta := map[string]any{}
	switch {
	case a.MediaKind == "video" || a.VideoID != "" || a.FeedKind == FeedKindYouTube || a.FeedKind == FeedKindBilibili || a.FeedKind == FeedKindVideoInbox:
		kind = CollectKindVideo
		if a.VideoID != "" {
			meta["video_id"] = a.VideoID
		}
	case a.Audio != "":
		kind = CollectKindAudio
		meta["audio_url"] = a.Audio
	}
	if a.Image != "" {
		meta["cover"] = a.Image
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.DurationS > 0 {
		meta["duration_s"] = a.DurationS
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	if link == "" && kind == CollectKindAudio {
		link = a.Audio
	}
	content := ""
	if a.Summary != "" {
		content = clipRunes(a.Summary, 2000)
	}
	if kind == CollectKindLink && link == "" {
		kind = CollectKindText
		if content == "" {
			content = a.Title
		}
	}
	return CollectItemInput{
		Kind: kind, Title: a.Title, URL: link, Content: content, Source: CollectRSSSource(a.FeedKind, feedURL, guid),
		SourceLabel: a.FeedTitle, Meta: meta,
	}
}

// RSSArticleCollectSource returns the collect source key ("rss:<natural id>") of a local article.
func (s *Store) RSSArticleCollectSource(articleID string) (string, error) {
	var kind, feedURL, guid string
	err := s.db.QueryRow(`SELECT f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&kind, &feedURL, &guid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return CollectRSSSource(kind, feedURL, guid), nil
}

// RSSArticleForCollectSource resolves an "rss:<natural id>" collect source back to the local article ID.
func (s *Store) RSSArticleForCollectSource(src, link, title string) (string, error) {
	if !strings.HasPrefix(src, "rss:") || len(src) <= len("rss:") {
		return "", ErrNotFound
	}
	scan := func(query string, args ...any) (string, error) {
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, feedURL, guid string
			if err := rows.Scan(&id, &kind, &feedURL, &guid); err != nil {
				return "", err
			}
			if CollectRSSSource(kind, feedURL, guid) == src {
				return id, nil
			}
		}
		return "", rows.Err()
	}
	const sel = `SELECT a.id, f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id`
	if link != "" || title != "" {
		id, err := scan(sel+` WHERE (?<>'' AND a.url=?) OR (?<>'' AND a.title=?)`, link, link, title, title)
		if err != nil || id != "" {
			return id, err
		}
	}
	id, err := scan(sel)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", ErrNotFound
	}
	return id, nil
}

// RSSArticleCollect builds the collect payload of a local article plus its best HTML body (snapshot).
func (s *Store) RSSArticleCollect(articleID string) (CollectItemInput, string, error) {
	a, err := s.GetRSSArticle(articleID)
	if err != nil {
		return CollectItemInput{}, "", err
	}
	var feedURL, guid string
	if err := s.db.QueryRow(`SELECT f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&feedURL, &guid); err != nil {
		return CollectItemInput{}, "", err
	}
	in := RSSArticleCollectInput(*a, feedURL, guid)
	body := a.FullContent
	if len(a.Content) > len(body) {
		body = a.Content
	}
	return in, body, nil
}

// RSSArticleExcerptCollect builds a text-excerpt collect payload quoted from a local RSS article.
func (s *Store) RSSArticleExcerptCollect(articleID, content string) (CollectItemInput, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return CollectItemInput{}, fmt.Errorf("%w: 摘抄内容不能为空", ErrCollectInvalid)
	}
	a, err := s.GetRSSArticle(articleID)
	if err != nil {
		return CollectItemInput{}, err
	}
	var feedURL, guid string
	if err := s.db.QueryRow(`SELECT f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&feedURL, &guid); err != nil {
		return CollectItemInput{}, err
	}
	title := strings.TrimSpace(a.TitleZh)
	if title == "" {
		title = strings.TrimSpace(a.Title)
	}
	sourceLabel := title
	if ft := strings.TrimSpace(a.FeedTitle); ft != "" {
		if sourceLabel != "" && sourceLabel != ft {
			sourceLabel = sourceLabel + " · " + ft
		} else if sourceLabel == "" {
			sourceLabel = ft
		}
	}
	if sourceLabel == "" {
		sourceLabel = "阅读"
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	meta := map[string]any{}
	if a.FeedTitle != "" {
		meta["site"] = a.FeedTitle
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	return CollectItemInput{
		Kind:        CollectKindText,
		Title:       title,
		URL:         link,
		Content:     content,
		Source:      CollectRSSSource(a.FeedKind, feedURL, guid),
		SourceLabel: sourceLabel,
		Meta:        meta,
		RandomID:    true,
	}, nil
}
