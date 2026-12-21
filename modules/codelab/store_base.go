package codelab

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// SyncModCodelab is the canonical sync module ID for codelab.
const SyncModCodelab = "codelab"

// TypeCodelabChanged is the live event type emitted when codelab data changes.
const TypeCodelabChanged = "codelab.changed"

// ErrNotFound is returned when a requested codelab entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrAINotConfigured is returned when no AI provider is attached/configured.
var ErrAINotConfigured = errors.New("AI 尚未配置")

// LLMMessage is one chat turn passed to LLMStreamer.
type LLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// LLMRequest is the prompt payload passed to LLMStreamer.
type LLMRequest struct {
	System    string
	Messages  []LLMMessage
	MaxTokens int
}

// LLMResult is the completed response returned by LLMStreamer.
type LLMResult struct {
	Text  string
	Model string
}

// LLMStreamer decouples codelab from flagship internal/ai.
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

// ProjectRef is the minimal project info needed for importing a local project repo into codelab.
type ProjectRef struct {
	ID       string
	Name     string
	LocalDir string
	GitRepo  string
}

// ProjectSource decouples codelab from the projects module's database tables.
type ProjectSource interface {
	ListProjects() ([]ProjectRef, error)
	GetProject(id string) (*ProjectRef, error)
}

// Store owns codelab's SQLite persistence over *wbstore.Store.
type Store struct {
	wb *wbstore.Store
}

// NewStore creates a codelab Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModCodelab, entityType, entityID, deleted)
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
