// 笔记仓储负责页面读写、层级约束与远端合并结果的持久化。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Note is one page of the notebook. Content is Markdown; pages nest through ParentID.
type Note struct {
	ID        string `json:"id"`
	ParentID  string `json:"parent_id"`
	Title     string `json:"title"`
	Icon      string `json:"icon"`
	Content   string `json:"content"`
	Pinned    bool   `json:"pinned"`
	SortOrder int    `json:"sort_order"`
	AIExclude bool   `json:"ai_exclude"`
	// 标签保持公开，标题和图标可以随正文保护。
	Tags []string `json:"tags"`
	// Locked notes keep their content sealed with a key derived from the note's own password
	// (see NoteLock); Content is then empty unless the caller unlocked it.
	Locked bool `json:"locked"`
	// Unlocked is set in responses whose Content of a locked note was decrypted for the caller.
	Unlocked bool `json:"unlocked,omitempty"`
	// 仅用于授权响应。持久化开关由密文版本决定，不能信任请求体声明。
	HideMetadata bool `json:"hide_metadata,omitempty"`
	// Excerpt is a plain-text preview of Content, filled by ListNotes (which omits Content).
	Excerpt       string     `json:"excerpt,omitempty"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty"`
	TrashBatch    string     `json:"trash_batch,omitempty"`
	TrashDevice   string     `json:"trash_device,omitempty"`
	RevisionCount int        `json:"revision_count,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// NotePublishTarget is a remembered destination for publishing a note to a deploy host.
type NotePublishTarget struct {
	ID              string     `json:"id"`
	NoteID          string     `json:"note_id"`
	HostID          string     `json:"host_id"`
	RemotePath      string     `json:"remote_path"`
	Format          string     `json:"format"` // md | html
	LastPublishedAt *time.Time `json:"last_published_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// NotePatch updates the non-nil fields of a note.
type NotePatch struct {
	Title     *string   `json:"title"`
	Icon      *string   `json:"icon"`
	Content   *string   `json:"content"`
	Pinned    *bool     `json:"pinned"`
	ParentID  *string   `json:"parent_id"`
	AIExclude *bool     `json:"ai_exclude"`
	Tags      *[]string `json:"tags"`
	// Sealed replaces the encrypted content of a locked note (set by the server, never decoded).
	Sealed []byte `json:"-"`
}

// NoteLock is the password protection of a note: Sealed is the AES-GCM ciphertext of the
// Markdown under a key derived from the password with PBKDF2-SHA256(Salt, Iter). The panel keeps
// no other copy, so a forgotten password cannot be recovered.
type NoteLock struct {
	Salt   []byte
	Iter   int
	Sealed []byte
	// AADID overrides the note ID bound into AES-GCM AAD (e.g. a sync conflict copy keeping the
	// original note's ciphertext intact without knowing its password). Empty means the note's own ID.
	AADID string
}

// ErrNoteLocked is returned when plain content is written to a password-protected note.
var ErrNoteLocked = errors.New("这篇笔记已加密，请先输入密码解锁")

const (
	maxNoteTitle   = 300
	maxNoteContent = 4 << 20 // 4 MiB of Markdown is far beyond any hand-written page
	excerptRunes   = 140
)

func (s *Store) migrateNotes() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS notes_pages (
	id TEXT PRIMARY KEY,
	parent_id TEXT REFERENCES notes_pages(id) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_parent ON notes_pages(parent_id);
CREATE INDEX IF NOT EXISTS idx_notes_updated ON notes_pages(updated_at);

CREATE TABLE IF NOT EXISTS notes_publish_targets (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL REFERENCES notes_pages(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	remote_path TEXT NOT NULL,
	format TEXT NOT NULL DEFAULT 'md',
	last_published_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_note_targets_note ON notes_publish_targets(note_id);
`)
	if err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"lock_iter", "INTEGER NOT NULL DEFAULT 0"},
		{"lock_salt", "BLOB"},
		{"lock_data", "BLOB"},
		{"lock_aad", "TEXT NOT NULL DEFAULT ''"},
		{"deleted_at", "DATETIME"},
		{"trash_batch", "TEXT NOT NULL DEFAULT ''"},
		{"trash_device", "TEXT NOT NULL DEFAULT ''"},
		{"ai_exclude", "INTEGER NOT NULL DEFAULT 0"},
		{"tags_json", "TEXT NOT NULL DEFAULT '[]'"},
	} {
		if err := s.ensureColumn("notes", c[0], c[1]); err != nil {
			return err
		}
	}
	// Local-only note revision history (explicitly excluded from multi-device sync per AGENTS.md 1.1-3).
	_, err = s.db.Exec(`
CREATE TABLE IF NOT EXISTS notes_revisions (
	id         TEXT PRIMARY KEY,
	note_id    TEXT NOT NULL,
	title      TEXT NOT NULL DEFAULT '',
	icon       TEXT NOT NULL DEFAULT '',
	content_gz BLOB,
	sealed     BLOB,
	hash       TEXT NOT NULL,
	kind       TEXT NOT NULL,
	label      TEXT NOT NULL DEFAULT '',
	size       INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_note_revisions_note ON notes_revisions(note_id, created_at);
CREATE INDEX IF NOT EXISTS idx_notes_deleted ON notes_pages(deleted_at);
CREATE INDEX IF NOT EXISTS idx_notes_trash_batch ON notes_pages(trash_batch);
`)
	if err != nil {
		return err
	}
	if err := s.migrateNoteAssets(); err != nil {
		return err
	}
	if err := s.migrateNoteDiagrams(); err != nil {
		return err
	}
	return s.migrateNoteLinks()
}

var (
	mdNoiseRe  = regexp.MustCompile("(?m)^\\s{0,3}(#{1,6}\\s+|>\\s?|[-*+]\\s+(\\[[ xX]\\]\\s+)?|\\d+[.)]\\s+|```.*$|\\|)")
	mdInlineRe = regexp.MustCompile("[*_`~]+|!?\\[([^\\]]*)\\]\\([^)]*\\)")
	mdEscapeRe = regexp.MustCompile(`\\([\[\]()*_#>~|\\-])`)
	spaceRe    = regexp.MustCompile(`\s+`)
	htmlTagRe  = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
)

// NoteExcerpt returns a short plain-text preview of Markdown content.
func NoteExcerpt(md string) string {
	if len(md) > 4000 {
		md = strings.ToValidUTF8(md[:4000], "")
	}
	return truncateRunes(plainMarkdown(md), excerptRunes)
}

// plainMarkdown strips Markdown and HTML markup and collapses whitespace.
func plainMarkdown(md string) string {
	t := htmlTagRe.ReplaceAllString(StripNoteLinks(md), "")
	t = mdNoiseRe.ReplaceAllString(t, "")
	t = mdInlineRe.ReplaceAllStringFunc(t, func(m string) string {
		if sub := mdInlineRe.FindStringSubmatch(m); len(sub) > 1 && sub[1] != "" {
			return sub[1]
		}
		return ""
	})
	return strings.TrimSpace(spaceRe.ReplaceAllString(mdEscapeRe.ReplaceAllString(t, "$1"), " "))
}

const noteCols = `id, COALESCE(parent_id, ''), title, icon, content, pinned, sort_order, ai_exclude, lock_iter > 0, deleted_at, COALESCE(trash_batch, ''), COALESCE(trash_device, ''), tags_json, created_at, updated_at`

// noteMetaCols 不读取 content 大字段，直接读取投影列 excerpt，用于万篇目录快速加载。
const noteMetaCols = `id, COALESCE(parent_id, ''), title, icon, COALESCE(excerpt, ''), pinned, sort_order, ai_exclude, lock_iter > 0, deleted_at, COALESCE(trash_batch, ''), COALESCE(trash_device, ''), tags_json, created_at, updated_at`

func scanNoteMeta(r rowScanner) (Note, error) {
	var n Note
	var del sql.NullTime
	var tags string
	err := r.Scan(&n.ID, &n.ParentID, &n.Title, &n.Icon, &n.Excerpt, &n.Pinned, &n.SortOrder, &n.AIExclude, &n.Locked, &del, &n.TrashBatch, &n.TrashDevice, &tags, &n.CreatedAt, &n.UpdatedAt)
	n.Tags = parseTagsJSON(tags)
	if n.Locked {
		n.Excerpt = ""
	}
	if del.Valid {
		t := del.Time.UTC()
		n.DeletedAt = &t
	}
	return n, err
}

func scanNote(r rowScanner) (Note, error) {
	var n Note
	var del sql.NullTime
	var tags string
	err := r.Scan(&n.ID, &n.ParentID, &n.Title, &n.Icon, &n.Content, &n.Pinned, &n.SortOrder, &n.AIExclude, &n.Locked, &del, &n.TrashBatch, &n.TrashDevice, &tags, &n.CreatedAt, &n.UpdatedAt)
	n.Tags = parseTagsJSON(tags)
	if del.Valid {
		t := del.Time.UTC()
		n.DeletedAt = &t
	}
	return n, err
}

// GetNoteLock returns the sealed content of a locked note (nil when the note has no password).
func (s *Store) GetNoteLock(id string) (*NoteLock, error) {
	var l NoteLock
	err := s.db.QueryRow(`SELECT lock_iter, COALESCE(lock_salt, x''), COALESCE(lock_data, x''), COALESCE(lock_aad, '') FROM notes_pages WHERE id=?`, id).Scan(&l.Iter, &l.Salt, &l.Sealed, &l.AADID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil || l.Iter == 0 {
		return nil, err
	}
	if l.AADID == id {
		l.AADID = ""
	}
	return &l, nil
}

// SetNoteLockAAD records the original note ID used as AES-GCM AAD on a locked note (used to
// self-heal legacy conflict copies whose lock_data was bound to the original note's ID).
func (s *Store) SetNoteLockAAD(id, aadID string) error {
	if aadID == id {
		aadID = ""
	}
	res, err := s.db.Exec(`UPDATE notes_pages SET lock_aad=? WHERE id=? AND lock_iter>0`, aadID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "note", id, false)
	return nil
}

// ListNoteIDsByLockSalt returns IDs of other locked notes sharing the same PBKDF2 iter and salt.
func (s *Store) ListNoteIDsByLockSalt(excludeID string, iter int, salt []byte) ([]string, error) {
	if iter <= 0 || len(salt) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT id FROM notes_pages WHERE id!=? AND lock_iter=? AND lock_salt=?`, excludeID, iter, salt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var nid string
		if err := rows.Scan(&nid); err != nil {
			return nil, err
		}
		out = append(out, nid)
	}
	return out, rows.Err()
}

// SetNoteLock protects a note (or changes its password): the plain content is erased and the
// sealed copy stored. Secure delete plus a WAL checkpoint keep the old plaintext from lingering
// in free pages or the write-ahead log.
func (s *Store) SetNoteLock(id string, l NoteLock) error {
	return s.SetNoteLocks(map[string]NoteLock{id: l})
}

// SetNoteLocks atomically seals one or more notes (e.g. a parent note and its descendants) in a
// single transaction, erasing plaintext content and checkpointing WAL afterwards.
func (s *Store) SetNoteLocks(locks map[string]NoteLock) error {
	return s.setNoteLocksWithAssets(locks, nil)
}

// setNoteLocksWithAssets 在单一事务中保存 locks（map[string]NoteLock，按页面标识索引的目标状态）及 plan（*attachmentMigration，可选的附件和历史变换）。
// 返回校验或存储错误；任一页面、文件元信息或修订写入失败时整批回滚，并发变动由迁移版本核验拒绝。
func (s *Store) setNoteLocksWithAssets(locks map[string]NoteLock, plan *attachmentMigration) error {
	if len(locks) == 0 {
		return nil
	}
	for _, l := range locks {
		if l.Iter <= 0 || len(l.Salt) == 0 || len(l.Sealed) == 0 {
			return errors.New("invalid note lock")
		}
	}
	hasExcerpt := s.hasExcerptColumn()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := plan.write(tx); err != nil {
		return err
	}
	now := time.Now().UTC()
	for id, l := range locks {
		aad := l.AADID
		if aad == id {
			aad = ""
		}
		var res sql.Result
		var err error
		if hasExcerpt {
			res, err = tx.Exec(`UPDATE notes_pages SET content='', excerpt='', lock_iter=?, lock_salt=?, lock_data=?, lock_aad=?, updated_at=? WHERE id=?`, l.Iter, l.Salt, l.Sealed, aad, now, id)
		} else {
			res, err = tx.Exec(`UPDATE notes_pages SET content='', lock_iter=?, lock_salt=?, lock_data=?, lock_aad=?, updated_at=? WHERE id=?`, l.Iter, l.Salt, l.Sealed, aad, now, id)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	ids := make([]string, 0, len(locks))
	for id := range locks {
		ids = append(ids, id)
		s.rebuildNoteLinks(id, "")
		s.RecordSyncChange(SyncModNotes, "note", id, false)
	}
	// Purge any pre-lock plaintext AI digests so locked note summaries do not linger in SQLite/sync.
	s.purgeDigests(ids, false)
	return nil
}

// ClearNoteLock removes the password and stores content in plain text again.
func (s *Store) ClearNoteLock(id, content string) error {
	return s.ClearNoteLocks(map[string]string{id: content})
}

// ClearNoteLocks atomically removes passwords from one or more notes and restores their plaintext.
func (s *Store) ClearNoteLocks(plains map[string]string) error {
	return s.clearNoteLocksWithAssets(plains, nil)
}

// clearNoteLocksWithAssets 在单一事务中保存 plains（map[string]string，按页面标识索引的目标状态）及 plan（*attachmentMigration，可选的附件和历史变换）。
// 返回校验或存储错误；任一页面、文件元信息或修订写入失败时整批回滚，并发变动由迁移版本核验拒绝。
func (s *Store) clearNoteLocksWithAssets(plains map[string]string, plan *attachmentMigration) error {
	if len(plains) == 0 {
		return nil
	}
	for _, content := range plains {
		if len(content) > maxNoteContent {
			return errors.New("笔记内容过大（上限 4 MB）")
		}
	}
	hasExcerpt := s.hasExcerptColumn()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := plan.write(tx); err != nil {
		return err
	}
	now := time.Now().UTC()
	for id, content := range plains {
		var res sql.Result
		var err error
		if hasExcerpt {
			res, err = tx.Exec(`UPDATE notes_pages SET content=?, excerpt=?, lock_iter=0, lock_salt=NULL, lock_data=NULL, lock_aad='', updated_at=? WHERE id=?`, content, NoteExcerpt(content), now, id)
		} else {
			res, err = tx.Exec(`UPDATE notes_pages SET content=?, lock_iter=0, lock_salt=NULL, lock_data=NULL, lock_aad='', updated_at=? WHERE id=?`, content, now, id)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for id, content := range plains {
		s.rebuildNoteLinks(id, content)
		s.RecordSyncChange(SyncModNotes, "note", id, false)
	}
	return nil
}

// CreateLockedNote inserts a new note already sealed under l so plaintext never touches disk.
// Caller must set n.ID (used as AES-GCM AAD when sealing l.Sealed).
func (s *Store) CreateLockedNote(n Note, l NoteLock) (*Note, error) {
	if n.ID == "" {
		return nil, errors.New("missing note id")
	}
	if l.Iter <= 0 || len(l.Salt) == 0 || len(l.Sealed) == 0 {
		return nil, errors.New("invalid note lock")
	}
	if len(l.Sealed) > maxNoteContent+2048 {
		return nil, errors.New("笔记内容过大（上限 4 MB）")
	}
	n.Content = ""
	if metadataSealed(l.Sealed) {
		n.Title, n.Icon = hiddenNoteTitle, ""
	}
	if err := validateNote(&n); err != nil {
		return nil, err
	}
	if err := s.checkParent(n.ID, n.ParentID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	n.Locked = true
	n.Tags = NormalizeNoteTags(n.Tags)
	if n.SortOrder == 0 {
		n.SortOrder = s.nextNoteSort(n.ParentID)
	}
	n.CreatedAt, n.UpdatedAt = now, now
	aad := l.AADID
	if aad == n.ID {
		aad = ""
	}
	_, err := s.db.Exec(
		`INSERT INTO notes_pages (id, parent_id, title, icon, content, pinned, sort_order, ai_exclude, lock_iter, lock_salt, lock_data, lock_aad, tags_json, created_at, updated_at) VALUES (?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, nullID(n.ParentID), n.Title, n.Icon, n.Pinned, n.SortOrder, n.AIExclude, l.Iter, l.Salt, l.Sealed, aad, marshalNoteTags(n.Tags), n.CreatedAt, n.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "note", n.ID, false)
	return &n, nil
}

// NoteSubtreeIDs returns id and all of its descendants.
func (s *Store) NoteSubtreeIDs(id string) ([]string, error) {
	return s.noteSubtree(id)
}

// FindLockedAncestor walks from startID upward through parent_id (including startID itself)
// and returns the nearest locked note, or nil if none of the ancestors are locked.
func (s *Store) FindLockedAncestor(startID string) (*Note, error) {
	cur := startID
	for depth := 0; cur != "" && depth <= 64; depth++ {
		n, err := s.GetNote(cur)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if n.Locked {
			return n, nil
		}
		cur = n.ParentID
	}
	return nil, nil
}

func nullID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// ListNotes returns every active (non-trashed) note (or those whose title/content contains q)
// without Content but with an Excerpt (around the match when searching), most recently updated first. "tag:x" terms in q filter by tag.
func (s *Store) ListNotes(q string) ([]Note, error) {
	qTrim := strings.TrimSpace(q)
	if qTrim == "" && s.hasExcerptColumn() {
		// 热路径：无搜索词且已跑 v2 迁移时仅读取元数据与 excerpt 投影列，完全跳过正文扫描。
		rows, err := s.db.Query(`SELECT ` + noteMetaCols + ` FROM notes_pages WHERE deleted_at IS NULL ORDER BY updated_at DESC`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []Note{}
		for rows.Next() {
			n, err := scanNoteMeta(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, rows.Err()
	}
	query := `SELECT ` + noteCols + ` FROM notes_pages WHERE deleted_at IS NULL`
	var args []any
	q, tags := splitTagQuery(qTrim)
	if q != "" {
		query += ` AND (title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\')`
		args = append(args, likeArg(q), likeArg(q))
	}
	query += ` ORDER BY updated_at DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		if !hasAllTags(n.Tags, tags) {
			continue
		}
		if n.Locked {
			n.Excerpt = ""
		} else {
			n.Excerpt = NoteSearchSnippet(n.Content, q)
		}
		n.Content = ""
		out = append(out, n)
	}
	return out, rows.Err()
}

// NoteTreePage 描述目录按需分页结果。
type NoteTreePage struct {
	ChildCounts map[string]int `json:"child_counts,omitempty"`
	Items       []Note         `json:"items"`
	Total       int            `json:"total"`
	NextCursor  string         `json:"next_cursor,omitempty"`
	HasMore     bool           `json:"has_more"`
}

// ListNotesPaged 分页读取指定父目录（parentID="" 表示根层，parentID="*" 表示全库）的活跃笔记元数据。
// 仅查询 noteMetaCols 投影列，不触碰正文。
func (s *Store) ListNotesPaged(parentID string, offset, limit int) (NoteTreePage, error) {
	return s.listNotePage(context.Background(), parentID, offset, limit, "", "", "")
}

// listNotePage 按 parentID、排序 sortKey、标签 tag 或目标 ids 加载目录。offset、limit 为整数分页，ctx 支持取消。
// 返回元数据页和数据库错误。各次读取不持写锁；实时更新触发前端失效并按 ID 去重，允许计数短暂滞后。
func (s *Store) listNotePage(ctx context.Context, parentID string, offset, limit int, sortKey, tag, ids string) (NoteTreePage, error) {

	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	where := `deleted_at IS NULL`
	var args []any
	switch parentID {
	case "*":
		// 全库分页
	case "":
		where += ` AND parent_id IS NULL`
	default:
		where += ` AND parent_id = ?`
		args = append(args, parentID)
	}
	if ids != "" {
		// 深链和恢复页签仅解析目标及祖先。UNION 防止同步产生的目录环造成无限递归。
		raw, _ := json.Marshal(strings.Split(ids, ","))
		where = `+deleted_at IS NULL AND id IN (WITH RECURSIVE path(id) AS (SELECT value FROM json_each(?) UNION SELECT n.parent_id FROM notes_pages n JOIN path ON path.id=n.id WHERE n.parent_id IS NOT NULL) SELECT id FROM path)`
		args = []any{string(raw)}
	}
	if tag != "" {
		where += ` AND lock_iter=0 AND EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(tags_json) THEN tags_json ELSE '[]' END) WHERE value=? COLLATE NOCASE)`
		args = append(args, tag)
	}
	var total int
	counts, err := s.db.QueryContext(ctx, `SELECT COUNT(*) FROM notes_pages WHERE `+where, args...)
	if err != nil {
		return NoteTreePage{}, err
	}
	if counts.Next() {
		err = counts.Scan(&total)
	}
	counts.Close()
	if err == nil {
		err = counts.Err()
	}
	if err != nil {
		return NoteTreePage{}, err
	}
	qArgs := append(append([]any{}, args...), limit, offset)
	useMeta := s.hasExcerptColumn()
	selectCols := noteCols
	if useMeta {
		selectCols = noteMetaCols
	}
	order := "sort_order ASC,updated_at DESC"
	switch sortKey {
	case "updated_desc":
		order = "updated_at DESC"
	case "created_asc":
		order = "created_at ASC"
	case "created_desc":
		order = "created_at DESC"
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+selectCols+` FROM notes_pages WHERE `+where+` ORDER BY pinned DESC, `+order+`, id ASC LIMIT ? OFFSET ?`,
		qArgs...,
	)
	if err != nil {
		return NoteTreePage{}, err
	}
	defer rows.Close()
	items := []Note{}
	for rows.Next() {
		var n Note
		if useMeta {
			n, err = scanNoteMeta(rows)
		} else {
			n, err = scanNote(rows)
			if err == nil {
				if !n.Locked {
					n.Excerpt = NoteExcerpt(n.Content)
				}
				n.Content = ""
			}
		}
		if err != nil {
			return NoteTreePage{}, err
		}
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		return NoteTreePage{}, err
	}
	// 只为本页节点批量查询子项数，禁止逐条查询或预取所有后代。
	childCounts := map[string]int{}
	if parentID != "*" || ids != "" {
		keys := make([]string, len(items))
		for i, n := range items {
			keys[i] = n.ID
		}
		raw, _ := json.Marshal(keys)
		children, err := s.db.QueryContext(ctx, `SELECT parent_id,COUNT(*) FROM notes_pages WHERE deleted_at IS NULL AND parent_id IN (SELECT value FROM json_each(?)) GROUP BY parent_id`, string(raw))
		if err != nil {
			return NoteTreePage{}, err
		}
		defer children.Close()
		for children.Next() {
			var id string
			var n int
			if err := children.Scan(&id, &n); err != nil {
				return NoteTreePage{}, err
			}
			childCounts[id] = n
		}
		if err := children.Err(); err != nil {
			return NoteTreePage{}, err
		}
	}
	nextOffset := offset + len(items)
	hasMore := nextOffset < total
	nextCursor := ""
	if hasMore {
		nextCursor = fmt.Sprintf("%d", nextOffset)
	}
	return NoteTreePage{
		ChildCounts: childCounts,
		Items:       items,
		Total:       total,
		NextCursor:  nextCursor,
		HasMore:     hasMore,
	}, nil
}

// GetNote returns one note with its content.
func (s *Store) GetNote(id string) (*Note, error) {
	n, err := scanNote(s.db.QueryRow(`SELECT `+noteCols+` FROM notes_pages WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func validateNote(n *Note) error {
	n.Title = strings.TrimSpace(n.Title)
	if len([]rune(n.Title)) > maxNoteTitle {
		return fmt.Errorf("标题不能超过 %d 个字符", maxNoteTitle)
	}
	if len(n.Content) > maxNoteContent {
		return errors.New("笔记内容过大（上限 4 MB）")
	}
	if len([]rune(n.Icon)) > 8 {
		return errors.New("图标只能是一个表情符号")
	}
	return nil
}

// checkParent verifies that parentID exists and is not id itself or one of its descendants.
func (s *Store) checkParent(id, parentID string) error {
	if parentID == "" {
		return nil
	}
	cur := parentID
	for depth := 0; cur != ""; depth++ {
		if cur == id {
			return errors.New("不能把页面移动到它自己或它的子页面下")
		}
		if depth > 64 {
			return errors.New("页面层级过深")
		}
		var next sql.NullString
		var delAt sql.NullTime
		err := s.db.QueryRow(`SELECT parent_id, deleted_at FROM notes_pages WHERE id=?`, cur).Scan(&next, &delAt)
		if errors.Is(err, sql.ErrNoRows) || delAt.Valid {
			return errors.New("上级页面不存在")
		}
		if err != nil {
			return err
		}
		cur = next.String
	}
	return nil
}

// CreateNote inserts n and returns it with ID and timestamps set.
func (s *Store) CreateNote(n Note) (*Note, error) {
	n.ID = uuid.NewString()
	if n.SortOrder == 0 {
		n.SortOrder = s.nextNoteSort(n.ParentID)
	}
	return s.CreateNoteWithID(n)
}

// CreateNoteWithID inserts n using caller-provided deterministic ID (or generates one if empty).
func (s *Store) CreateNoteWithID(n Note) (*Note, error) {
	if err := validateNote(&n); err != nil {
		return nil, err
	}
	if n.ID == "" {
		n.ID = uuid.NewString()
	}
	n.Locked = false // a password is set afterwards with SetNoteLock
	if err := s.checkParent(n.ID, n.ParentID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if n.CreatedAt.IsZero() {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	n.Tags = NormalizeNoteTags(n.Tags)
	n.Excerpt = NoteExcerpt(n.Content)
	var err error
	if s.hasExcerptColumn() {
		_, err = s.db.Exec(`INSERT INTO notes_pages (id, parent_id, title, icon, content, excerpt, pinned, sort_order, ai_exclude, tags_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.ID, nullID(n.ParentID), n.Title, n.Icon, n.Content, n.Excerpt, n.Pinned, n.SortOrder, n.AIExclude, marshalNoteTags(n.Tags), n.CreatedAt, n.UpdatedAt)
	} else {
		_, err = s.db.Exec(`INSERT INTO notes_pages (id, parent_id, title, icon, content, pinned, sort_order, ai_exclude, tags_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.ID, nullID(n.ParentID), n.Title, n.Icon, n.Content, n.Pinned, n.SortOrder, n.AIExclude, marshalNoteTags(n.Tags), n.CreatedAt, n.UpdatedAt)
	}
	if err != nil {
		return nil, err
	}
	s.rebuildNoteLinks(n.ID, n.Content)
	s.RecordSyncChange(SyncModNotes, "note", n.ID, false)
	return &n, nil
}

// UpdateNote applies p to the note and returns the result.
// If no field actually changed, returns the existing note without bumping updated_at or emitting sync changes.
func (s *Store) UpdateNote(id string, p NotePatch) (*Note, error) {
	n, err := s.GetNote(id)
	if err != nil {
		return nil, err
	}
	// 目录批处理不能通过写公开列重命名隐藏页。授权编辑已将标题和图标写入密文。
	if n.Locked && (p.Title != nil || p.Icon != nil) {
		l, e := s.GetNoteLock(id)
		if e != nil {
			return nil, e
		}
		if l != nil && metadataSealed(l.Sealed) {
			if !metadataSealed(p.Sealed) {
				return nil, errLocked
			}
			p.Title, p.Icon = nil, nil
		}
	}
	changed := false
	if p.Title != nil {
		if *p.Title != n.Title {
			changed = true
		}
		n.Title = *p.Title
	}
	if p.Icon != nil {
		trimmed := strings.TrimSpace(*p.Icon)
		if trimmed != n.Icon {
			changed = true
		}
		n.Icon = trimmed
	}
	if p.Content != nil {
		if n.Locked {
			return nil, ErrNoteLocked
		}
		if *p.Content != n.Content {
			changed = true
		}
		n.Content = *p.Content
	}
	if p.Sealed != nil {
		if !n.Locked {
			return nil, errors.New("笔记没有设置密码")
		}
		if len(p.Sealed) > maxNoteContent+2048 {
			return nil, errors.New("笔记内容过大（上限 4 MB）")
		}
		changed = true
	}
	if p.Pinned != nil {
		if *p.Pinned != n.Pinned {
			changed = true
		}
		n.Pinned = *p.Pinned
	}
	if p.Tags != nil {
		tags := NormalizeNoteTags(*p.Tags)
		if strings.Join(tags, ",") != strings.Join(n.Tags, ",") {
			changed = true
		}
		n.Tags = tags
	}
	aiExcludeTurnedOn := false
	if p.AIExclude != nil {
		if *p.AIExclude != n.AIExclude {
			changed = true
			if *p.AIExclude {
				aiExcludeTurnedOn = true
			}
		}
		n.AIExclude = *p.AIExclude
	}
	parentChanged := false
	if p.ParentID != nil && *p.ParentID != n.ParentID {
		if err := s.checkParent(id, *p.ParentID); err != nil {
			return nil, err
		}
		n.ParentID = *p.ParentID
		parentChanged = true
		changed = true
	}
	if err := validateNote(n); err != nil {
		return nil, err
	}
	if !changed {
		return n, nil
	}
	now := time.Now().UTC()
	// Guarantee UpdatedAt advances by at least 1ms so optimistic-concurrency checks (sameVersion at
	// millisecond precision) never treat back-to-back sub-millisecond writes as the same version.
	if !now.Truncate(time.Millisecond).After(n.UpdatedAt.Truncate(time.Millisecond)) {
		now = n.UpdatedAt.Truncate(time.Millisecond).Add(time.Millisecond)
	}
	n.UpdatedAt = now
	hasExcerpt := s.hasExcerptColumn()
	if p.Sealed != nil {
		if hasExcerpt {
			_, err = s.db.Exec(`UPDATE notes_pages SET parent_id=?, title=?, icon=?, excerpt='', pinned=?, ai_exclude=?, tags_json=?, lock_data=?, lock_aad='', updated_at=? WHERE id=?`,
				nullID(n.ParentID), n.Title, n.Icon, n.Pinned, n.AIExclude, marshalNoteTags(n.Tags), p.Sealed, n.UpdatedAt, id)
		} else {
			_, err = s.db.Exec(`UPDATE notes_pages SET parent_id=?, title=?, icon=?, pinned=?, ai_exclude=?, tags_json=?, lock_data=?, lock_aad='', updated_at=? WHERE id=?`,
				nullID(n.ParentID), n.Title, n.Icon, n.Pinned, n.AIExclude, marshalNoteTags(n.Tags), p.Sealed, n.UpdatedAt, id)
		}
	} else {
		n.Excerpt = NoteExcerpt(n.Content)
		if hasExcerpt {
			_, err = s.db.Exec(`UPDATE notes_pages SET parent_id=?, title=?, icon=?, content=?, excerpt=?, pinned=?, ai_exclude=?, tags_json=?, updated_at=? WHERE id=?`,
				nullID(n.ParentID), n.Title, n.Icon, n.Content, n.Excerpt, n.Pinned, n.AIExclude, marshalNoteTags(n.Tags), n.UpdatedAt, id)
		} else {
			_, err = s.db.Exec(`UPDATE notes_pages SET parent_id=?, title=?, icon=?, content=?, pinned=?, ai_exclude=?, tags_json=?, updated_at=? WHERE id=?`,
				nullID(n.ParentID), n.Title, n.Icon, n.Content, n.Pinned, n.AIExclude, marshalNoteTags(n.Tags), n.UpdatedAt, id)
		}
	}
	if err != nil {
		return nil, err
	}
	if p.Content != nil {
		s.rebuildNoteLinks(id, n.Content)
	}
	s.RecordSyncChange(SyncModNotes, "note", id, false)
	needPurgeDigests := aiExcludeTurnedOn
	if !needPurgeDigests && parentChanged && n.ParentID != "" {
		if excl, err := s.ListAIExcludedNoteIDs(); err == nil && excl[id] {
			needPurgeDigests = true
		}
	}
	if needPurgeDigests {
		if subIDs, err := s.noteSubtree(id); err == nil {
			s.purgeDigests(subIDs, false)
		}
	}
	return n, nil
}

// DeleteNote removes the note, its sub-pages and their publish targets (remote files are left
// alone). Cross-module weak references are cleared via StoreHooks. Returns how many pages went.
func (s *Store) DeleteNote(id string) (int, error) {
	ids, err := s.noteSubtree(id)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM notes_pages WHERE id=?`, id) // children cascade
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, nid := range ids {
		s.RecordSyncChange(SyncModNotes, "note", nid, true)
	}
	s.purgeDigests(ids, false)
	s.notifyNotesPurged(ids, true)
	return len(ids), nil
}

// NoteSyncRow is the complete portable representation of a note (including password lock ciphertext and trash state).
type NoteSyncRow struct {
	ID          string     `json:"id"`
	ParentID    string     `json:"parent_id"`
	Title       string     `json:"title"`
	Icon        string     `json:"icon"`
	Content     string     `json:"content"`
	Pinned      bool       `json:"pinned"`
	SortOrder   int        `json:"sort_order"`
	AIExclude   bool       `json:"ai_exclude,omitempty"`
	Tags        []string   `json:"tags,omitempty"`
	LockIter    int        `json:"lock_iter,omitempty"`
	LockSalt    []byte     `json:"lock_salt,omitempty"`
	LockData    []byte     `json:"lock_data,omitempty"`
	LockAAD     string     `json:"lock_aad,omitempty"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"`
	TrashBatch  string     `json:"trash_batch,omitempty"`
	TrashDevice string     `json:"trash_device,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// ListAllNotesForSync returns all notes (including trashed notes) with full content and lock ciphertext (parents before children).
func (s *Store) ListAllNotesForSync() ([]NoteSyncRow, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(parent_id, ''), title, icon, content, pinned, sort_order, ai_exclude, lock_iter, COALESCE(lock_salt, x''), COALESCE(lock_data, x''), COALESCE(lock_aad, ''), deleted_at, COALESCE(trash_batch, ''), COALESCE(trash_device, ''), tags_json, created_at, updated_at FROM notes_pages ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []NoteSyncRow
	for rows.Next() {
		var r NoteSyncRow
		var del sql.NullTime
		var tags string
		if err := rows.Scan(&r.ID, &r.ParentID, &r.Title, &r.Icon, &r.Content, &r.Pinned, &r.SortOrder, &r.AIExclude, &r.LockIter, &r.LockSalt, &r.LockData, &r.LockAAD, &del, &r.TrashBatch, &r.TrashDevice, &tags, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Tags = NormalizeNoteTags(parseTagsJSON(tags))
		if del.Valid {
			t := del.Time.UTC()
			r.DeletedAt = &t
		}
		if r.LockIter == 0 {
			r.LockSalt, r.LockData, r.LockAAD = nil, nil, ""
		} else if r.LockAAD == r.ID {
			r.LockAAD = ""
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Topological sort so parents always precede children.
	byID := map[string]NoteSyncRow{}
	for _, n := range all {
		byID[n.ID] = n
	}
	visited := map[string]bool{}
	ordered := make([]NoteSyncRow, 0, len(all))
	var visit func(id string)
	visit = func(id string) {
		if visited[id] {
			return
		}
		n, ok := byID[id]
		if !ok {
			return
		}
		visited[id] = true
		if n.ParentID != "" && !visited[n.ParentID] {
			visit(n.ParentID)
		}
		ordered = append(ordered, n)
	}
	for _, n := range all {
		visit(n.ID)
	}
	return ordered, nil
}

// GetNoteForSync returns one note with full content and lock ciphertext, or ErrNotFound.
func (s *Store) GetNoteForSync(id string) (*NoteSyncRow, error) {
	var r NoteSyncRow
	var del sql.NullTime
	var tags string
	err := s.db.QueryRow(`SELECT id, COALESCE(parent_id, ''), title, icon, content, pinned, sort_order, ai_exclude, lock_iter, COALESCE(lock_salt, x''), COALESCE(lock_data, x''), COALESCE(lock_aad, ''), deleted_at, COALESCE(trash_batch, ''), COALESCE(trash_device, ''), tags_json, created_at, updated_at FROM notes_pages WHERE id=?`, id).
		Scan(&r.ID, &r.ParentID, &r.Title, &r.Icon, &r.Content, &r.Pinned, &r.SortOrder, &r.AIExclude, &r.LockIter, &r.LockSalt, &r.LockData, &r.LockAAD, &del, &r.TrashBatch, &r.TrashDevice, &tags, &r.CreatedAt, &r.UpdatedAt)
	r.Tags = NormalizeNoteTags(parseTagsJSON(tags))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if del.Valid {
		t := del.Time.UTC()
		r.DeletedAt = &t
	}
	if r.LockIter == 0 {
		r.LockSalt, r.LockData, r.LockAAD = nil, nil, ""
	} else if r.LockAAD == r.ID {
		r.LockAAD = ""
	}
	return &r, nil
}

// SyncUpsertNote 将同步合并或快照恢复选定的 r（NoteSyncRow）写入本机，不产生新的同步事件。
// 成功返回 nil，写入或事务失败返回相应错误。父节点缺失或会形成循环时将笔记挂到根目录。
func (s *Store) SyncUpsertNote(r NoteSyncRow) error {
	parentID := r.ParentID
	if parentID != "" {
		if parentID == r.ID {
			parentID = ""
		} else {
			var exists int
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM notes_pages WHERE id=?`, parentID).Scan(&exists)
			if exists == 0 {
				parentID = ""
			} else {
				// 两端离线改动父节点可能形成多级环，沿祖先链检查并限制异常数据的遍历深度。
				cur := parentID
				for depth := 0; cur != "" && depth < 128; depth++ {
					if cur == r.ID {
						parentID = ""
						break
					}
					var next sql.NullString
					if err := s.db.QueryRow(`SELECT parent_id FROM notes_pages WHERE id=?`, cur).Scan(&next); err != nil || !next.Valid {
						break
					}
					cur = next.String
				}
			}
		}
	}
	now := time.Now().UTC()
	// 旧载荷可能没有创建时间。此时仅新插入的笔记使用当前时间，已有笔记保留原值。
	hasCreatedAt := !r.CreatedAt.IsZero()
	if !hasCreatedAt {
		r.CreatedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}
	var saltArg, dataArg any
	lockAAD := r.LockAAD
	if r.LockIter > 0 && len(r.LockSalt) > 0 && len(r.LockData) > 0 {
		saltArg, dataArg = r.LockSalt, r.LockData
		// 旧客户端或同步冲突可能附带旧值，隐藏密文的公开列一律使用占位符。
		if metadataSealed(r.LockData) {
			r.Title, r.Icon = hiddenNoteTitle, ""
		}
		r.Content = ""
		if lockAAD == r.ID {
			lockAAD = ""
		}
	} else {
		r.LockIter = 0
		lockAAD = ""
	}
	var delArg any
	if r.DeletedAt != nil && !r.DeletedAt.IsZero() {
		delArg = r.DeletedAt.UTC()
	}
	excerpt := ""
	if r.LockIter == 0 {
		excerpt = NoteExcerpt(r.Content)
	}
	// 每日笔记可能在两端以同一 ID 跨秒创建。创建时间参与同步哈希，两种表结构都必须
	// 写入合并结果的时间，避免下轮导出把本机旧时间误判为编辑。由 remoteExec 在同一事务
	// 内抑制本地投递并原子更新，是否保留旧值由 SQLite 判定，无需额外读锁。
	var err error
	if s.hasExcerptColumn() {
		_, err = s.remoteExec(`
		INSERT INTO notes_pages (id, parent_id, title, icon, content, excerpt, pinned, sort_order, ai_exclude, lock_iter, lock_salt, lock_data, lock_aad, deleted_at, trash_batch, trash_device, tags_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id=excluded.parent_id, title=excluded.title, icon=excluded.icon, content=excluded.content, excerpt=excluded.excerpt,
			pinned=excluded.pinned, sort_order=excluded.sort_order, ai_exclude=excluded.ai_exclude,
			lock_iter=excluded.lock_iter, lock_salt=excluded.lock_salt, lock_data=excluded.lock_data, lock_aad=excluded.lock_aad,
			deleted_at=excluded.deleted_at, trash_batch=excluded.trash_batch, trash_device=excluded.trash_device, tags_json=excluded.tags_json,
			created_at=CASE WHEN ? THEN excluded.created_at ELSE notes_pages.created_at END,
			updated_at=excluded.updated_at
	`, r.ID, nullID(parentID), r.Title, r.Icon, r.Content, excerpt, r.Pinned, r.SortOrder, r.AIExclude, r.LockIter, saltArg, dataArg, lockAAD, delArg, r.TrashBatch, r.TrashDevice, marshalNoteTags(r.Tags), r.CreatedAt.UTC(), r.UpdatedAt.UTC(), hasCreatedAt)
	} else {
		_, err = s.remoteExec(`
		INSERT INTO notes_pages (id, parent_id, title, icon, content, pinned, sort_order, ai_exclude, lock_iter, lock_salt, lock_data, lock_aad, deleted_at, trash_batch, trash_device, tags_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id=excluded.parent_id, title=excluded.title, icon=excluded.icon, content=excluded.content,
			pinned=excluded.pinned, sort_order=excluded.sort_order, ai_exclude=excluded.ai_exclude,
			lock_iter=excluded.lock_iter, lock_salt=excluded.lock_salt, lock_data=excluded.lock_data, lock_aad=excluded.lock_aad,
			deleted_at=excluded.deleted_at, trash_batch=excluded.trash_batch, trash_device=excluded.trash_device, tags_json=excluded.tags_json,
			created_at=CASE WHEN ? THEN excluded.created_at ELSE notes_pages.created_at END,
			updated_at=excluded.updated_at
	`, r.ID, nullID(parentID), r.Title, r.Icon, r.Content, r.Pinned, r.SortOrder, r.AIExclude, r.LockIter, saltArg, dataArg, lockAAD, delArg, r.TrashBatch, r.TrashDevice, marshalNoteTags(r.Tags), r.CreatedAt.UTC(), r.UpdatedAt.UTC(), hasCreatedAt)
	}
	if err == nil {
		// 链接索引只在本机重建，加密笔记的正文已清空，不会将明文写入索引。
		s.rebuildNoteLinks(r.ID, r.Content)
	}
	if err == nil && r.LockIter == 0 {
		// Local-only regenerable index updates (e.g. data-collect / warning embeds, never synced).
		s.notifyContentChanged(r.ID, r.Content, true)
	}
	if err == nil && (r.AIExclude || (r.DeletedAt != nil && !r.DeletedAt.IsZero())) {
		// Local cleanup without re-emitting sync outbox: never retain stale digests for excluded/trashed notes.
		if r.AIExclude {
			if subIDs, serr := s.noteSubtree(r.ID); serr == nil {
				s.purgeDigests(subIDs, true)
			}
		} else {
			s.purgeDigests([]string{r.ID}, true)
		}
	}
	return err
}

// SyncDeleteNote removes a note from sync without emitting to sync_outbox.
func (s *Store) SyncDeleteNote(id string) error {
	_, err := s.remoteExec(`DELETE FROM notes_pages WHERE id=?`, id)
	if err == nil {
		s.purgeDigests([]string{id}, true)
		s.notifyNotesPurged([]string{id}, false)
	}
	return err
}

// SetNoteAIExclude toggles ai_exclude on a note. When exclude=true, any existing AI digests in
// the note's subtree are purged and ai_user_profile is marked for rebuild.
func (s *Store) SetNoteAIExclude(id string, exclude bool) (*Note, int, error) {
	n, err := s.GetNote(id)
	if err != nil {
		return nil, 0, err
	}
	purged := 0
	if n.AIExclude != exclude {
		n.AIExclude = exclude
		now := time.Now().UTC()
		// Guarantee UpdatedAt advances by at least 1ms so optimistic-concurrency checks (sameVersion at
		// millisecond precision) never treat back-to-back sub-millisecond writes as the same version.
		if !now.Truncate(time.Millisecond).After(n.UpdatedAt.Truncate(time.Millisecond)) {
			now = n.UpdatedAt.Truncate(time.Millisecond).Add(time.Millisecond)
		}
		n.UpdatedAt = now
		if _, err := s.db.Exec(`UPDATE notes_pages SET ai_exclude=?, updated_at=? WHERE id=?`, exclude, n.UpdatedAt, id); err != nil {
			return nil, 0, err
		}
		s.RecordSyncChange(SyncModNotes, "note", id, false)
	}
	if exclude {
		if subIDs, err := s.noteSubtree(id); err == nil && len(subIDs) > 0 {
			purged = s.purgeDigests(subIDs, false)
		}
	}
	return n, purged, nil
}

// ListAIExcludedNoteIDs returns the set of all active note IDs that are excluded from AI reading,
// either directly (ai_exclude=1) or by inheriting exclusion from any ancestor in the note tree.
func (s *Store) ListAIExcludedNoteIDs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(parent_id, ''), ai_exclude FROM notes_pages WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parentOf := map[string]string{}
	direct := map[string]bool{}
	var all []string
	for rows.Next() {
		var id, pid string
		var ex bool
		if err := rows.Scan(&id, &pid, &ex); err != nil {
			return nil, err
		}
		parentOf[id] = pid
		if ex {
			direct[id] = true
		}
		all = append(all, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for _, id := range all {
		cur := id
		for depth := 0; cur != "" && depth <= 64; depth++ {
			if direct[cur] || excluded[cur] {
				excluded[id] = true
				break
			}
			cur = parentOf[cur]
		}
	}
	return excluded, nil
}

// noteSubtree returns id and all its descendants (UNION prevents infinite loops on cycles).
func (s *Store) noteSubtree(id string) ([]string, error) {
	rows, err := s.db.Query(`
WITH RECURSIVE sub(id) AS (SELECT id FROM notes_pages WHERE id=? UNION SELECT n.id FROM notes_pages n JOIN sub ON n.parent_id = sub.id)
SELECT id FROM sub`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- publish targets

const targetCols = `id, note_id, host_id, remote_path, format, last_published_at, last_error, created_at`

func scanTarget(r rowScanner) (NotePublishTarget, error) {
	var t NotePublishTarget
	var at sql.NullTime
	if err := r.Scan(&t.ID, &t.NoteID, &t.HostID, &t.RemotePath, &t.Format, &at, &t.LastError, &t.CreatedAt); err != nil {
		return t, err
	}
	if at.Valid {
		v := at.Time
		t.LastPublishedAt = &v
	}
	return t, nil
}

// ListNoteTargets returns the publish targets of a note, oldest first.
func (s *Store) ListNoteTargets(noteID string) ([]NotePublishTarget, error) {
	rows, err := s.db.Query(`SELECT `+targetCols+` FROM notes_publish_targets WHERE note_id=? ORDER BY created_at`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotePublishTarget{}
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AddNoteTarget stores a publish target. The same host+path+format is not added twice.
func (s *Store) AddNoteTarget(t NotePublishTarget) (*NotePublishTarget, error) {
	t.RemotePath = strings.TrimSpace(t.RemotePath)
	if t.RemotePath == "" || strings.ContainsAny(t.RemotePath, "\x00\n\r") {
		return nil, errors.New("请填写有效的远端路径")
	}
	if t.Format != "md" && t.Format != "html" {
		return nil, errors.New("发布格式只能是 md 或 html")
	}
	if s.hooks.ValidateHost != nil {
		if err := s.hooks.ValidateHost(t.HostID); err != nil {
			return nil, fmt.Errorf("机器不存在: %w", err)
		}
	}
	var existing string
	err := s.db.QueryRow(`SELECT id FROM notes_publish_targets WHERE note_id=? AND host_id=? AND remote_path=? AND format=?`,
		t.NoteID, t.HostID, t.RemotePath, t.Format).Scan(&existing)
	if err == nil {
		return s.getNoteTarget(existing)
	}
	t.ID = uuid.NewString()
	t.CreatedAt = time.Now().UTC()
	if _, err := s.db.Exec(`INSERT INTO notes_publish_targets (id, note_id, host_id, remote_path, format, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.NoteID, t.HostID, t.RemotePath, t.Format, t.CreatedAt); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) getNoteTarget(id string) (*NotePublishTarget, error) {
	t, err := scanTarget(s.db.QueryRow(`SELECT `+targetCols+` FROM notes_publish_targets WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteNoteTarget removes a target of the given note.
func (s *Store) DeleteNoteTarget(noteID, id string) error {
	res, err := s.db.Exec(`DELETE FROM notes_publish_targets WHERE id=? AND note_id=?`, id, noteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordNotePublish stores the outcome of publishing to a target.
func (s *Store) RecordNotePublish(id string, at time.Time, publishErr error) error {
	if publishErr != nil {
		_, err := s.db.Exec(`UPDATE notes_publish_targets SET last_error=? WHERE id=?`, truncateRunes(publishErr.Error(), 500), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE notes_publish_targets SET last_published_at=?, last_error='' WHERE id=?`, at.UTC(), id)
	return err
}

// NoteTargetFailure is a publish target whose last attempt failed.
type NoteTargetFailure struct {
	TargetID  string
	NoteID    string
	NoteTitle string
	HostName  string
	Error     string
}

// FailedNoteTargets lists targets whose most recent publish failed (active notes only).
func (s *Store) FailedNoteTargets() ([]NoteTargetFailure, error) {
	rows, err := s.db.Query(`SELECT t.id, t.note_id, n.title, t.host_id, t.last_error
FROM notes_publish_targets t JOIN notes_pages n ON n.id = t.note_id
WHERE t.last_error != '' AND n.deleted_at IS NULL ORDER BY n.updated_at DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteTargetFailure
	var hostIDs []string
	for rows.Next() {
		var f NoteTargetFailure
		var hostID string
		if err := rows.Scan(&f.TargetID, &f.NoteID, &f.NoteTitle, &hostID, &f.Error); err != nil {
			return nil, err
		}
		out = append(out, f)
		hostIDs = append(hostIDs, hostID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Resolve host names only after the rows are closed: the flagship database has a single
	// connection, so the hook's own query would otherwise wait forever.
	_ = rows.Close()
	if s.hooks.HostName != nil {
		for i := range out {
			out[i].HostName = s.hooks.HostName(hostIDs[i])
		}
	}
	return out, nil
}
