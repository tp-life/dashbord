package deploystore

import (
	"encoding/json"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/model"
)

// HostActionsPrefsKey is the app_settings key of the host quick-action preferences (extension
// visibility/order and pinned built-in items in the host menu). They sync as the "host_actions_prefs"
// entity of the "hosts" module.
const HostActionsPrefsKey = "host_actions_prefs"

// legacyEncPrefix marks values written by the pre-module flagship store ("enc:v1:" + ciphertext in
// app_settings.value_enc). They are still read; new writes use the kernel sealed-setting format,
// which older flagship builds also read (their fallback decrypts the bare ciphertext).
const legacyEncPrefix = "enc:v1:"

// GetHostActionsPrefs returns the saved preferences merged with defaults.
func (s *Store) GetHostActionsPrefs() (model.HostActionsPrefs, error) {
	plain, found, err := s.wb.GetSealedSetting(HostActionsPrefsKey)
	if err != nil {
		var ok bool
		if plain, ok = s.legacyHostActionsPrefs(); !ok {
			return model.DefaultHostActionsPrefs(), err
		}
		found = true
	}
	if !found || strings.TrimSpace(plain) == "" {
		return model.DefaultHostActionsPrefs(), nil
	}
	var parsed model.HostActionsPrefs
	_ = json.Unmarshal([]byte(plain), &parsed)
	return model.NormalizeHostActionsPrefs(parsed), nil
}

// legacyHostActionsPrefs decrypts an "enc:v1:" value from a flagship database (value_enc column).
func (s *Store) legacyHostActionsPrefs() (string, bool) {
	var enc string
	if err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, HostActionsPrefsKey).Scan(&enc); err != nil {
		return "", false
	}
	enc = strings.TrimSpace(enc)
	if !strings.HasPrefix(enc, legacyEncPrefix) || s.cipher == nil {
		return "", false
	}
	plain, err := s.cipher.Decrypt(strings.TrimPrefix(enc, legacyEncPrefix))
	if err != nil {
		return "", false
	}
	return plain, true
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
