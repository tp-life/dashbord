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
	wb                *wbstore.Store
	tx                *sql.Tx
	intentErr         error
	legacyPreferences *PracticeSettings
}

// NewStore 接收 wb（*wbstore.Store，宿主内核存储），返回未开启事务的练习仓储，无错误。
// 事务和登记错误只属于单次工作单元，不能在构造共享仓储时传入。
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

// db 无参数，返回当前工作单元的数据库执行器，无异常。事务内禁止另取连接，避免跨快照读取。
func (s *Store) db() practiceDB {
	if s.tx != nil {
		return s.tx
	}
	return s.wb.DB()
}

// cacheDB 无参数，返回内核选择的缓存库，单库模式下复用主库，无额外错误。
func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

// getSettingJSON 接收设置键 key（string）与输出指针 dst，返回是否存在及读取、解码错误。仅在事务外调用。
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

// saveSettingJSON 接收设置键 key（string）和值 v，返回编码或内核写入错误。本机偏好以整项为单位覆盖，无跨表事务。
func (s *Store) saveSettingJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.wb.PutSetting(key, string(b), false)
}

// boolToInt 接收布尔值 b，返回 SQLite 使用的零或一，无错误。
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
