package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	ai "github.com/tp-life/workbench/ai"
	wbstore "github.com/tp-life/workbench/store"
)

// SyncModPractice is the canonical sync module ID for practice.
const SyncModPractice = "practice"

// TypePracticeChanged is the live event type emitted when practice data changes.
const TypePracticeChanged = "practice.changed"

// ErrNotFound is returned when a requested practice entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrAINotConfigured is returned when no AI provider is attached/configured.
var ErrAINotConfigured = errors.New("AI 尚未配置")

// LLMStreamer decouples practice from flagship internal/ai.
type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

// Store owns practice's SQLite persistence over *wbstore.Store.
type Store struct {
	wb *wbstore.Store
}

// NewStore creates a practice Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModPractice, entityType, entityID, deleted)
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
