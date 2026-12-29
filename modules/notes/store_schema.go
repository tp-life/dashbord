package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/events"
	wbmodule "github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/notes/contract"
)

// ErrNotFound is returned when a requested note, diagram, revision, or target does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModNotes       = "notes"
	SyncModPreferences = "preferences"
	SyncModSchedule    = "schedule"

	TypeNotesChanged       = "notes.changed"
	TypeNotePublished      = "notes.published"
	TypePreferencesChanged = "preferences.changed"
)

// NoteDigestRecord mirrors a cross-module AI note digest record stored by an external planner
// module (e.g. modules/schedule) so NotesAdapter maintains 100% wire compatibility with R2 sync.
type NoteDigestRecord struct {
	NoteID        string
	ContentHash   string
	Summary       string
	Themes        []string
	GoalHints     []string
	DailySignals  []string
	SourceLocked  bool
	NoteUpdatedAt time.Time
	DigestedAt    time.Time
	UpdatedAt     time.Time
}

// DigestSyncBridge is optionally injected by the host (e.g. Dashbord flagship wiring schedule)
// to include `note_digest` entities in the notes sync module without coupling modules/notes to
// modules/schedule's SQL tables.
type DigestSyncBridge interface {
	ListNoteDigests() ([]NoteDigestRecord, error)
	GetNoteDigest(noteID string) (*NoteDigestRecord, error)
	SyncUpsertNoteDigest(d NoteDigestRecord) error
	SyncDeleteNoteDigest(noteID string) error
	DeleteNoteDigests(noteIDs []string) (int, error)
	MarkAIUserProfileNeedsRebuild() error
}

// StoreHooks provides optional host callbacks for weak references.
// All fields are optional; standalone hosts can leave them nil. Cross-module cleanup is not a hook:
// the store publishes contract.EventPurged / contract.EventRefsChanged (see SetPublisher) and the
// referencing modules update their own tables.
type StoreHooks struct {
	// ValidateHost validates a publish target host_id when newly added.
	ValidateHost func(hostID string) error
	// HostName resolves a display name for a publish target host_id.
	HostName func(hostID string) string
	// DigestBridge bridges optional note_digest sync entities.
	DigestBridge DigestSyncBridge
}

// ObjectStoreConfig holds S3/OSS client parameters supplied by notes image_store or an asset source.
type ObjectStoreConfig struct {
	Endpoint   string
	Region     string
	Bucket     string
	AccessKey  string
	SecretKey  string
	PathStyle  bool
	PublicACL  bool
	PublicBase string
}

// ObjectStoreClient is a minimal S3/OSS upload/delete interface injected by the host.
type ObjectStoreClient interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Delete(ctx context.Context, key string) error
	PublicURL(key string) string
}

// AssetSourceInfo describes an optional host-managed S3/OSS asset source referenced by image_store.
type AssetSourceInfo struct {
	ID           string
	Name         string
	Kind         string // "s3"
	ReadOnly     bool
	UploadPrefix string
	Config       ObjectStoreConfig
}

// AssetUploadRecord describes an uploaded image/attachment registered into an optional host asset center.
type AssetUploadRecord struct {
	SourceID  string
	ObjectKey string
	Kind      string // image | audio | video | file
	Title     string
	Filename  string
	MimeType  string
	SizeBytes int64
	SHA256    string
	Width     int
	Height    int
}

// AssetSourceBridge is optionally injected by the host to connect notes image/attachment uploads
// to a shared asset center without coupling modules/notes to the assets module.
type AssetSourceBridge interface {
	GetSource(id string) (*AssetSourceInfo, error)
	ResolveKey(src *AssetSourceInfo, customPrefix, fileName string, now time.Time) (string, error)
	RegisterUpload(rec AssetUploadRecord)
}

// RemoteWriter writes rendered note files/assets to a remote publish destination (e.g. SSH host).
type RemoteWriter interface {
	WriteFile(ctx context.Context, remotePath string, data []byte, mode uint32) (string, error)
	Close() error
}

// DiagramLLM is an optional single-turn LLM completion provider for AI diagram generation.
type DiagramLLM interface {
	Configured() bool
	Complete(ctx context.Context, systemPrompt, userPrompt string) (text string, model string, err error)
}

// Store encapsulates all SQLite persistence for the standalone notes module on top of wbstore.Store.
type Store struct {
	// 仅本地捕获事务的临时仓储持有，记录待提交的通知，不参与任何同步载荷。
	captureTx *captureTransaction
	wb        *wbstore.Store
	db        noteDatabase
	hooks     StoreHooks
	publish   func(events.Event)
}

