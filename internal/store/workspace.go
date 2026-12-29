package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	wbstore "github.com/tp-life/workbench/store"
)

// WorkbenchLayout aliases pkg/workbench/store.WorkbenchLayout so flagship and kernel workspace
// engines share the exact same layout type and Merge/Arrange algorithms.
type WorkbenchLayout = wbstore.WorkbenchLayout

const workbenchLayoutKey = "workbench_layout"

// sidebarOrderKey holds the module rail order and overflow (Hidden) set.
const sidebarOrderKey = "sidebar_order"

// GetWorkbenchLayout returns the saved layout (empty when never saved).
func (s *Store) GetWorkbenchLayout() (WorkbenchLayout, error) { return s.getLayout(workbenchLayoutKey) }

// SaveWorkbenchLayout stores the layout as given (callers normalise it first).
func (s *Store) SaveWorkbenchLayout(l WorkbenchLayout) error {
	if err := s.saveLayout(workbenchLayoutKey, l); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "workbench_layout", false)
	return nil
}

// SyncSaveWorkbenchLayout persists workbench_layout from sync/restore without emitting to outbox.
func (s *Store) SyncSaveWorkbenchLayout(l WorkbenchLayout) error {
	return s.saveLayout(workbenchLayoutKey, l)
}

// GetSidebarOrder returns the saved module rail order (empty when never saved).
func (s *Store) GetSidebarOrder() (WorkbenchLayout, error) { return s.getLayout(sidebarOrderKey) }

// SaveSidebarOrder stores the module rail order as given (callers normalise it first).
func (s *Store) SaveSidebarOrder(l WorkbenchLayout) error {
	if err := s.saveLayout(sidebarOrderKey, l); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "sidebar_order", false)
	return nil
}

// SyncSaveSidebarOrder persists sidebar_order from sync/restore without emitting to outbox.
func (s *Store) SyncSaveSidebarOrder(l WorkbenchLayout) error {
	return s.saveLayout(sidebarOrderKey, l)
}

func (s *Store) getLayout(key string) (WorkbenchLayout, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, key).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkbenchLayout{Order: []string{}, Hidden: []string{}}, nil
	}
	if err != nil {
		return WorkbenchLayout{}, err
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		return WorkbenchLayout{}, err
	}
	var l WorkbenchLayout
	if plain != "" {
		if err := json.Unmarshal([]byte(plain), &l); err != nil {
			return WorkbenchLayout{}, fmt.Errorf("解析布局失败: %w", err)
		}
	}
	if l.Order == nil {
		l.Order = []string{}
	}
	if l.Hidden == nil {
		l.Hidden = []string{}
	}
	// 只转换读取视图，不因打开页面写入偏好或产生同步回环。可见性始终由连接器清单决定。
	upgradeExternalLayout(key, &l)
	return l, nil
}

// upgradeExternalLayout 输入布局键 key 和已解码的布局 l，原地归一化历史位置，不读写数据库、无返回值或错误。
// 同时存在新旧标识时保留用户显式保存的新位置和宽度，防止重复图标或重复工作台块。
func upgradeExternalLayout(key string, l *WorkbenchLayout) {
	aliases := map[string]string{"market": "connector:market-v2", "market-v2": "connector:market-v2"}
	if key == workbenchLayoutKey {
		aliases = map[string]string{}
		for _, id := range []string{"cn", "crypto", "hk", "us"} {
			aliases["market-"+id] = "connector:market-v2:" + id
		}
	}
	// 输入有序标识 ids，返回原地更新后的去重序列。无效旧项仅在有替代位置时移除。
	rename := func(ids []string) []string {
		present := make(map[string]bool, len(ids))
		for _, id := range ids {
			present[id] = true
		}
		out := ids[:0]
		for _, id := range ids {
			if next, ok := aliases[id]; ok {
				if present[next] {
					continue
				}
				id = next
				present[id] = true
			}
			out = append(out, id)
		}
		return out
	}
	l.Order, l.Hidden, l.Side = rename(l.Order), rename(l.Hidden), rename(l.Side)
	for old, next := range aliases {
		if span, ok := l.Spans[old]; ok {
			if _, saved := l.Spans[next]; !saved {
				l.Spans[next] = span
			}
			delete(l.Spans, old)
		}
	}
}

func (s *Store) saveLayout(key string, l WorkbenchLayout) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, key, enc, time.Now().UTC())
	return err
}
