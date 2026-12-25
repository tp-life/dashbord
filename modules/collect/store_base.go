package collect

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	wbstore "github.com/tp-life/workbench/store"
)

// SyncModCollect is the canonical sync module ID for collect.
const SyncModCollect = "collect"

// TypeCollectChanged is the live event type emitted when collect items/tags change.
const TypeCollectChanged = "collect.changed"

// TrashRetentionDays is the number of days soft-deleted collect items stay in the recycle bin.
const TrashRetentionDays = 30

type rowScanner interface {
	Scan(dest ...any) error
}

// ErrNotFound is returned when a requested collect entity does not exist.
var ErrNotFound = errors.New("not found")

// NoteEmbedDoc represents one unlocked note's ID and Markdown content for rebuilding embed links.
type NoteEmbedDoc struct {
	ID      string
	Content string
}

// Store owns the collect module's SQLite persistence over the host kernel's *wbstore.Store.
type Store struct {
	wb *wbstore.Store

	// Optional reads of notes (set by Register through notes.meta.v1 / notes.scan_content.v1; nil
	// in standalone mode). An error means the answer is unknown (notes switched off): blob GC and
	// index rebuilds then wait instead of acting on a partial picture.
	// NoteTitleLookup resolves note titles by note IDs.
	NoteTitleLookup func(ids []string) map[string]string
	// NoteBlobRefs returns collect blob sha256 hashes referenced inside notes.
	NoteBlobRefs func() ([]string, error)
	// NoteEmbedDocs returns unlocked notes containing data-collect embeds.
	NoteEmbedDocs func() ([]NoteEmbedDoc, error)
}

// NewStore creates a collect Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModCollect, entityType, entityID, deleted)
}

func (s *Store) getSettingJSON(key string, dst any) (bool, error) {
	raw, ok, err := s.wb.GetSetting(key)
	if err != nil || !ok || raw == "" {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) saveSettingJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.wb.PutSetting(key, string(b), false)
}

func gzipCompress(s string) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gzipDecompress(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func clipRunes(v string, n int) string {
	if n <= 0 || utf8.RuneCountInString(v) <= n {
		return v
	}
	r := []rune(v)
	return string(r[:n])
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func boolToInt(b bool) int { return b2i(b) }

func rssArticleSyncID(kind, url, guid string) string {
	return wbstore.SyncDeterministicUUID5("rss-article", kind, url, guid)
}