// NewStore wraps a Workbench kernel store for the notes module.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb, db: wb.DB()}
}

// hasExcerptColumn 只读探测 notes_pages 是否已通过 v2 迁移添加 excerpt 投影列。
// 绝不在 NewStore 中隐式执行 DDL，确保模块迁移唯一来源（AGENTS.md §3）。
func (s *Store) hasExcerptColumn() bool {
	if s.db == nil {
		return false
	}
	rows, err := s.db.Query(`PRAGMA table_info(notes_pages)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == "excerpt" {
			return true
		}
	}
	return false
}

// SetHooks installs optional host integration hooks.
func (s *Store) SetHooks(h StoreHooks) {
	s.hooks = h
}

// SetPublisher installs the event sink for contract.EventPurged and contract.EventRefsChanged
// (normally the host bus's Publish). Every store instance bound to the same database should get
// one, so purges and edits made through any of them reach the subscribers.
func (s *Store) SetPublisher(fn func(events.Event)) {
	s.publish = fn
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

// DB returns the underlying SQLite handle.
func (s *Store) DB() *sql.DB { return s.wb.DB() }

// SyncEntityID 统一规范化 notes 模块的同步实体键，确保本地写钩子、ExportAll、ExportEntity
// 与 sync_state 始终使用完全一致的 EntityID。
func SyncEntityID(entityType, rawID string) string {
	switch entityType {
	case "settings":
		return "typography"
	default:
		return strings.TrimSpace(rawID)
	}
}

// ReadingEntityID 由页面 ID 和阅读端 ID 确定唯一稳定的 UUIDv5 同步键。
func ReadingEntityID(noteID, clientID string) string {
	return SyncDeterministicUUID5("note-reading", strings.TrimSpace(noteID), strings.TrimSpace(clientID))
}

// CaptureActionEntityID 由条目 ID、重新整理代次、动作种类和规范化目标确定唯一同步键，
// 确保双端离线执行同一整理动作时确定性收敛，不同目标则各自保留。
func CaptureActionEntityID(captureID string, reopenEpoch int64, actionKind, normalizedTarget string) string {
	return SyncDeterministicUUID5(
		"note-capture-action",
		strings.TrimSpace(captureID),
		fmt.Sprintf("%d", reopenEpoch),
		strings.TrimSpace(actionKind),
		strings.TrimSpace(normalizedTarget),
	)
}

// DeterministicExtractNoteID 为默认提取生成确定性目标页面 ID，防止双端离线同目标提取产生重复页面。
func DeterministicExtractNoteID(captureID string, reopenEpoch int64, targetIntent string) string {
	return SyncDeterministicUUID5(
		"note-extract-target",
		strings.TrimSpace(captureID),
		fmt.Sprintf("%d", reopenEpoch),
		strings.TrimSpace(targetIntent),
	)
}

// NotePrefEntityID 由偏好键名与适用平台确定唯一同步键。
func NotePrefEntityID(key, platform string) string {
	k := strings.TrimSpace(key)
	p := strings.TrimSpace(platform)
	if p == "" {
		p = "all"
	}
	return k + ":" + p
}

// RecordSyncChangeErr 将变更写入宿主同步 Outbox 并返回错误，便于关键写入路径处理投递失败。
func (s *Store) RecordSyncChangeErr(module, entityType, entityID string, deleted bool) error {
	// 宿主 Outbox 使用独立连接，必须在 SQLite 事务释放写锁后再调用，失败回滚时不发送。
	if s.captureTx != nil {
		s.captureTx.changes[captureChange{module, entityType, entityID, deleted}] = true
		return nil
	}
	if s.wb == nil {
		return nil
	}
	id := SyncEntityID(entityType, entityID)
	if module == SyncModNotes {
		return s.deliverChange(entityType, id, deleted, false)
	}
	return s.wb.RecordSyncChange(module, entityType, id, deleted)
}

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	_ = s.RecordSyncChangeErr(module, entityType, entityID, deleted)
}

func (s *Store) GetSyncState(module, entityType, entityID string) (*wbstore.SyncState, error) {
	return s.wb.GetSyncState(module, entityType, entityID)
}

func (s *Store) ListSyncStates(module string) ([]wbstore.SyncState, error) {
	return s.wb.ListSyncStates(module)
}

func (s *Store) UpsertSyncState(st wbstore.SyncState) error {
	return s.wb.UpsertSyncState(st)
}

func (s *Store) BackfillSyncFieldHLCs(st wbstore.SyncState) {
	s.wb.BackfillSyncFieldHLCs(st)
}

func (s *Store) HasAppSetting(key string) bool {
	ok, err := s.wb.HasSetting(key)
	return err == nil && ok
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) purgeDigests(noteIDs []string, fromSync bool) int {
	if len(noteIDs) == 0 || s.hooks.DigestBridge == nil {
		return 0
	}
	if fromSync {
		// Applying a remote change: drop the local copies without recording tombstones.
		for _, nid := range noteIDs {
			_ = s.hooks.DigestBridge.SyncDeleteNoteDigest(nid)
		}
		return len(noteIDs)
	}
	n, _ := s.hooks.DigestBridge.DeleteNoteDigests(noteIDs)
	if n > 0 {
		_ = s.hooks.DigestBridge.MarkAIUserProfileNeedsRebuild()
	}
	return n
}

// notifyNotesPurged publishes contract.EventPurged for each permanently deleted note.
// userInitiated is false for purges applied from a remote tombstone or snapshot restore.
func (s *Store) notifyNotesPurged(noteIDs []string, userInitiated bool) {
	if s.publish == nil {
		return
	}
	for _, nid := range noteIDs {
		if nid == "" {
			continue
		}
		s.publish(events.Event{
			Type:    contract.EventPurged,
			Source:  contract.ModuleID,
			Payload: contract.PurgedEvent{NoteID: nid, FromSync: !userInitiated},
		})
	}
}

// noteRefRe matches the embedded-block references other modules index (data-collect="…",
// data-warning="…", …): kind and ID only, so note bodies never travel on the bus.
var noteRefRe = regexp.MustCompile(`data-([a-z][a-z0-9-]*)="([A-Za-z0-9_-]{8,64})"`)

// NoteRefs extracts the embedded-block references of a note body, by kind, sorted and unique.
func NoteRefs(content string) map[string][]string {
	out := map[string][]string{}
	seen := map[string]bool{}
	for _, m := range noteRefRe.FindAllStringSubmatch(content, -1) {
		key := m[1] + "\x00" + m[2]
		if seen[key] {
			continue
		}
		seen[key] = true
		out[m[1]] = append(out[m[1]], m[2])
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// notifyContentChanged publishes contract.EventRefsChanged after an unlocked note body was written
// locally (fromSync false) or from sync, so modules can rebuild their local embed indexes.
func (s *Store) notifyContentChanged(noteID, content string, fromSync bool) {
	if s.publish == nil || noteID == "" {
		return
	}
	s.publish(events.Event{
		Type:    contract.EventRefsChanged,
		Source:  contract.ModuleID,
		Payload: contract.RefsChangedEvent{NoteID: noteID, Refs: NoteRefs(content), FromSync: fromSync},
	})
}

// NoteDigest is an alias for NoteDigestRecord.
type NoteDigest = NoteDigestRecord

func (s *Store) ListNoteDigests(limit int) ([]NoteDigestRecord, error) {
	if s.hooks.DigestBridge == nil {
		return nil, nil
	}
	list, err := s.hooks.DigestBridge.ListNoteDigests()
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}

func (s *Store) GetNoteDigest(noteID string) (*NoteDigestRecord, error) {
	if s.hooks.DigestBridge == nil {
		return nil, ErrNotFound
	}
	return s.hooks.DigestBridge.GetNoteDigest(noteID)
}

func (s *Store) SyncUpsertNoteDigest(d NoteDigestRecord) error {
	if s.hooks.DigestBridge == nil {
		return nil
	}
	return s.hooks.DigestBridge.SyncUpsertNoteDigest(d)
}

func (s *Store) SyncDeleteNoteDigest(noteID string) error {
	if s.hooks.DigestBridge == nil {
		return nil
	}
	return s.hooks.DigestBridge.SyncDeleteNoteDigest(noteID)
}

func (s *Store) FindConflictOriginNoteID(copyID string) (string, error) {
	return s.wb.FindSyncConflictOrigin(SyncModNotes, "note", copyID)
}

// Migrations returns the idempotent SQLite schema migrations owned by the notes module.
// Every table adheres strictly to the "notes_*" Workbench namespace contract.
func Migrations() []wbmodule.Migration {
	return []wbmodule.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS notes_pages (
	id TEXT PRIMARY KEY,
	parent_id TEXT REFERENCES notes_pages(id) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	ai_exclude INTEGER NOT NULL DEFAULT 0,
	lock_iter INTEGER NOT NULL DEFAULT 0,
	lock_salt BLOB,
	lock_data BLOB,
	lock_aad TEXT NOT NULL DEFAULT '',
	deleted_at DATETIME,
	trash_batch TEXT NOT NULL DEFAULT '',
	trash_device TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_pages_parent ON notes_pages(parent_id);
CREATE INDEX IF NOT EXISTS idx_notes_pages_updated ON notes_pages(updated_at);
CREATE INDEX IF NOT EXISTS idx_notes_pages_deleted ON notes_pages(deleted_at);
CREATE INDEX IF NOT EXISTS idx_notes_pages_trash_batch ON notes_pages(trash_batch);

CREATE TABLE IF NOT EXISTS notes_publish_targets (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL REFERENCES notes_pages(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	remote_path TEXT NOT NULL,
	format TEXT NOT NULL DEFAULT 'md',
	last_published_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_targets_note ON notes_publish_targets(note_id);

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
CREATE INDEX IF NOT EXISTS idx_notes_revisions_note ON notes_revisions(note_id, created_at);

CREATE TABLE IF NOT EXISTS notes_sealed_assets (
	hash       TEXT PRIMARY KEY,
	names      TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS notes_diagrams (
	id          TEXT PRIMARY KEY,
	note_id     TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL DEFAULT 'x6',
	scene_gz    BLOB,
	preview_svg TEXT NOT NULL DEFAULT '',
	width       INTEGER NOT NULL DEFAULT 0,
	height      INTEGER NOT NULL DEFAULT 0,
	lock_iter   INTEGER NOT NULL DEFAULT 0,
	lock_salt   BLOB,
	lock_data   BLOB,
	lock_aad    TEXT NOT NULL DEFAULT '',
	deleted_at  DATETIME,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_diagrams_note ON notes_diagrams(note_id);

CREATE TABLE IF NOT EXISTS notes_links (
	src_id TEXT NOT NULL REFERENCES notes_pages(id) ON DELETE CASCADE,
	dst_id TEXT NOT NULL,
	PRIMARY KEY (src_id, dst_id)
);
CREATE INDEX IF NOT EXISTS idx_notes_links_dst ON notes_links(dst_id);
`,
			UpFunc: func(tx *sql.Tx) error {
				// Ensure columns exist if tables were pre-renamed from an older flagship schema.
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
					if err := ensureColumnTx(tx, "notes_pages", c[0], c[1]); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 2,
			UpFunc: func(tx *sql.Tx) error {
				// Phase 2：新增可再生摘要投影列，避免目录列表扫描全库正文大字段。
				if err := ensureColumnTx(tx, "notes_pages", "excerpt", "TEXT NOT NULL DEFAULT ''"); err != nil {
					return err
				}
				rows, err := tx.Query(`SELECT id, content FROM notes_pages WHERE lock_iter = 0 AND excerpt = '' AND content != ''`)
				if err != nil {
					return err
				}
				type pair struct{ id, content string }
				var todo []pair
				for rows.Next() {
					var p pair
					if rows.Scan(&p.id, &p.content) == nil {
						todo = append(todo, p)
					}
				}
				_ = rows.Close()
				for _, p := range todo {
					if ex := NoteExcerpt(p.content); ex != "" {
						if _, err := tx.Exec(`UPDATE notes_pages SET excerpt=? WHERE id=?`, ex, p.id); err != nil {
							return err
						}
					}
				}
				// 确保已加锁笔记不残留任何明文摘要。
				_, err = tx.Exec(`UPDATE notes_pages SET excerpt='' WHERE lock_iter > 0 AND excerpt != ''`)
				return err
			},
		},
		{
			Version: 3,
			UpSQL: `
CREATE TABLE IF NOT EXISTS notes_reading (
	entity_id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL,
	client_id TEXT NOT NULL,
	client_label TEXT NOT NULL DEFAULT '',
	paragraph_index INTEGER NOT NULL DEFAULT 0,
	scroll_ratio REAL NOT NULL DEFAULT 0,
	anchor_id TEXT NOT NULL DEFAULT '',
	visit_count INTEGER NOT NULL DEFAULT 0,
	last_visited_at DATETIME NOT NULL,
	clear_epoch INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_reading_note ON notes_reading(note_id);
CREATE INDEX IF NOT EXISTS idx_notes_reading_visited ON notes_reading(last_visited_at DESC);

CREATE TABLE IF NOT EXISTS notes_views (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	query TEXT NOT NULL DEFAULT '',
	folder_id TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	sort_by TEXT NOT NULL DEFAULT 'updated_desc',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS notes_prefs (
	key TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'all',
	value_json TEXT NOT NULL DEFAULT '{}',
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (key, platform)
);
`,
		},
		{
			Version: 4,
			UpSQL: `
CREATE TABLE IF NOT EXISTS notes_captures (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL,
	anchor_id TEXT NOT NULL DEFAULT '',
	captured_date TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT 'manual',
	source_url TEXT NOT NULL DEFAULT '',
	source_title TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	reopen_epoch INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_captures_status ON notes_captures(status, captured_date DESC, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notes_captures_note ON notes_captures(note_id);

CREATE TABLE IF NOT EXISTS notes_actions (
	id TEXT PRIMARY KEY,
	capture_id TEXT NOT NULL,
	reopen_epoch INTEGER NOT NULL DEFAULT 0,
	action_kind TEXT NOT NULL,
	target_note_id TEXT NOT NULL DEFAULT '',
	target_anchor_id TEXT NOT NULL DEFAULT '',
	result_summary TEXT NOT NULL DEFAULT '',
	undone INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_actions_capture ON notes_actions(capture_id, created_at DESC);
`,
		},
		{
			Version: 5,
			UpSQL: `
CREATE TABLE IF NOT EXISTS notes_attachments (
	id TEXT PRIMARY KEY,
	note_id TEXT NOT NULL DEFAULT '',
	filename TEXT NOT NULL DEFAULT '',
	original_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'file',
	mime_type TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	protection_scope TEXT NOT NULL DEFAULT 'plain',
	external_url TEXT NOT NULL DEFAULT '',
	offline_pinned INTEGER NOT NULL DEFAULT 0,
	blob_synced INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_attachments_note ON notes_attachments(note_id);
CREATE INDEX IF NOT EXISTS idx_notes_attachments_filename ON notes_attachments(filename);
CREATE INDEX IF NOT EXISTS idx_notes_attachments_sha ON notes_attachments(sha256);
`,
		},
		searchMigration(),
		{
			Version: 7,
			// 旧条目没有原始请求，空摘要仅兼容旧记录，不从可能已编辑的正文倒推。
			UpFunc: migrateCaptureHash,
		},
		deliveryMigration(),
	}
}

