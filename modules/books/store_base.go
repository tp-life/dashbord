package books

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
	"unicode/utf8"

	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// SyncModBooks is the canonical sync module ID for books.
const SyncModBooks = "books"

// TypeBooksChanged is the live event type emitted when books data changes.
const TypeBooksChanged = "books.changed"

// ErrNotFound is returned when a requested book entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrAINotConfigured is returned when no AI provider is attached/configured.
var ErrAINotConfigured = errors.New("AI 尚未配置")

// ErrBlobNotFound is returned by BlobStore.Get when a remote object does not exist.
var ErrBlobNotFound = errors.New("blob not found")

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

type rowScanner interface {
	Scan(dest ...any) error
}

// LLMMessage is one chat turn passed to LLMStreamer.
type LLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// LLMRequest is the prompt payload passed to LLMStreamer.
type LLMRequest struct {
	System   string
	Messages []LLMMessage
}

// LLMResult is the completed response returned by LLMStreamer.
type LLMResult struct {
	Text  string
	Model string
}

// LLMStreamer decouples books AI companion from flagship internal/ai.
type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error)
}

// CreatedNote is the minimal note representation returned by NoteSink.
type CreatedNote struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
}

// CollectItemRef is the minimal collect item metadata needed by /api/books/from-collect/{itemID}.
type CollectItemRef struct {
	ID         string
	Title      string
	FileSHA256 string
	FileName   string
}

// CollectItemSource decouples books from collect's database tables.
type CollectItemSource interface {
	GetCollectItem(id string) (*CollectItemRef, error)
}

// ChatTurn represents one saved AI companion message turn.
type ChatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Quote   string `json:"quote,omitempty"`
}

// ChatStore persists per-device book reading chats (wired to flagship reading_chats table).
type ChatStore interface {
	GetReadingChat(subject string) ([]ChatTurn, error)
	SaveReadingChat(subject string, turns []ChatTurn) error
}

// BookChatSubject returns the reading_chats subject key for a book.
func BookChatSubject(bookID string) string { return "book:" + bookID }

// BlobObject describes one object stored in the remote encrypted blob bucket.
type BlobObject struct {
	Key          string
	LastModified time.Time
}

// BlobStore is an encrypted remote object store for optional book file sync.
type BlobStore interface {
	Head(ctx context.Context, key string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, plaintext []byte) error
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]BlobObject, error)
	Usage(ctx context.Context) (usedBytes, quotaBytes int64)
}

// BlobChannel opens the host's encrypted remote blob store for the books module.
type BlobChannel interface {
	OpenBooksBlobStore(ctx context.Context) (BlobStore, error)
	BooksChannelHint() string
}

// Store owns books' SQLite persistence over *wbstore.Store.
type Store struct {
	wb               *wbstore.Store
	OnDeleteBookChat func(subject string)
}

// NewStore creates a books Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModBooks, entityType, entityID, deleted)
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

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func clipRunes(v string, n int) string {
	if n <= 0 || utf8.RuneCountInString(v) <= n {
		return v
	}
	r := []rune(v)
	return string(r[:n])
}

func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}
