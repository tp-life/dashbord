package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// WorkbenchLayout is the order, visibility, column spans and right-sidebar placement of the
// workbench home blocks (widgets and module cards). Order may contain modules that are currently
// not shown (e.g. disabled connectors) so they return to their previous position when enabled again.
type WorkbenchLayout struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Spans  map[string]int `json:"spans,omitempty"`
	Side   []string       `json:"side,omitempty"`
}

const workbenchLayoutKey = "workbench_layout"

// sidebarOrderKey holds the module rail order (same shape; Hidden is unused).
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
	return l, nil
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
