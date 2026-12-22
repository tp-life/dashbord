package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// GetAppSettingJSON decrypts and decodes an encrypted app_settings JSON row into dst.
// Returns (false, nil) when the key has never been saved.
func (s *Store) GetAppSettingJSON(key string, dst any) (bool, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, key).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	plain := enc
	if s.cipher != nil {
		var derr error
		plain, derr = s.cipher.Decrypt(enc)
		if derr != nil {
			return false, derr
		}
	}
	if plain == "" {
		return true, nil
	}
	if err := json.Unmarshal([]byte(plain), dst); err != nil {
		return false, fmt.Errorf("解析配置 %s 失败: %w", key, err)
	}
	return true, nil
}

// SaveAppSettingJSON encrypts and persists src under app_settings[key].
// This low-level helper does NOT emit to sync_outbox; callers responsible for synced settings
// must call RecordSyncChange separately.
func (s *Store) SaveAppSettingJSON(key string, src any) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	enc := string(raw)
	if s.cipher != nil {
		var eerr error
		enc, eerr = s.cipher.Encrypt(string(raw))
		if eerr != nil {
			return eerr
		}
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, key, enc, time.Now().UTC())
	return err
}

// FeaturesLocalKey stores per-device builtin module switches in app_settings.
// Strictly machine-local (excluded from multi-device sync per AGENTS.md 1.1-3).
const FeaturesLocalKey = "features_local"

// GetLocalFeatures returns user-overridden per-device feature switches (absent keys use defaults).
func (s *Store) GetLocalFeatures() (map[string]bool, error) {
	out := map[string]bool{}
	ok, err := s.GetAppSettingJSON(FeaturesLocalKey, &out)
	if err != nil {
		return nil, err
	}
	if !ok || out == nil {
		return map[string]bool{}, nil
	}
	return out, nil
}

// SaveLocalFeatures persists per-device feature switch overrides without recording sync changes.
func (s *Store) SaveLocalFeatures(overrides map[string]bool) error {
	if overrides == nil {
		overrides = map[string]bool{}
	}
	return s.SaveAppSettingJSON(FeaturesLocalKey, overrides)
}

func (s *Store) getEncryptedSetting(key string, dest any) (bool, error) {
	return s.GetAppSettingJSON(key, dest)
}

func (s *Store) saveEncryptedSetting(key string, v any) error {
	return s.SaveAppSettingJSON(key, v)
}
