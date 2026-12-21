package store

// 收藏 (collect) store layer.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "collect". Synced: items (with their tag ID set,
// web snapshot, derived note links and file metadata) and tags. NOT synced: file content (separate
// optional blob channel), collect_blobs.local/remote (machine-local observations), collect_fts and
// collect_note_links(kind=embed) (regenerable), local preferences (collect_local) and the RSS
// migration marker.
//
// Every user-initiated write below calls RecordSyncChange(SyncModCollect, "item"|"tag", id, ...);
// the Sync* methods used by the sync adapter never do.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Collect item kinds.
const (
	CollectKindLink  = "link"
	CollectKindText  = "text"
	CollectKindVideo = "video"
	CollectKindAudio = "audio"
	CollectKindFile  = "file"
)

// Collect note link kinds.
const (
	CollectLinkDerived = "derived" // a note generated from the item (synced with the item)
	CollectLinkEmbed   = "embed"   // a note embedding the item via data-collect (regenerable index)
)

const (
	// CollectNoteMaxRunes caps the plain-text remark of an item.
	CollectNoteMaxRunes = 500
	// CollectSnapshotMaxBytes caps one stored web snapshot (uncompressed HTML).
	CollectSnapshotMaxBytes = 2 << 20
	collectTitleMax         = 500
	collectContentMax       = 200_000
	collectTagNameMax       = 40
	collectRSSMigratedKey   = "collect_rss_migrated"
	// CollectLocalKey stores machine-local collect preferences (file sync switch, view mode); never synced.
	CollectLocalKey = "collect_local"
)

var (
	ErrCollectInvalid  = errors.New("invalid collect item")
	ErrCollectTagTaken = errors.New("collect tag name already exists")
	collectKinds       = map[string]bool{CollectKindLink: true, CollectKindText: true, CollectKindVideo: true, CollectKindAudio: true, CollectKindFile: true}
	sha256Re           = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// CollectItem is one saved link / excerpt / video / audio / file.
type CollectItem struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`
	Title       string            `json:"title"`
	URL         string            `json:"url"`
	URLNorm     string            `json:"url_norm"`
	Content     string            `json:"content"`
	Note        string            `json:"note"`
	Source      string            `json:"source"`
	SourceLabel string            `json:"source_label"`
	Meta        map[string]any    `json:"meta"`
	FileSHA256  string            `json:"file_sha256,omitempty"`
	Pinned      bool              `json:"pinned"`
	Archived    bool              `json:"archived"`
	TagIDs      []string          `json:"tag_ids"`
	HasSnapshot bool              `json:"has_snapshot"`
	LinkStatus  string            `json:"link_status,omitempty"` // dead | unknown, seen by this device
	File        *CollectBlob      `json:"file,omitempty"`
	NoteLinks   []CollectNoteLink `json:"note_links,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	// DeletedAt is set while the item is in the recycle bin (synced with the item).
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// CollectTag is a collect-only tag; ID = UUIDv5(normalized name).
type CollectTag struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	SortOrder int       `json:"sort_order"`
	Count     int       `json:"count"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CollectBlob is the content-addressed file registry row.
type CollectBlob struct {
	SHA256    string    `json:"sha256"`
	Name      string    `json:"name"`
	MIME      string    `json:"mime"`
	Size      int64     `json:"size"`
	Local     bool      `json:"local"`
	Remote    bool      `json:"remote"`
	CreatedAt time.Time `json:"created_at"`
}

// CollectNoteLink links an item to a note (weak reference, no FK).
type CollectNoteLink struct {
	ItemID    string    `json:"item_id"`
	NoteID    string    `json:"note_id"`
	Kind      string    `json:"kind"`
	NoteTitle string    `json:"note_title,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// CollectLocalSettings are machine-local preferences (AGENTS.md 1.1-3: per-device, never synced).
type CollectLocalSettings struct {
	SyncFiles         bool   `json:"sync_files"`
	SyncFileMaxMB     int    `json:"sync_file_max_mb"`
	AutoDownloadMaxMB int    `json:"auto_download_max_mb"`
	UploadMaxMB       int    `json:"upload_max_mb"`
	View              string `json:"view"` // cards | compact
	Hotkey            string `json:"hotkey"`
	DailyReview       bool   `json:"daily_review"`
	// SnapshotImages downloads a snapshot's images into the file store (so hotlink protection or
	// deleted originals do not break it); they sync like other files when file sync is on.
	SnapshotImages bool `json:"snapshot_images"`
}

// DefaultCollectLocalSettings returns plan defaults.
func DefaultCollectLocalSettings() CollectLocalSettings {
	return CollectLocalSettings{SyncFileMaxMB: 100, UploadMaxMB: 1024, View: "cards", Hotkey: "mod+shift+s", DailyReview: true, SnapshotImages: true}
}

func (c CollectLocalSettings) normalized() CollectLocalSettings {
	d := DefaultCollectLocalSettings()
	if c.SyncFileMaxMB <= 0 || c.SyncFileMaxMB > 4096 {
		c.SyncFileMaxMB = d.SyncFileMaxMB
	}
	if c.UploadMaxMB <= 0 || c.UploadMaxMB > 16384 {
		c.UploadMaxMB = d.UploadMaxMB
	}
	if c.AutoDownloadMaxMB < 0 || c.AutoDownloadMaxMB > 4096 {
		c.AutoDownloadMaxMB = 0
	}
	if c.View != "compact" {
		c.View = "cards"
	}
	if strings.TrimSpace(c.Hotkey) == "" {
		c.Hotkey = d.Hotkey
	}
	return c
}

// GetCollectLocalSettings returns the machine-local collect preferences.
func (s *Store) GetCollectLocalSettings() CollectLocalSettings {
	c := DefaultCollectLocalSettings()
	_, _ = s.GetAppSettingJSON(CollectLocalKey, &c)
	return c.normalized()
}

// SaveCollectLocalSettings persists machine-local preferences (no outbox: excluded from sync).
func (s *Store) SaveCollectLocalSettings(c CollectLocalSettings) (CollectLocalSettings, error) {
	c = c.normalized()
	return c, s.SaveAppSettingJSON(CollectLocalKey, c)
}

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

// ---------------------------------------------------------------- normalization

var collectTrackingParams = map[string]bool{
	"fbclid": true, "gclid": true, "dclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true,
	"igshid": true, "yclid": true, "spm": true, "spm_id_from": true, "vd_source": true, "share_source": true,
	"share_medium": true, "share_plat": true, "share_session_id": true, "share_tag": true, "share_from": true,
	"from_spmid": true, "si": true, "ref_src": true, "_hsenc": true, "_hsmi": true, "scm": true,
	"timestamp": false, "unique_k": true, "bbid": true, "ts": false,
}

// NormalizeCollectURL canonicalizes a URL for duplicate detection: lowercase scheme/host, no default
// port, no fragment, no tracking parameters (utm_* etc.), sorted query, no trailing slash.
func NormalizeCollectURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.ToLower(raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "http" {
		// http and https copies of one page are the same bookmark.
		u.Scheme = "https"
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host += ":" + p
	}
	u.Host = host
	u.Fragment = ""
	u.RawFragment = ""
	u.User = nil
	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || collectTrackingParams[lk] {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode() // Encode sorts by key
	p := u.EscapedPath()
	for len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimSuffix(p, "/")
	}
	if p == "/" {
		p = ""
	}
	out := u.Scheme + "://" + u.Host + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

// NormalizeTagName applies the shared tag naming rule (also used by notes): trim, full-width to
// half-width, collapse inner whitespace, lowercase ASCII.
func NormalizeTagName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r == 0x3000:
			r = ' '
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0
		}
		b.WriteRune(r)
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	out = strings.TrimPrefix(out, "#")
	return strings.ToLower(strings.TrimSpace(out))
}

// CollectTagID returns the deterministic tag ID for a name (offline same-name tags merge).
func CollectTagID(name string) string {
	return SyncDeterministicUUID5("collect-tag", NormalizeTagName(name))
}

// CollectSourceItemID returns the deterministic item ID for a collect originating from another module.
func CollectSourceItemID(source string) string {
	return SyncDeterministicUUID5("collect-source", strings.TrimSpace(source))
}

// CollectRSSSource returns the source key of an RSS article ("rss:<RSSArticleSyncID>").
func CollectRSSSource(feedKind, feedURL, guid string) string {
	return "rss:" + RSSArticleSyncID(feedKind, feedURL, guid)
}

// sourceIsDeterministic reports whether a source names one concrete entity of another module whose
// collect must share one ID across devices (rss:<article>, video:<platform:id>, audio:<url>, hot:<id>).
// note:<id> excerpts are not: one note may yield several excerpts.
func sourceIsDeterministic(src string) bool {
	for _, p := range []string{"rss:", "video:", "audio:", "hot:"} {
		if strings.HasPrefix(src, p) && len(src) > len(p) {
			return true
		}
	}
	return false
}

// sourceHasRef reports whether a source points at another module's entity (counts as provenance).
func sourceHasRef(src string) bool {
	i := strings.Index(src, ":")
	return i > 0 && i < len(src)-1
}

func clipCollect(v string, n int) string {
	v = strings.TrimSpace(v)
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	r := []rune(v)
	return string(r[:n])
}

