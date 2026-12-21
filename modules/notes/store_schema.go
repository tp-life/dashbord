package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	wbmodule "github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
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

// StoreHooks provides optional host callbacks for cross-module weak references and local cleanup.
// All fields are optional; standalone hosts can leave them nil.
type StoreHooks struct {
	// ValidateHost validates a publish target host_id when newly added.
	ValidateHost func(hostID string) error
	// HostName resolves a display name for a publish target host_id.
	HostName func(hostID string) string
	// OnNoteContentChanged is called when unlocked note content is updated locally or via sync.
	OnNoteContentChanged func(noteID, content string, fromSync bool)
	// OnNoteDigestsPurge removes cached AI digests for the given note IDs.
	OnNoteDigestsPurge func(noteIDs []string, fromSync bool) (int, error)
	// OnNotesPurged clears weak cross-module references (e.g. schedule events/todos, collect links, warnings).
	// When userInitiated is true, the host may emit sync outbox updates for affected modules.
	OnNotesPurged func(noteIDs []string, userInitiated bool)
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
	wb    *wbstore.Store
	db    *sql.DB
	hooks StoreHooks
}

// NewStore wraps a Workbench kernel store for the notes module.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb, db: wb.DB()}
}

// SetHooks installs optional host integration hooks.
func (s *Store) SetHooks(h StoreHooks) {
	s.hooks = h
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

// DB returns the underlying SQLite handle.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if s.wb != nil {
		_ = s.wb.RecordSyncChange(module, entityType, entityID, deleted)
	}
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
	if len(noteIDs) == 0 {
		return 0
	}
	if s.hooks.OnNoteDigestsPurge != nil {
		n, _ := s.hooks.OnNoteDigestsPurge(noteIDs, fromSync)
		return n
	}
	if s.hooks.DigestBridge != nil {
		n, _ := s.hooks.DigestBridge.DeleteNoteDigests(noteIDs)
		if !fromSync && n > 0 {
			_ = s.hooks.DigestBridge.MarkAIUserProfileNeedsRebuild()
		}
		return n
	}
	return 0
}

func (s *Store) notifyNotesPurged(noteIDs []string, userInitiated bool) {
	if len(noteIDs) > 0 && s.hooks.OnNotesPurged != nil {
		s.hooks.OnNotesPurged(noteIDs, userInitiated)
	}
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