func ensureColumnTx(tx *sql.Tx, table, column, colType string) error {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, colType))
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func SyncDeterministicUUID5(parts ...string) string {
	return wbstore.SyncDeterministicUUID5(parts...)
}

func parseTagsJSON(raw string) []string {
	var tags []string
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &tags)
	}
	if tags == nil {
		return []string{}
	}
	return tags
}

func normalizeTags(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		if len([]rune(tag)) > 40 {
			tag = string([]rune(tag)[:40])
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func marshalTags(tags []string) string {
	b, err := json.Marshal(normalizeTags(tags))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func joinSet(ids []string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func splitSet(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func mergeSet(baseSet []string, haveBase bool, local, remote []string) []string {
	if !haveBase {
		return sortedUnique(append(append([]string{}, local...), remote...))
	}
	inBase := map[string]bool{}
	for _, v := range baseSet {
		inBase[v] = true
	}
	inLocal, inRemote := map[string]bool{}, map[string]bool{}
	for _, v := range local {
		inLocal[v] = true
	}
	for _, v := range remote {
		inRemote[v] = true
	}
	var out []string
	for v := range inBase {
		if inLocal[v] && inRemote[v] {
			out = append(out, v)
		}
	}
	for v := range inLocal {
		if !inBase[v] {
			out = append(out, v)
		}
	}
	for v := range inRemote {
		if !inBase[v] {
			out = append(out, v)
		}
	}
	return sortedUnique(out)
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

func (s *Store) ensureColumn(table, column, colType string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, colType))
	return err
}

func (s *Store) deviceName() string {
	if s.wb == nil {
		return ""
	}
	if raw, ok, err := s.wb.GetSealedSetting("sync_settings"); err == nil && ok && raw != "" {
		var cfg struct {
			DeviceName string `json:"device_name"`
		}
		if json.Unmarshal([]byte(raw), &cfg) == nil {
			return strings.TrimSpace(cfg.DeviceName)
		}
	}
	return ""
}