func sortedUnique(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func encodeMeta(m map[string]any) string {
	if len(m) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(m) // map keys sorted → deterministic
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func decodeMeta(s string) map[string]any {
	m := map[string]any{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &m)
	}
	return m
}

// ---------------------------------------------------------------- input validation

// CollectItemInput is the user-facing create payload.
type CollectItemInput struct {
	Kind        string         `json:"kind"`
	Title       string         `json:"title"`
	URL         string         `json:"url"`
	Content     string         `json:"content"`
	Note        string         `json:"note"`
	Source      string         `json:"source"`
	SourceLabel string         `json:"source_label"`
	Meta        map[string]any `json:"meta"`
	FileSHA256  string         `json:"file_sha256"`
	Pinned      bool           `json:"pinned"`
	Tags        []string       `json:"tags"` // tag names (created on demand)
	TagIDs      []string       `json:"tag_ids"`
	CreatedAt   *time.Time     `json:"created_at,omitempty"`
	// RandomID forces a fresh UUID even when Source is deterministic (e.g. text excerpts quoted from an
	// RSS article: one article may yield multiple excerpts and must not collide with collecting the article).
	RandomID bool `json:"-"`
}

func validateCollect(it *CollectItem) error {
	if !collectKinds[it.Kind] {
		return fmt.Errorf("%w: 未知类型 %q", ErrCollectInvalid, it.Kind)
	}
	it.Title = clipCollect(it.Title, collectTitleMax)
	it.URL = strings.TrimSpace(it.URL)
	if it.URL != "" {
		if u, err := url.Parse(it.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%w: 链接需以 http:// 或 https:// 开头", ErrCollectInvalid)
		}
	}
	it.URLNorm = NormalizeCollectURL(it.URL)
	if utf8.RuneCountInString(it.Content) > collectContentMax {
		return fmt.Errorf("%w: 内容过长", ErrCollectInvalid)
	}
	it.Note = strings.TrimSpace(it.Note)
	if utf8.RuneCountInString(it.Note) > CollectNoteMaxRunes {
		return fmt.Errorf("%w: 备注最多 %d 字，内容较多时请转为笔记", ErrCollectInvalid, CollectNoteMaxRunes)
	}
	it.Source = strings.TrimSpace(it.Source)
	it.SourceLabel = clipCollect(it.SourceLabel, 200)
	if it.FileSHA256 != "" && !sha256Re.MatchString(it.FileSHA256) {
		return fmt.Errorf("%w: 文件哈希无效", ErrCollectInvalid)
	}
	switch it.Kind {
	case CollectKindLink:
		if it.URL == "" {
			return fmt.Errorf("%w: 链接不能为空", ErrCollectInvalid)
		}
	case CollectKindText:
		if strings.TrimSpace(it.Content) == "" {
			return fmt.Errorf("%w: 摘抄内容不能为空", ErrCollectInvalid)
		}
		if it.URL == "" && it.SourceLabel == "" && !sourceHasRef(it.Source) {
			return fmt.Errorf("%w: 文字摘抄需要填写出处（链接或来源说明）", ErrCollectInvalid)
		}
	case CollectKindVideo, CollectKindAudio:
		if it.URL == "" && it.FileSHA256 == "" {
			return fmt.Errorf("%w: 需要链接或本地文件", ErrCollectInvalid)
		}
	case CollectKindFile:
		if it.FileSHA256 == "" {
			return fmt.Errorf("%w: 需要先上传文件", ErrCollectInvalid)
		}
	}
	if it.Title == "" {
		switch {
		case it.File != nil && it.File.Name != "":
			it.Title = it.File.Name
		case it.Kind == CollectKindText:
			it.Title = clipCollect(strings.Join(strings.Fields(it.Content), " "), 60)
		case it.URL != "":
			it.Title = it.URL
		}
	}
	if it.Meta == nil {
		it.Meta = map[string]any{}
	}
	normalizeCollectHighlight(it.Meta)
	return nil
}

// ---------------------------------------------------------------- read

const collectItemCols = `id, kind, title, url, url_norm, content, note, source, source_label, meta, file_sha256, pinned, archived, created_at, updated_at, deleted_at`

func scanCollectItem(r rowScanner) (CollectItem, error) {
	var it CollectItem
	var meta string
	var deleted sql.NullTime
	err := r.Scan(&it.ID, &it.Kind, &it.Title, &it.URL, &it.URLNorm, &it.Content, &it.Note, &it.Source, &it.SourceLabel, &meta, &it.FileSHA256, &it.Pinned, &it.Archived, &it.CreatedAt, &it.UpdatedAt, &deleted)
	if err != nil {
		return it, err
	}
	if deleted.Valid {
		t := deleted.Time.UTC()
		it.DeletedAt = &t
	}
	it.Meta = decodeMeta(meta)
	it.TagIDs = []string{}
	return it, nil
}

// fillCollectRelations loads tag IDs, snapshot presence and blob metadata for a page of items.
func (s *Store) fillCollectRelations(items []CollectItem) {
	if len(items) == 0 {
		return
	}
	idx := map[string]int{}
	ids := make([]any, 0, len(items))
	for i := range items {
		idx[items[i].ID] = i
		ids = append(ids, items[i].ID)
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	if rows, err := s.db.Query(`SELECT item_id, tag_id FROM collect_item_tags WHERE item_id IN (`+ph+`) ORDER BY tag_id`, ids...); err == nil {
		for rows.Next() {
			var iid, tid string
			if rows.Scan(&iid, &tid) == nil {
				if i, ok := idx[iid]; ok {
					items[i].TagIDs = append(items[i].TagIDs, tid)
				}
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT item_id FROM collect_snapshots WHERE size > 0 AND item_id IN (`+ph+`)`, ids...); err == nil {
		for rows.Next() {
			var iid string
			if rows.Scan(&iid) == nil {
				if i, ok := idx[iid]; ok {
					items[i].HasSnapshot = true
				}
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT c.item_id, c.status FROM collect_link_checks c JOIN collect_items i ON i.id=c.item_id AND i.url_norm=c.url_norm
		WHERE c.status<>'ok' AND c.item_id IN (`+ph+`)`, ids...); err == nil {
		for rows.Next() {
			var iid, status string
			if rows.Scan(&iid, &status) == nil {
				if i, ok := idx[iid]; ok {
					items[i].LinkStatus = status
				}
			}
		}
		rows.Close()
	}
	for i := range items {
		if items[i].FileSHA256 != "" {
			if b, err := s.GetCollectBlob(items[i].FileSHA256); err == nil {
				items[i].File = b
			}
		}
	}
}

// GetCollectItem returns one item with tags, snapshot flag, blob metadata and note links. Items in the
// recycle bin are ErrNotFound: every module goes through here, so trashed items are neither shown,
// referenced nor edited anywhere but in the bin itself.
func (s *Store) GetCollectItem(id string) (*CollectItem, error) {
	it, err := s.getCollectItemAny(id)
	if err == nil && it.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return it, err
}

// getCollectItemAny also returns items in the recycle bin.
func (s *Store) getCollectItemAny(id string) (*CollectItem, error) {
	it, err := scanCollectItem(s.db.QueryRow(`SELECT `+collectItemCols+` FROM collect_items WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	list := []CollectItem{it}
	s.fillCollectRelations(list)
	it = list[0]
	it.NoteLinks, _ = s.ListCollectNoteLinks(id)
	return &it, nil
}

// CollectFilter selects items for the list view.
type CollectFilter struct {
	Kind     string
	TagID    string
	TagName  string
	Source   string // exact or prefix ("rss" matches rss:*)
	Site     string
	Q        string
	Archived string // "" (exclude archived) | "only" | "all"
	Pinned   bool
	Sort     string // created | updated | title
	Cursor   string // offset
	Limit    int
	Link     string // dead | unknown: result of this device's last link check
	NoSnap   bool   // links without a saved page body
	Trash    bool   // recycle bin instead of the active items (archived or not)
}

// splitCollectQuery splits q on whitespace; a double quote opening a token (or following a prefix such
// as tag:) keeps everything up to the closing quote together. Quotes stay in the token; an unclosed
// quote is an ordinary character.
func splitCollectQuery(q string) []string {
	var out []string
	rs := []rune(q)
	for i := 0; i < len(rs); {
		if unicode.IsSpace(rs[i]) {
			i++
			continue
		}
		start := i
		for i < len(rs) && !unicode.IsSpace(rs[i]) {
			if rs[i] == '"' && (i == start || rs[i-1] == ':') {
				if n := slices.Index(rs[i+1:], '"'); n >= 0 {
					i += n + 1
				}
			}
			i++
		}
		out = append(out, string(rs[start:i]))
	}
	return out
}

func unquoteCollectTerm(t string) string {
	if len(t) >= 2 && strings.HasPrefix(t, `"`) && strings.HasSuffix(t, `"`) {
		t = t[1 : len(t)-1]
	}
	return strings.TrimSpace(t)
}

var collectLikeEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// collectSiteWhere matches a host and its subdomains ("github.com" matches gist.github.com but not
// github.com.cn); with a path ("github.com/foo") it is a URL prefix.
func collectSiteWhere(site string) (string, []any) {
	site = strings.ToLower(strings.TrimSpace(site))
	site = strings.TrimPrefix(strings.TrimPrefix(site, "https://"), "http://")
	site = strings.TrimPrefix(strings.TrimPrefix(site, "www."), "m.")
	site = strings.TrimSuffix(site, "/")
	if strings.Contains(site, "/") {
		return `url_norm LIKE ? ESCAPE '\'`, []any{"https://" + collectLikeEscaper.Replace(site) + "%"}
	}
	// url_norm always starts with "https://"; cut the rest at the first "/", "?" (and port).
	host := `substr(url_norm, 9)`
	seps := []string{"/", "?"}
	if !strings.Contains(site, ":") {
		seps = append(seps, ":")
	}
	for _, sep := range seps {
		host = `substr(` + host + `, 1, instr(` + host + ` || '` + sep + `', '` + sep + `') - 1)`
	}
	return `(` + host + ` = ? OR ` + host + ` LIKE ? ESCAPE '\')`, []any{site, "%." + collectLikeEscaper.Replace(site)}
}

// ParseCollectQuery splits "tag:x kind:video site:github.com words" into filter fields. Values with
// spaces are quoted: tag:"machine learning".
func ParseCollectQuery(q string, f *CollectFilter) {
	var rest []string
	for _, tok := range splitCollectQuery(q) {
		lt := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(lt, "tag:") && len(tok) > 4:
			f.TagName = unquoteCollectTerm(tok[4:])
		case strings.HasPrefix(lt, "kind:") && len(tok) > 5:
			f.Kind = lt[5:]
		case strings.HasPrefix(lt, "site:") && len(tok) > 5:
			f.Site = lt[5:]
		case strings.HasPrefix(lt, "source:") && len(tok) > 7:
			f.Source = unquoteCollectTerm(tok[7:])
		default:
			rest = append(rest, tok)
		}
	}
	f.Q = strings.Join(rest, " ")
}

// ListCollectItems returns a page of items and the next cursor ("" when done).
func (s *Store) ListCollectItems(f CollectFilter) ([]CollectItem, string, error) {
	var where []string
	var args []any
	if f.Trash {
		where = append(where, `deleted_at IS NOT NULL`)
		f.Archived = "all"
	} else {
		where = append(where, `deleted_at IS NULL`)
	}
	switch f.Archived {
	case "only":
		where = append(where, `archived=1`)
	case "all":
	default:
		where = append(where, `archived=0`)
	}
	if f.Kind != "" {
		where = append(where, `kind=?`)
		args = append(args, f.Kind)
	}
	if f.Pinned {
		where = append(where, `pinned=1`)
	}
	if f.Link != "" {
		where = append(where, collectLinkCond)
		args = append(args, f.Link)
	}
	if f.NoSnap {
		where = append(where, `kind='link' AND id NOT IN (SELECT item_id FROM collect_snapshots WHERE size > 0)`)
	}
	if f.TagName != "" && f.TagID == "" {
		f.TagID = CollectTagID(f.TagName)
	}
	if f.TagID != "" {
		where = append(where, `id IN (SELECT item_id FROM collect_item_tags WHERE tag_id=?)`)
		args = append(args, f.TagID)
	}
	if f.Source != "" {
		if strings.Contains(f.Source, ":") {
			where = append(where, `source=?`)
			args = append(args, f.Source)
		} else {
			where = append(where, `(source=? OR source LIKE ?)`)
			args = append(args, f.Source, f.Source+":%")
		}
	}
	if f.Site != "" {
		w, a := collectSiteWhere(f.Site)
		where = append(where, w)
		args = append(args, a...)
	}
	if w, a := collectSearchWhere(f.Q); len(w) > 0 {
		where = append(where, w...)
		args = append(args, a...)
	}
	order := `pinned DESC, created_at DESC, id DESC`
	switch f.Sort {
	case "updated":
		order = `pinned DESC, updated_at DESC, id DESC`
	case "title":
		order = `pinned DESC, title COLLATE NOCASE ASC, id ASC`
	case "created_plain":
		order = `created_at DESC, id DESC`
	}
	if f.Trash {
		order = `deleted_at DESC, id DESC`
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 60
	}
	offset, _ := strconv.Atoi(f.Cursor)
	if offset < 0 {
		offset = 0
	}
	sqlStr := `SELECT ` + collectItemCols + ` FROM collect_items`
	if len(where) > 0 {
		sqlStr += ` WHERE ` + strings.Join(where, " AND ")
	}
	sqlStr += ` ORDER BY ` + order + ` LIMIT ? OFFSET ?`
	args = append(args, limit+1, offset)
	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, "", err
	}
	out := []CollectItem{}
	for rows.Next() {
		it, err := scanCollectItem(rows)
		if err != nil {
			rows.Close()
			return nil, "", err
		}
		out = append(out, it)
	}
	rows.Close()
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = strconv.Itoa(offset + limit)
	}
	s.fillCollectRelations(out)
	return out, next, nil
}

// CollectReviewIDs returns the candidates of 随机回顾: active items created before cutoff, or every
// active item when none is that old. The order is stable so one seed always picks the same item.
func (s *Store) CollectReviewIDs(cutoff time.Time) ([]string, error) {
	rows, err := s.db.Query(`SELECT id, created_at FROM collect_items WHERE archived=0 AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all, old []string
	for rows.Next() {
		var id string
		var created time.Time
		if err := rows.Scan(&id, &created); err != nil {
			return nil, err
		}
		all = append(all, id)
		if created.Before(cutoff) {
			old = append(old, id)
		}
	}
	if len(old) > 0 {
		return old, rows.Err()
	}
	return all, rows.Err()
}

// CollectCounts summarizes the sidebar.
type CollectCounts struct {
	All      int            `json:"all"`
	Pinned   int            `json:"pinned"`
	Archived int            `json:"archived"`
	Trash    int            `json:"trash"`
	Kinds    map[string]int `json:"kinds"`
	Sources  map[string]int `json:"sources"`
}

// CountCollect returns sidebar counters (archived items excluded from kind/source counts).
func (s *Store) CountCollect() (CollectCounts, error) {
	c := CollectCounts{Kinds: map[string]int{}, Sources: map[string]int{}}
	rows, err := s.db.Query(`SELECT kind, source, pinned, archived, deleted_at IS NOT NULL FROM collect_items`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, src string
		var pinned, archived, trashed bool
		if rows.Scan(&kind, &src, &pinned, &archived, &trashed) != nil {
			continue
		}
		if trashed {
			c.Trash++
			continue
		}
		if archived {
			c.Archived++
			continue
		}
		c.All++
		if pinned {
			c.Pinned++
		}
		c.Kinds[kind]++
		key := src
		if i := strings.Index(src, ":"); i > 0 {
			key = src[:i]
		}
		if key == "" {
			key = "manual"
		}
		c.Sources[key]++
	}
	return c, rows.Err()
}

// FindCollectByURL returns items whose normalized URL matches raw (duplicate detection).
func (s *Store) FindCollectByURL(raw string) ([]CollectItem, error) {
	n := NormalizeCollectURL(raw)
	if n == "" {
		return []CollectItem{}, nil
	}
	rows, err := s.db.Query(`SELECT `+collectItemCols+` FROM collect_items WHERE url_norm=? AND deleted_at IS NULL ORDER BY created_at ASC`, n)
	if err != nil {
		return nil, err
	}
	out := []CollectItem{}
	for rows.Next() {
		it, err := scanCollectItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, it)
	}
	rows.Close()
	s.fillCollectRelations(out)
	return out, nil
}

// LookupCollectSources maps each source key to its existing item ID (absent when not collected).
// Deterministic sources (rss:*, video:*, audio:*, hot:*) match by their deterministic whole-item ID so
// independent text excerpts sharing the same source do not mark the whole article/item as collected.
func (s *Store) LookupCollectSources(sources []string) (map[string]string, error) {
	out := map[string]string{}
	for _, src := range sources {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		var id string
		var err error
		if sourceIsDeterministic(src) {
			err = s.db.QueryRow(`SELECT id FROM collect_items WHERE id=? AND deleted_at IS NULL LIMIT 1`, CollectSourceItemID(src)).Scan(&id)
		} else {
			err = s.db.QueryRow(`SELECT id FROM collect_items WHERE (id=? OR source=?) AND deleted_at IS NULL ORDER BY CASE WHEN id=? THEN 0 ELSE 1 END LIMIT 1`, CollectSourceItemID(src), src, CollectSourceItemID(src)).Scan(&id)
		}
		if err == nil {
			out[src] = id
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- write (user-initiated → outbox)

func (s *Store) ensureTagsTx(tx *sql.Tx, names []string, now time.Time) ([]string, []string, error) {
	var ids, created []string
	for _, n := range names {
		norm := NormalizeTagName(n)
		if norm == "" {
			continue
		}
		display := clipCollect(strings.TrimPrefix(strings.TrimSpace(n), "#"), collectTagNameMax)
		id := CollectTagID(norm)
		res, err := tx.Exec(`INSERT OR IGNORE INTO collect_tags (id, name, color, sort_order, created_at, updated_at)
			VALUES (?, ?, '', (SELECT COALESCE(MAX(sort_order),0)+1 FROM collect_tags), ?, ?)`, id, display, now, now)
		if err != nil {
			return nil, nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			created = append(created, id)
		}
		ids = append(ids, id)
	}
	return ids, created, nil
}

func (s *Store) setItemTagsTx(tx *sql.Tx, itemID string, tagIDs []string) error {
	if _, err := tx.Exec(`DELETE FROM collect_item_tags WHERE item_id=?`, itemID); err != nil {
		return err
	}
	for _, tid := range sortedUnique(tagIDs) {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO collect_item_tags (item_id, tag_id) VALUES (?, ?)`, itemID, tid); err != nil {
			return err
		}
	}
	return nil
}

// CreateCollectItem saves a new item. Items with a concrete source (rss:…, note:…) get a deterministic
// ID; when it already exists the existing item is returned with existed=true.
func (s *Store) CreateCollectItem(in CollectItemInput) (*CollectItem, bool, error) {
	it := CollectItem{
		Kind: strings.TrimSpace(in.Kind), Title: in.Title, URL: in.URL, Content: in.Content, Note: in.Note,
		Source: in.Source, SourceLabel: in.SourceLabel, Meta: in.Meta, FileSHA256: strings.ToLower(strings.TrimSpace(in.FileSHA256)), Pinned: in.Pinned,
	}
	if it.Kind == "" {
		it.Kind = CollectKindLink
	}
	if it.FileSHA256 != "" {
		if b, err := s.GetCollectBlob(it.FileSHA256); err == nil {
			it.File = b
		}
	}
	if err := validateCollect(&it); err != nil {
		return nil, false, err
	}
	if it.Source == "" {
		it.Source = "manual"
	}
	if !in.RandomID && sourceIsDeterministic(it.Source) {
		it.ID = CollectSourceItemID(it.Source)
		if existing, err := s.GetCollectItem(it.ID); err == nil {
			return existing, true, nil
		}
		// Collecting something again that sits in the recycle bin brings it back.
		if trashed, err := s.getCollectItemAny(it.ID); err == nil {
			out, err := s.recollect(trashed, in)
			return out, false, err
		}
	} else {
		it.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	it.CreatedAt, it.UpdatedAt = now, now
	if in.CreatedAt != nil && !in.CreatedAt.IsZero() {
		it.CreatedAt = in.CreatedAt.UTC()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO collect_items (`+collectItemCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULL)`,
		it.ID, it.Kind, it.Title, it.URL, it.URLNorm, it.Content, it.Note, it.Source, it.SourceLabel, encodeMeta(it.Meta), it.FileSHA256,
		boolToInt(it.Pinned), 0, it.CreatedAt, it.UpdatedAt); err != nil {
		return nil, false, err
	}
	tagIDs, createdTags, err := s.ensureTagsTx(tx, in.Tags, now)
	if err != nil {
		return nil, false, err
	}
	tagIDs = append(tagIDs, s.existingTagIDsTx(tx, in.TagIDs)...)
	if err := s.setItemTagsTx(tx, it.ID, tagIDs); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.reindexCollectItem(it.ID)
	for _, tid := range createdTags {
		s.RecordSyncChange(SyncModCollect, "tag", tid, false)
	}
	s.RecordSyncChange(SyncModCollect, "item", it.ID, false)
	out, err := s.GetCollectItem(it.ID)
	return out, false, err
}

func (s *Store) existingTagIDsTx(tx *sql.Tx, ids []string) []string {
	var out []string
	for _, id := range ids {
		var x string
		if tx.QueryRow(`SELECT id FROM collect_tags WHERE id=?`, id).Scan(&x) == nil {
			out = append(out, x)
		}
	}
	return out
}

// CollectItemPatch is a partial update; nil fields are unchanged.
type CollectItemPatch struct {
	Kind        *string         `json:"kind"`
	Title       *string         `json:"title"`
	URL         *string         `json:"url"`
	Content     *string         `json:"content"`
	Note        *string         `json:"note"`
	Source      *string         `json:"source"`
	SourceLabel *string         `json:"source_label"`
	Meta        *map[string]any `json:"meta"`
	MetaMerge   map[string]any  `json:"meta_merge"`
	FileSHA256  *string         `json:"file_sha256"`
	Pinned      *bool           `json:"pinned"`
	Archived    *bool           `json:"archived"`
	Tags        *[]string       `json:"tags"`    // replace by names
	TagIDs      *[]string       `json:"tag_ids"` // replace by IDs
	AddTags     []string        `json:"add_tags"`
	RemoveTags  []string        `json:"remove_tags"` // tag IDs or names
}

// UpdateCollectItem applies p and records a sync change.
func (s *Store) UpdateCollectItem(id string, p CollectItemPatch) (*CollectItem, error) {
	old, err := s.GetCollectItem(id)
	if err != nil {
		return nil, err
	}
	it := *old
	if p.Kind != nil {
		it.Kind = *p.Kind
	}
	if p.Title != nil {
		it.Title = *p.Title
	}
	if p.URL != nil {
		it.URL = *p.URL
	}
	if p.Content != nil {
		it.Content = *p.Content
	}
	if p.Note != nil {
		it.Note = *p.Note
	}
	if p.Source != nil && *p.Source != old.Source {
		// Weak cross-module reference: only validated when the target changes (AGENTS.md 1.2-3).
		if sourceIsDeterministic(old.Source) {
			return nil, fmt.Errorf("%w: 来自其他模块的收藏不能修改来源", ErrCollectInvalid)
		}
		it.Source = strings.TrimSpace(*p.Source)
	}
	if p.SourceLabel != nil {
		it.SourceLabel = *p.SourceLabel
	}
	if p.Meta != nil {
		it.Meta = *p.Meta
	}
	if len(p.MetaMerge) > 0 {
		m := map[string]any{}
		for k, v := range it.Meta {
			m[k] = v
		}
		for k, v := range p.MetaMerge {
			if v == nil {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		it.Meta = m
	}
	if p.FileSHA256 != nil {
		it.FileSHA256 = strings.ToLower(strings.TrimSpace(*p.FileSHA256))
	}
	if p.Pinned != nil {
		it.Pinned = *p.Pinned
	}
	if p.Archived != nil {
		it.Archived = *p.Archived
	}
	if err := validateCollect(&it); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE collect_items SET kind=?, title=?, url=?, url_norm=?, content=?, note=?, source=?, source_label=?, meta=?, file_sha256=?, pinned=?, archived=?, updated_at=? WHERE id=?`,
		it.Kind, it.Title, it.URL, it.URLNorm, it.Content, it.Note, it.Source, it.SourceLabel, encodeMeta(it.Meta), it.FileSHA256,
		boolToInt(it.Pinned), boolToInt(it.Archived), now, id); err != nil {
		return nil, err
	}
	var createdTags []string
	if p.Tags != nil || p.TagIDs != nil || len(p.AddTags) > 0 || len(p.RemoveTags) > 0 {
		tagSet := map[string]bool{}
		if p.Tags == nil && p.TagIDs == nil {
			for _, t := range old.TagIDs {
				tagSet[t] = true
			}
		}
		if p.Tags != nil {
			ids, created, err := s.ensureTagsTx(tx, *p.Tags, now)
			if err != nil {
				return nil, err
			}
			createdTags = append(createdTags, created...)
			for _, t := range ids {
				tagSet[t] = true
			}
		}
		if p.TagIDs != nil {
			for _, t := range s.existingTagIDsTx(tx, *p.TagIDs) {
				tagSet[t] = true
			}
		}
		if len(p.AddTags) > 0 {
			ids, created, err := s.ensureTagsTx(tx, p.AddTags, now)
			if err != nil {
				return nil, err
			}
			createdTags = append(createdTags, created...)
			for _, t := range ids {
				tagSet[t] = true
			}
		}
		// Accepts tag IDs or display names (like add_tags).
		for _, t := range p.RemoveTags {
			delete(tagSet, t)
			if n := NormalizeTagName(t); n != "" {
				delete(tagSet, CollectTagID(n))
			}
		}
		ids := make([]string, 0, len(tagSet))
		for t := range tagSet {
			ids = append(ids, t)
		}
		if err := s.setItemTagsTx(tx, id, ids); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.reindexCollectItem(id)
	for _, tid := range createdTags {
		s.RecordSyncChange(SyncModCollect, "tag", tid, false)
	}
	s.RecordSyncChange(SyncModCollect, "item", id, false)
	return s.GetCollectItem(id)
}

// DeleteCollectItem moves an item to the recycle bin; tags, snapshot, note links and file stay until
// it is purged (by hand or after TrashRetentionDays).
func (s *Store) DeleteCollectItem(id string) error {
	// Second precision: the value is synced and must read back identical on every device.
	return s.setCollectDeleted(id, `deleted_at IS NULL`, time.Now().UTC().Truncate(time.Second))
}

// RestoreCollectItem takes an item out of the recycle bin.
func (s *Store) RestoreCollectItem(id string) error {
	return s.setCollectDeleted(id, `deleted_at IS NOT NULL`, nil)
}

func (s *Store) setCollectDeleted(id, cond string, v any) error {
	res, err := s.db.Exec(`UPDATE collect_items SET deleted_at=? WHERE id=? AND `+cond, v, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModCollect, "item", id, false)
	return nil
}

// recollect restores a trashed item that is being collected again and adds the new note and tags.
func (s *Store) recollect(old *CollectItem, in CollectItemInput) (*CollectItem, error) {
	if err := s.RestoreCollectItem(old.ID); err != nil {
		return nil, err
	}
	no := false
	p := CollectItemPatch{Archived: &no, AddTags: append([]string{}, in.Tags...)}
	for _, tid := range in.TagIDs {
		if t, err := s.getCollectTag(tid); err == nil {
			p.AddTags = append(p.AddTags, t.Name)
		}
	}
	if note := strings.TrimSpace(in.Note); note != "" {
		p.Note = &note
	}
	return s.UpdateCollectItem(old.ID, p)
}

// ListCollectTrash returns a page of the recycle bin, newest deletion first.
func (s *Store) ListCollectTrash(q, cursor string, limit int) ([]CollectItem, string, error) {
	f := CollectFilter{Cursor: cursor, Limit: limit}
	ParseCollectQuery(q, &f)
	f.Trash = true
	return s.ListCollectItems(f)
}

// PurgeCollectTrash permanently deletes the trashed items whose deletion is older than before (zero =
// the whole bin) and returns how many went.
func (s *Store) PurgeCollectTrash(before time.Time) (int, error) {
	rows, err := s.db.Query(`SELECT id, deleted_at FROM collect_items WHERE deleted_at IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return 0, err
		}
		if before.IsZero() || at.Before(before) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if err := s.PurgeCollectItem(id); err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return n, err
		}
		n++
	}
	return n, nil
}

// PurgeCollectItem permanently deletes an item of the recycle bin with its tag links, snapshot and note
// links. Active items are refused (ErrNotFound): they go through the bin first.
func (s *Store) PurgeCollectItem(id string) error {
	it, err := s.getCollectItemAny(id)
	if err != nil {
		return err
	}
	if it.DeletedAt == nil {
		return ErrNotFound
	}
	if err := s.deleteCollectItem(id); err != nil {
		return err
	}
	s.deleteCollectAI(id)
	s.RecordSyncChange(SyncModCollect, "item", id, true)
	return nil
}

func (s *Store) deleteCollectItem(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM collect_items WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	for _, q := range []string{
		`DELETE FROM collect_item_tags WHERE item_id=?`,
		`DELETE FROM collect_snapshots WHERE item_id=?`,
		`DELETE FROM collect_note_links WHERE item_id=?`,
		`DELETE FROM collect_fts WHERE item_id=?`,
		`DELETE FROM collect_snapshot_text WHERE item_id=?`,
		`DELETE FROM collect_link_checks WHERE item_id=?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CollectBatch is a bulk operation over several items.
type CollectBatch struct {
	IDs    []string `json:"ids"`
	Op     string   `json:"op"` // tag | untag | archive | unarchive | pin | unpin | delete (to the bin) | restore | purge
	Tags   []string `json:"tags"`
	TagIDs []string `json:"tag_ids"`
}

// BatchCollect applies op to every item in b.IDs and returns the number changed.
func (s *Store) BatchCollect(b CollectBatch) (int, error) {
	n := 0
	for _, id := range b.IDs {
		var err error
		switch b.Op {
		case "delete":
			err = s.DeleteCollectItem(id)
		case "restore":
			err = s.RestoreCollectItem(id)
		case "purge":
			err = s.PurgeCollectItem(id)
		case "archive", "unarchive":
			v := b.Op == "archive"
			_, err = s.UpdateCollectItem(id, CollectItemPatch{Archived: &v})
		case "pin", "unpin":
			v := b.Op == "pin"
			_, err = s.UpdateCollectItem(id, CollectItemPatch{Pinned: &v})
		case "tag":
			add := append([]string{}, b.Tags...)
			for _, tid := range b.TagIDs {
				if t, e := s.getCollectTag(tid); e == nil {
					add = append(add, t.Name)
				}
			}
			_, err = s.UpdateCollectItem(id, CollectItemPatch{AddTags: add})
		case "untag":
			rm := append([]string{}, b.TagIDs...)
			for _, name := range b.Tags {
				rm = append(rm, CollectTagID(name))
			}
			_, err = s.UpdateCollectItem(id, CollectItemPatch{RemoveTags: rm})
		default:
			return n, fmt.Errorf("%w: 未知批量操作 %q", ErrCollectInvalid, b.Op)
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ---------------------------------------------------------------- tags

func (s *Store) getCollectTag(id string) (*CollectTag, error) {
	var t CollectTag
	err := s.db.QueryRow(`SELECT id, name, color, sort_order, created_at, updated_at FROM collect_tags WHERE id=?`, id).
		Scan(&t.ID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

// GetCollectTag returns one tag.
func (s *Store) GetCollectTag(id string) (*CollectTag, error) { return s.getCollectTag(id) }

// ListCollectTags returns all tags with item counts (archived items excluded).
func (s *Store) ListCollectTags() ([]CollectTag, error) {
	rows, err := s.db.Query(`SELECT t.id, t.name, t.color, t.sort_order, t.created_at, t.updated_at,
		(SELECT COUNT(*) FROM collect_item_tags it JOIN collect_items i ON i.id=it.item_id WHERE it.tag_id=t.id AND i.archived=0 AND i.deleted_at IS NULL)
		FROM collect_tags t ORDER BY t.sort_order ASC, t.name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectTag{}
	for rows.Next() {
		var t CollectTag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateCollectTag creates (or returns the existing) tag for name.
func (s *Store) CreateCollectTag(name, color string) (*CollectTag, error) {
	if NormalizeTagName(name) == "" {
		return nil, fmt.Errorf("%w: 标签名不能为空", ErrCollectInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ids, created, err := s.ensureTagsTx(tx, []string{name}, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if color != "" && len(created) > 0 {
		if _, err := tx.Exec(`UPDATE collect_tags SET color=? WHERE id=?`, clipCollect(color, 16), ids[0]); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(created) > 0 {
		s.RecordSyncChange(SyncModCollect, "tag", ids[0], false)
	}
	return s.getCollectTag(ids[0])
}

// CollectTagPatch updates a tag. Renaming only changes the display name unless the normalized name
// changes: then the tag moves to its new deterministic ID (ErrCollectTagTaken when another tag has it).
type CollectTagPatch struct {
	Name      *string `json:"name"`
	Color     *string `json:"color"`
	SortOrder *int    `json:"sort_order"`
}

// UpdateCollectTag applies p; a rename to a different normalized name re-keys the tag.
func (s *Store) UpdateCollectTag(id string, p CollectTagPatch) (*CollectTag, error) {
	t, err := s.getCollectTag(id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if p.Color != nil {
		t.Color = clipCollect(*p.Color, 16)
	}
	if p.SortOrder != nil {
		t.SortOrder = *p.SortOrder
	}
	if p.Name != nil {
		name := clipCollect(strings.TrimPrefix(strings.TrimSpace(*p.Name), "#"), collectTagNameMax)
		if NormalizeTagName(name) == "" {
			return nil, fmt.Errorf("%w: 标签名不能为空", ErrCollectInvalid)
		}
		newID := CollectTagID(name)
		if newID != id {
			if _, err := s.getCollectTag(newID); err == nil {
				return nil, ErrCollectTagTaken
			}
			return s.rekeyCollectTag(t, newID, name, now)
		}
		t.Name = name
	}
	if _, err := s.db.Exec(`UPDATE collect_tags SET name=?, color=?, sort_order=?, updated_at=? WHERE id=?`, t.Name, t.Color, t.SortOrder, now, id); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModCollect, "tag", id, false)
	return s.getCollectTag(id)
}

// rekeyCollectTag moves a tag to a new ID (rename across normalized names), rewriting item links.
func (s *Store) rekeyCollectTag(t *CollectTag, newID, name string, now time.Time) (*CollectTag, error) {
	items := s.collectTagItems(t.ID)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO collect_tags (id, name, color, sort_order, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		newID, name, t.Color, t.SortOrder, t.CreatedAt, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE OR IGNORE collect_item_tags SET tag_id=? WHERE tag_id=?`, newID, t.ID); err != nil {
		return nil, err
	}
	for _, q := range []string{`DELETE FROM collect_item_tags WHERE tag_id=?`, `DELETE FROM collect_tags WHERE id=?`} {
		if _, err := tx.Exec(q, t.ID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModCollect, "tag", t.ID, true)
	s.RecordSyncChange(SyncModCollect, "tag", newID, false)
	for _, iid := range items {
		s.reindexCollectItem(iid)
		s.RecordSyncChange(SyncModCollect, "item", iid, false)
	}
	return s.getCollectTag(newID)
}

func (s *Store) collectTagItems(tagID string) []string {
	var out []string
	rows, err := s.db.Query(`SELECT item_id FROM collect_item_tags WHERE tag_id=?`, tagID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// MergeCollectTag moves every item of tag from onto tag into and deletes from.
func (s *Store) MergeCollectTag(from, into string) (*CollectTag, error) {
	if from == into {
		return s.getCollectTag(into)
	}
	if _, err := s.getCollectTag(from); err != nil {
		return nil, err
	}
	if _, err := s.getCollectTag(into); err != nil {
		return nil, err
	}
	items := s.collectTagItems(from)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT OR IGNORE INTO collect_item_tags (item_id, tag_id) SELECT item_id, ? FROM collect_item_tags WHERE tag_id=?`, []any{into, from}},
		{`DELETE FROM collect_item_tags WHERE tag_id=?`, []any{from}},
		{`DELETE FROM collect_tags WHERE id=?`, []any{from}},
	} {
		if _, err := tx.Exec(q.sql, q.args...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModCollect, "tag", from, true)
	for _, iid := range items {
		s.reindexCollectItem(iid)
		s.RecordSyncChange(SyncModCollect, "item", iid, false)
	}
	return s.getCollectTag(into)
}

// DeleteCollectTag removes a tag and its item links (items are kept).
func (s *Store) DeleteCollectTag(id string) error {
	items := s.collectTagItems(id)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM collect_tags WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM collect_item_tags WHERE tag_id=?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModCollect, "tag", id, true)
	for _, iid := range items {
		s.reindexCollectItem(iid)
		s.RecordSyncChange(SyncModCollect, "item", iid, false)
	}
	return nil
}

// ReorderCollectTags sets sort_order following ids.
func (s *Store) ReorderCollectTags(ids []string) error {
	now := time.Now().UTC()
	for i, id := range ids {
		var cur int
		if err := s.db.QueryRow(`SELECT sort_order FROM collect_tags WHERE id=?`, id).Scan(&cur); err != nil {
			continue
		}
		if cur == i+1 {
			continue
		}
		if _, err := s.db.Exec(`UPDATE collect_tags SET sort_order=?, updated_at=? WHERE id=?`, i+1, now, id); err != nil {
			return err
		}
		s.RecordSyncChange(SyncModCollect, "tag", id, false)
	}
	return nil
}

// ---------------------------------------------------------------- snapshots

// SaveCollectSnapshot stores the gzip of html for an item (empty html removes it).
func (s *Store) SaveCollectSnapshot(itemID, html string) error {
	if len(html) > CollectSnapshotMaxBytes {
		return fmt.Errorf("%w: 网页快照超过 2 MB 上限", ErrCollectInvalid)
	}
	if _, err := s.GetCollectItem(itemID); err != nil {
		return err
	}
	if err := s.saveCollectSnapshot(itemID, html); err != nil {
		return err
	}
	_, _ = s.db.Exec(`UPDATE collect_items SET updated_at=? WHERE id=?`, time.Now().UTC(), itemID)
	s.RecordSyncChange(SyncModCollect, "item", itemID, false)
	return nil
}

func (s *Store) saveCollectSnapshot(itemID, html string) error {
	if html == "" {
		if _, err := s.db.Exec(`DELETE FROM collect_snapshots WHERE item_id=?`, itemID); err != nil {
			return err
		}
		return s.indexCollectSnapshot(itemID)
	}
	gz, err := gzipCompress(html)
	if err != nil {
		return err
	}
	return s.saveCollectSnapshotGz(itemID, gz, len(html))
}

func (s *Store) saveCollectSnapshotGz(itemID string, gz []byte, size int) error {
	if len(gz) == 0 {
		if _, err := s.db.Exec(`DELETE FROM collect_snapshots WHERE item_id=?`, itemID); err != nil {
			return err
		}
		return s.indexCollectSnapshot(itemID)
	}
	if _, err := s.db.Exec(`INSERT INTO collect_snapshots (item_id, content_gz, size, updated_at) VALUES (?,?,?,?)
		ON CONFLICT(item_id) DO UPDATE SET content_gz=excluded.content_gz, size=excluded.size, updated_at=excluded.updated_at`,
		itemID, gz, size, time.Now().UTC()); err != nil {
		return err
	}
	return s.indexCollectSnapshot(itemID)
}

// GetCollectSnapshot returns the stored snapshot HTML ("" when absent).
func (s *Store) GetCollectSnapshot(itemID string) (string, error) {
	var gz []byte
	err := s.db.QueryRow(`SELECT content_gz FROM collect_snapshots WHERE item_id=?`, itemID).Scan(&gz)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return gzipDecompress(gz)
}

func (s *Store) getCollectSnapshotGz(itemID string) []byte {
	var gz []byte
	_ = s.db.QueryRow(`SELECT content_gz FROM collect_snapshots WHERE item_id=?`, itemID).Scan(&gz)
	return gz
}

// ---------------------------------------------------------------- blobs (machine-local registry)

// RegisterCollectBlob records a file whose content now exists locally.
func (s *Store) RegisterCollectBlob(b CollectBlob) error {
	if !sha256Re.MatchString(b.SHA256) {
		return fmt.Errorf("%w: 文件哈希无效", ErrCollectInvalid)
	}
	_, err := s.db.Exec(`INSERT INTO collect_blobs (sha256, name, mime, size, local, remote, created_at) VALUES (?,?,?,?,1,0,?)
		ON CONFLICT(sha256) DO UPDATE SET local=1,
			name=CASE WHEN collect_blobs.name='' THEN excluded.name ELSE collect_blobs.name END,
			mime=CASE WHEN collect_blobs.mime='' THEN excluded.mime ELSE collect_blobs.mime END`,
		b.SHA256, clipCollect(b.Name, 255), clipCollect(b.MIME, 120), b.Size, time.Now().UTC())
	return err
}

// ensureCollectBlobMeta registers metadata learned from a synced item without claiming local content.
func (s *Store) ensureCollectBlobMeta(b CollectBlob) {
	if !sha256Re.MatchString(b.SHA256) {
		return
	}
	_, _ = s.db.Exec(`INSERT INTO collect_blobs (sha256, name, mime, size, local, remote, created_at) VALUES (?,?,?,?,0,0,?)
		ON CONFLICT(sha256) DO UPDATE SET
			name=CASE WHEN collect_blobs.name='' THEN excluded.name ELSE collect_blobs.name END,
			mime=CASE WHEN collect_blobs.mime='' THEN excluded.mime ELSE collect_blobs.mime END,
			size=CASE WHEN collect_blobs.size=0 THEN excluded.size ELSE collect_blobs.size END`,
		b.SHA256, clipCollect(b.Name, 255), clipCollect(b.MIME, 120), b.Size, time.Now().UTC())
}

// GetCollectBlob returns the registry row for sha.
func (s *Store) GetCollectBlob(sha string) (*CollectBlob, error) {
	var b CollectBlob
	err := s.db.QueryRow(`SELECT sha256, name, mime, size, local, remote, created_at FROM collect_blobs WHERE sha256=?`, sha).
		Scan(&b.SHA256, &b.Name, &b.MIME, &b.Size, &b.Local, &b.Remote, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &b, err
}

// SetCollectBlobState updates the machine-local presence flags (nil = unchanged).
func (s *Store) SetCollectBlobState(sha string, local, remote *bool) error {
	if local != nil {
		if _, err := s.db.Exec(`UPDATE collect_blobs SET local=? WHERE sha256=?`, boolToInt(*local), sha); err != nil {
			return err
		}
	}
	if remote != nil {
		if _, err := s.db.Exec(`UPDATE collect_blobs SET remote=? WHERE sha256=?`, boolToInt(*remote), sha); err != nil {
			return err
		}
	}
	return nil
}

// ListCollectBlobs returns every registry row.
func (s *Store) ListCollectBlobs() ([]CollectBlob, error) {
	rows, err := s.db.Query(`SELECT sha256, name, mime, size, local, remote, created_at FROM collect_blobs ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectBlob{}
	for rows.Next() {
		var b CollectBlob
		if err := rows.Scan(&b.SHA256, &b.Name, &b.MIME, &b.Size, &b.Local, &b.Remote, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// CollectBlobReferenced reports whether any item, snapshot image or note points at sha.
func (s *Store) CollectBlobReferenced(sha string) bool {
	return s.ReferencedCollectBlobs()[sha]
}

// ReferencedCollectBlobs returns the set of sha256 referenced locally (items in the recycle bin count,
// so restoring one never loses its file): item files, images inside web
// snapshots (/api/collect/blobs/<sha>) and the same image URLs in notes (收藏转笔记 keeps them).
func (s *Store) ReferencedCollectBlobs() map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT DISTINCT file_sha256 FROM collect_items WHERE file_sha256<>''`)
	if err != nil {
		return out
	}
	for rows.Next() {
		var sha string
		if rows.Scan(&sha) == nil {
			out[sha] = true
		}
	}
	_ = rows.Close()
	for sha := range s.CollectSnapshotImageRefs() {
		out[sha] = true
	}
	s.collectItemInlineBlobRefs(out)
	if rows, err := s.db.Query(`SELECT content FROM notes_pages WHERE content LIKE '%/api/collect/blobs/%'`); err == nil {
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil {
				for _, m := range CollectBlobURLRe.FindAllStringSubmatch(c, -1) {
					out[m[1]] = true
				}
			}
		}
		_ = rows.Close()
	}
	return out
}

// CollectBlobURLRe matches a local collect file URL and captures its sha256.
var CollectBlobURLRe = regexp.MustCompile(`/api/collect/blobs/([0-9a-f]{64})`)

// CollectSnapshotImageRefs returns the blobs referenced by web snapshots. The per-snapshot list is
// cached in collect_snapshot_refs and recomputed only when a snapshot's updated_at changed, so every
// write path (local save, sync, restore) is covered without decompressing all snapshots each time.
// Blobs first seen here get a metadata row so this device can pull them on demand.
func (s *Store) CollectSnapshotImageRefs() map[string]bool {
	type stale struct {
		id string
		gz []byte
	}
	var todo []stale
	if rows, err := s.db.Query(`SELECT c.item_id, c.content_gz FROM collect_snapshots c
		LEFT JOIN collect_snapshot_refs r ON r.item_id=c.item_id
		WHERE r.item_id IS NULL OR r.updated_at <> c.updated_at`); err == nil {
		for rows.Next() {
			var x stale
			if rows.Scan(&x.id, &x.gz) == nil {
				todo = append(todo, x)
			}
		}
		_ = rows.Close()
	}
	for _, x := range todo {
		html, _ := gzipDecompress(x.gz)
		seen := map[string]bool{}
		var shas []string
		for _, m := range CollectBlobURLRe.FindAllStringSubmatch(html, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				shas = append(shas, m[1])
				s.ensureCollectBlobMeta(CollectBlob{SHA256: m[1], Name: "image"})
			}
		}
		// Copy updated_at inside SQL so the comparison above matches exactly.
		_, _ = s.db.Exec(`INSERT INTO collect_snapshot_refs (item_id, updated_at, shas)
			SELECT item_id, updated_at, ? FROM collect_snapshots WHERE item_id=?
			ON CONFLICT(item_id) DO UPDATE SET updated_at=excluded.updated_at, shas=excluded.shas`, strings.Join(shas, " "), x.id)
	}
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT r.shas FROM collect_snapshot_refs r JOIN collect_snapshots c ON c.item_id=r.item_id AND c.updated_at=r.updated_at WHERE r.shas<>''`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			for _, sha := range strings.Fields(v) {
				out[sha] = true
			}
		}
	}
	return out
}

// DeleteCollectBlobRow forgets a blob (after its local file was removed).
func (s *Store) DeleteCollectBlobRow(sha string) error {
	_, err := s.db.Exec(`DELETE FROM collect_blobs WHERE sha256=?`, sha)
	return err
}

// ---------------------------------------------------------------- note links

// ListCollectNoteLinks returns the notes linked to an item, with titles of the notes that exist.
func (s *Store) ListCollectNoteLinks(itemID string) ([]CollectNoteLink, error) {
	rows, err := s.db.Query(`SELECT l.item_id, l.note_id, l.kind, l.created_at, COALESCE(n.title, '')
		FROM collect_note_links l LEFT JOIN notes_pages n ON n.id=l.note_id AND n.deleted_at IS NULL
		WHERE l.item_id=? ORDER BY l.created_at ASC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectNoteLink{}
	for rows.Next() {
		var l CollectNoteLink
		if err := rows.Scan(&l.ItemID, &l.NoteID, &l.Kind, &l.CreatedAt, &l.NoteTitle); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AddCollectDerivedNote records that noteID was generated from itemID (synced with the item).
func (s *Store) AddCollectDerivedNote(itemID, noteID string) error {
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO collect_note_links (item_id, note_id, kind, created_at) VALUES (?,?,?,?)`,
		itemID, noteID, CollectLinkDerived, time.Now().UTC()); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModCollect, "item", itemID, false)
	return nil
}

var collectDivRe = regexp.MustCompile(`data-collect="([A-Za-z0-9_-]{8,64})"`)

// CollectIDsInMarkdown returns the item IDs referenced by data-collect blocks.
func CollectIDsInMarkdown(content string) []string {
	var ids []string
	for _, m := range collectDivRe.FindAllStringSubmatch(content, -1) {
		ids = append(ids, m[1])
	}
	return sortedUnique(ids)
}

// RebuildCollectNoteEmbeds refreshes the local-only embed index for one note (regenerable, not synced).
func (s *Store) RebuildCollectNoteEmbeds(noteID, content string) {
	if noteID == "" {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM collect_note_links WHERE note_id=? AND kind=?`, noteID, CollectLinkEmbed)
	now := time.Now().UTC()
	for _, id := range CollectIDsInMarkdown(content) {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO collect_note_links (item_id, note_id, kind, created_at) VALUES (?,?,?,?)`, id, noteID, CollectLinkEmbed, now)
	}
}

// RebuildAllCollectNoteEmbeds rebuilds the embed index from every unlocked note.
func (s *Store) RebuildAllCollectNoteEmbeds() {
	_, _ = s.db.Exec(`DELETE FROM collect_note_links WHERE kind=?`, CollectLinkEmbed)
	rows, err := s.db.Query(`SELECT id, content FROM notes_pages WHERE deleted_at IS NULL AND lock_iter=0 AND content LIKE '%data-collect=%'`)
	if err != nil {
		return
	}
	type nc struct{ id, content string }
	var list []nc
	for rows.Next() {
		var x nc
		if rows.Scan(&x.id, &x.content) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	for _, x := range list {
		s.RebuildCollectNoteEmbeds(x.id, x.content)
	}
}

// DetachCollectNote drops the links of deleted notes: derived links are synced through their items.
func (s *Store) DetachCollectNote(noteIDs []string) {
	for _, nid := range noteIDs {
		var items []string
		if rows, err := s.db.Query(`SELECT item_id FROM collect_note_links WHERE note_id=? AND kind=?`, nid, CollectLinkDerived); err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					items = append(items, id)
				}
			}
			rows.Close()
		}
		_, _ = s.db.Exec(`DELETE FROM collect_note_links WHERE note_id=?`, nid)
		for _, id := range items {
			s.RecordSyncChange(SyncModCollect, "item", id, false)
		}
	}
}

// ---------------------------------------------------------------- full-text index (regenerable)

func (s *Store) reindexCollectItem(id string) {
	_, _ = s.db.Exec(`DELETE FROM collect_fts WHERE item_id=?`, id)
	_, _ = s.db.Exec(`INSERT INTO collect_fts (item_id, title, content, note, url, source_label, tags)
		SELECT i.id, i.title, i.content, i.note, i.url, i.source_label,
			COALESCE((SELECT group_concat(t.name, ' ') FROM collect_item_tags it JOIN collect_tags t ON t.id=it.tag_id WHERE it.item_id=i.id), '')
		FROM collect_items i WHERE i.id=?`, id)
}

// RebuildCollectFTS regenerates the whole search index.
func (s *Store) RebuildCollectFTS() error {
	if _, err := s.db.Exec(`DELETE FROM collect_fts`); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO collect_fts (item_id, title, content, note, url, source_label, tags)
		SELECT i.id, i.title, i.content, i.note, i.url, i.source_label,
			COALESCE((SELECT group_concat(t.name, ' ') FROM collect_item_tags it JOIN collect_tags t ON t.id=it.tag_id WHERE it.item_id=i.id), '')
		FROM collect_items i`)
	return err
}

// ---------------------------------------------------------------- sync (NO RecordSyncChange)

// CollectFileMeta is the portable file metadata carried with an item.
type CollectFileMeta struct {
	SHA256 string `json:"sha256"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
}

// CollectItemSync is the portable item payload (normalized: sorted tag IDs / note IDs, sorted meta keys,
// deterministic snapshot gzip, UTC second timestamps, no machine-local fields).
type CollectItemSync struct {
	Kind         string           `json:"kind"`
	Title        string           `json:"title"`
	URL          string           `json:"url"`
	Content      string           `json:"content"`
	Note         string           `json:"note"`
	Source       string           `json:"source"`
	SourceLabel  string           `json:"source_label"`
	Meta         map[string]any   `json:"meta"`
	File         *CollectFileMeta `json:"file,omitempty"`
	Pinned       bool             `json:"pinned"`
	Archived     bool             `json:"archived"`
	TagIDs       []string         `json:"tag_ids"`
	SnapshotGz   []byte           `json:"snapshot_gz,omitempty"`
	SnapshotLen  int              `json:"snapshot_len,omitempty"`
	DerivedNotes []string         `json:"derived_notes,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	DeletedAt    *time.Time       `json:"deleted_at,omitempty"` // in the recycle bin since
}

// CollectTagSync is the portable tag payload.
type CollectTagSync struct {
	Name      string `json:"name"`
	Color     string `json:"color"`
	SortOrder int    `json:"sort_order"`
}

func (s *Store) collectItemSyncFrom(it CollectItem) CollectItemSync {
	p := CollectItemSync{
		Kind: it.Kind, Title: it.Title, URL: it.URL, Content: it.Content, Note: it.Note, Source: it.Source,
		SourceLabel: it.SourceLabel, Meta: it.Meta, Pinned: it.Pinned, Archived: it.Archived,
		TagIDs: sortedUnique(it.TagIDs), CreatedAt: it.CreatedAt.UTC().Truncate(time.Second),
	}
	if it.DeletedAt != nil {
		t := it.DeletedAt.UTC().Truncate(time.Second)
		p.DeletedAt = &t
	}
	if p.Meta == nil {
		p.Meta = map[string]any{}
	}
	if it.FileSHA256 != "" {
		fm := &CollectFileMeta{SHA256: it.FileSHA256}
		if b, err := s.GetCollectBlob(it.FileSHA256); err == nil {
			fm.Name, fm.MIME, fm.Size = b.Name, b.MIME, b.Size
		}
		p.File = fm
	}
	if gz := s.getCollectSnapshotGz(it.ID); len(gz) > 0 {
		p.SnapshotGz = gz
		_ = s.db.QueryRow(`SELECT size FROM collect_snapshots WHERE item_id=?`, it.ID).Scan(&p.SnapshotLen)
	}
	if rows, err := s.db.Query(`SELECT note_id FROM collect_note_links WHERE item_id=? AND kind=? ORDER BY note_id`, it.ID, CollectLinkDerived); err == nil {
		for rows.Next() {
			var nid string
			if rows.Scan(&nid) == nil {
				p.DerivedNotes = append(p.DerivedNotes, nid)
			}
		}
		rows.Close()
	}
	return p
}

// ListCollectItemsForSync exports every item as (id, payload).
func (s *Store) ListCollectItemsForSync() (map[string]CollectItemSync, []string, error) {
	rows, err := s.db.Query(`SELECT ` + collectItemCols + ` FROM collect_items ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	var items []CollectItem
	for rows.Next() {
		it, err := scanCollectItem(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	tagMap := map[string][]string{}
	if trows, err := s.db.Query(`SELECT item_id, tag_id FROM collect_item_tags`); err == nil {
		for trows.Next() {
			var iid, tid string
			if trows.Scan(&iid, &tid) == nil {
				tagMap[iid] = append(tagMap[iid], tid)
			}
		}
		trows.Close()
	}
	out := make(map[string]CollectItemSync, len(items))
	order := make([]string, 0, len(items))
	for _, it := range items {
		it.TagIDs = tagMap[it.ID]
		out[it.ID] = s.collectItemSyncFrom(it)
		order = append(order, it.ID)
	}
	return out, order, nil
}

// GetCollectItemForSync returns one item payload or ErrNotFound.
func (s *Store) GetCollectItemForSync(id string) (*CollectItemSync, error) {
	it, err := scanCollectItem(s.db.QueryRow(`SELECT `+collectItemCols+` FROM collect_items WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	it.TagIDs = s.itemTagIDs(id)
	p := s.collectItemSyncFrom(it)
	return &p, nil
}

func (s *Store) itemTagIDs(id string) []string {
	var out []string
	rows, err := s.db.Query(`SELECT tag_id FROM collect_item_tags WHERE item_id=? ORDER BY tag_id`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			out = append(out, t)
		}
	}
	return out
}

// SyncUpsertCollectItem writes a remote item payload (tags, snapshot, derived links, blob metadata).
// Tag IDs pointing at tags not yet synced are kept (weak references; the tag record follows).
func (s *Store) SyncUpsertCollectItem(id string, p CollectItemSync) error {
	if p.Meta == nil {
		p.Meta = map[string]any{}
	}
	sha := ""
	if p.File != nil && sha256Re.MatchString(p.File.SHA256) {
		sha = p.File.SHA256
		// Metadata is last-writer-wins so both devices export identical file metadata (no ping-pong).
		s.ensureCollectBlobMeta(CollectBlob{SHA256: sha, Name: p.File.Name, MIME: p.File.MIME, Size: p.File.Size})
		_, _ = s.db.Exec(`UPDATE collect_blobs SET name=?, mime=?, size=? WHERE sha256=?`, clipCollect(p.File.Name, 255), clipCollect(p.File.MIME, 120), p.File.Size, sha)
	}
	created := p.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	var deleted any
	if p.DeletedAt != nil {
		deleted = p.DeletedAt.UTC()
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO collect_items (`+collectItemCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, title=excluded.title, url=excluded.url, url_norm=excluded.url_norm,
			content=excluded.content, note=excluded.note, source=excluded.source, source_label=excluded.source_label,
			meta=excluded.meta, file_sha256=excluded.file_sha256, pinned=excluded.pinned, archived=excluded.archived,
			created_at=excluded.created_at, updated_at=excluded.updated_at, deleted_at=excluded.deleted_at`,
		id, p.Kind, p.Title, p.URL, NormalizeCollectURL(p.URL), p.Content, p.Note, p.Source, p.SourceLabel, encodeMeta(p.Meta), sha,
		boolToInt(p.Pinned), boolToInt(p.Archived), created, now, deleted); err != nil {
		return err
	}
	if err := s.setItemTagsTx(tx, id, p.TagIDs); err != nil {
		return err
	}
	if len(p.SnapshotGz) > 0 {
		if _, err := tx.Exec(`INSERT INTO collect_snapshots (item_id, content_gz, size, updated_at) VALUES (?,?,?,?)
			ON CONFLICT(item_id) DO UPDATE SET content_gz=excluded.content_gz, size=excluded.size, updated_at=excluded.updated_at`,
			id, p.SnapshotGz, p.SnapshotLen, now); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`DELETE FROM collect_snapshots WHERE item_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collect_note_links WHERE item_id=? AND kind=?`, id, CollectLinkDerived); err != nil {
		return err
	}
	for _, nid := range sortedUnique(p.DerivedNotes) {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO collect_note_links (item_id, note_id, kind, created_at) VALUES (?,?,?,?)`, id, nid, CollectLinkDerived, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.reindexCollectItem(id)
	// The item is stored; a snapshot that cannot be indexed only stays out of search.
	_ = s.indexCollectSnapshot(id)
	return nil
}

// SyncDeleteCollectItem removes an item without emitting to the outbox.
func (s *Store) SyncDeleteCollectItem(id string) error {
	s.deleteCollectAI(id)
	err := s.deleteCollectItem(id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// ListCollectTagsForSync exports all tags.
func (s *Store) ListCollectTagsForSync() (map[string]CollectTagSync, []string, error) {
	rows, err := s.db.Query(`SELECT id, name, color, sort_order FROM collect_tags ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]CollectTagSync{}
	var order []string
	for rows.Next() {
		var id string
		var t CollectTagSync
		if err := rows.Scan(&id, &t.Name, &t.Color, &t.SortOrder); err != nil {
			return nil, nil, err
		}
		out[id] = t
		order = append(order, id)
	}
	return out, order, rows.Err()
}

// GetCollectTagForSync returns one tag payload.
func (s *Store) GetCollectTagForSync(id string) (*CollectTagSync, error) {
	t, err := s.getCollectTag(id)
	if err != nil {
		return nil, err
	}
	return &CollectTagSync{Name: t.Name, Color: t.Color, SortOrder: t.SortOrder}, nil
}

// SyncUpsertCollectTag writes a remote tag.
func (s *Store) SyncUpsertCollectTag(id string, t CollectTagSync) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(`INSERT INTO collect_tags (id, name, color, sort_order, created_at, updated_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, color=excluded.color, sort_order=excluded.sort_order, updated_at=excluded.updated_at`,
		id, t.Name, t.Color, t.SortOrder, now, now)
	if err == nil {
		for _, iid := range s.collectTagItems(id) {
			s.reindexCollectItem(iid)
		}
	}
	return err
}

// SyncDeleteCollectTag removes a tag and its links without emitting to the outbox.
func (s *Store) SyncDeleteCollectTag(id string) error {
	items := s.collectTagItems(id)
	if _, err := s.db.Exec(`DELETE FROM collect_tags WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM collect_item_tags WHERE tag_id=?`, id); err != nil {
		return err
	}
	for _, iid := range items {
		s.reindexCollectItem(iid)
	}
	return nil
}

// RebuildCollectIndexes regenerates FTS and the embed index (after a snapshot restore).
func (s *Store) RebuildCollectIndexes() {
	_ = s.RebuildCollectFTS()
	_ = s.IndexCollectSnapshots()
	s.RebuildAllCollectNoteEmbeds()
}

// ---------------------------------------------------------------- RSS starred migration

// MigrateRSSStarredToCollect copies every starred RSS article into the collect module once per device.
// Items use the deterministic ID UUIDv5("collect-source", "rss:"+RSSArticleSyncID) so two devices that
// migrate independently converge on the same entity. Idempotent; the marker is machine-local.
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
		if _, err := s.getCollectItemAny(CollectSourceItemID(src)); err == nil {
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
				_ = s.saveCollectSnapshot(it.ID, body)
				s.RecordSyncChange(SyncModCollect, "item", it.ID, false)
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
		content = clipCollect(a.Summary, 2000)
	}
	if kind == CollectKindLink && link == "" {
		// A link item needs a URL; fall back to text-with-source for articles without a page.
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

// CollectBlobOrphanSince returns when sha was first seen unreferenced (recording now on first sight).
func (s *Store) CollectBlobOrphanSince(sha string, now time.Time) time.Time {
	var t sql.NullTime
	_ = s.db.QueryRow(`SELECT orphan_at FROM collect_blobs WHERE sha256=?`, sha).Scan(&t)
	if t.Valid {
		return t.Time
	}
	_, _ = s.db.Exec(`UPDATE collect_blobs SET orphan_at=? WHERE sha256=?`, now.UTC(), sha)
	return now
}

// ClearCollectBlobOrphan marks sha referenced again.
func (s *Store) ClearCollectBlobOrphan(sha string) {
	_, _ = s.db.Exec(`UPDATE collect_blobs SET orphan_at=NULL WHERE sha256=? AND orphan_at IS NOT NULL`, sha)
}

// ListCollectItemsByBlob returns the items pointing at sha.
func (s *Store) ListCollectItemsByBlob(sha string) ([]CollectItem, error) {
	rows, err := s.db.Query(`SELECT `+collectItemCols+` FROM collect_items WHERE file_sha256=? AND deleted_at IS NULL ORDER BY created_at ASC`, sha)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CollectItem
	for rows.Next() {
		it, err := scanCollectItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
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
// The natural ID is a hash of (feed kind, feed URL, guid), so candidates matching the item's URL or title
// are checked first and the whole table only as a fallback. ErrNotFound when this device does not have
// the article (feed not subscribed here, or the article was pruned).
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
// It uses the article's cross-device natural source ("rss:<RSSArticleSyncID>") for provenance and
// back-navigation, while setting RandomID=true so multiple excerpts do not collide with each other
// or with collecting the whole article.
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

// CollectedRSSSources returns the set of rss:* sources that have a collect item (prune protection).
func (s *Store) CollectedRSSSources() map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT source FROM collect_items WHERE source LIKE 'rss:%' AND deleted_at IS NULL`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var src string
		if rows.Scan(&src) == nil {
			out[src] = true
		}
	}
	return out
}
