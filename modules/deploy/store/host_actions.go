package deploystore

import (
	"encoding/json"
	"strings"

	"dashbord/modules/hostkit/model"
)

// HostActionsPrefsKey is the app_settings key of the host quick-action preferences (extension
// visibility/order and pinned built-in items in the host menu). They sync as the "host_actions_prefs"
// entity of the "hosts" module.
const HostActionsPrefsKey = "host_actions_prefs"

// GetHostActionsPrefs returns the saved preferences merged with defaults.
func (s *Store) GetHostActionsPrefs() (model.HostActionsPrefs, error) {
	// Values from the pre-module flagship store ("enc:v1:" + ciphertext) are rewritten into the
	// kernel sealed-setting format by the host when the database opens.
	plain, found, err := s.wb.GetSealedSetting(HostActionsPrefsKey)
	if err != nil {
		return model.DefaultHostActionsPrefs(), err
	}
	if !found || strings.TrimSpace(plain) == "" {
		return model.DefaultHostActionsPrefs(), nil
	}
	var parsed model.HostActionsPrefs
	_ = json.Unmarshal([]byte(plain), &parsed)
	return model.NormalizeHostActionsPrefs(parsed), nil
}

// SaveHostActionsPrefs validates and persists the preferences and records the change for sync.
func (s *Store) SaveHostActionsPrefs(in model.HostActionsPrefs) (model.HostActionsPrefs, error) {
	norm, err := s.putHostActionsPrefs(in)
	if err != nil {
		return norm, err
	}
	s.recordSyncChange(SyncModHosts, "host_actions_prefs", "default", false)
	return norm, nil
}

// SyncSaveHostActionsPrefs persists preferences from sync/restore without emitting to the outbox.
func (s *Store) SyncSaveHostActionsPrefs(in model.HostActionsPrefs) error {
	_, err := s.putHostActionsPrefs(in)
	return err
}

func (s *Store) putHostActionsPrefs(in model.HostActionsPrefs) (model.HostActionsPrefs, error) {
	norm := model.NormalizeHostActionsPrefs(in)
	raw, err := json.Marshal(norm)
	if err != nil {
		return norm, err
	}
	return norm, s.wb.SyncPutSealedSetting(HostActionsPrefsKey, string(raw))
}
