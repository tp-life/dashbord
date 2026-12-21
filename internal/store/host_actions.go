package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	"time"
)

// GetHostActionsPrefs returns saved preferences merged with defaults.
func (s *Store) GetHostActionsPrefs() (HostActionsPrefs, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key=?`, hostActionsPrefsKey).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultHostActionsPrefs(), nil
	}
	if err != nil {
		return DefaultHostActionsPrefs(), err
	}
	var parsed HostActionsPrefs
	if !s.unmarshalProtectedJSONChecked(enc, &parsed) {
		if plain, decErr := s.cipher.Decrypt(enc); decErr == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &parsed)
		}
	}
	return NormalizeHostActionsPrefs(parsed), nil
}

// SaveHostActionsPrefs validates and persists host quick-action preferences in app_settings.
func (s *Store) SaveHostActionsPrefs(in HostActionsPrefs) (HostActionsPrefs, error) {
	norm := NormalizeHostActionsPrefs(in)
	enc, err := s.marshalEncryptedJSON(norm)
	if err != nil {
		return norm, err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, hostActionsPrefsKey, enc, time.Now().UTC())
	if err != nil {
		return norm, err
	}
	s.RecordSyncChange(SyncModHosts, "host_actions_prefs", "default", false)
	return norm, nil
}

// SyncSaveHostActionsPrefs persists host quick-action preferences from sync/restore without emitting to outbox.
func (s *Store) SyncSaveHostActionsPrefs(in HostActionsPrefs) error {
	norm := NormalizeHostActionsPrefs(in)
	enc, err := s.marshalEncryptedJSON(norm)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, hostActionsPrefsKey, enc, time.Now().UTC())
	return err
}

// GetHostActionsSettings returns prefs along with current connector enabled states and effective visibility.
func (s *Store) GetHostActionsSettings() (*HostActionsSettings, error) {
	prefs, err := s.GetHostActionsPrefs()
	if err != nil {
		return nil, err
	}
	connStates := make(map[string]bool, 2)
	for _, id := range []string{"tailscale", "proxyd"} {
		if c, err := s.GetConnector(id); err == nil && c != nil {
			connStates[id] = c.Enabled
		}
	}
	return &HostActionsSettings{
		Prefs:               prefs,
		ConnectorStates:     connStates,
		EffectiveExtensions: ResolveHostExtensionVisibility(prefs, connStates),
	}, nil
}

const hostActionsPrefsKey = "host_actions_prefs"

// Host quick-action preference types live in modules/hostkit/model (used by the deploy module).
type (
	HostActionsPrefs    = hostmodel.HostActionsPrefs
	HostActionsSettings = hostmodel.HostActionsSettings
)

var (
	HostExtensionKeys       = hostmodel.HostExtensionKeys
	HostExtensionConnectors = hostmodel.HostExtensionConnectors
	KnownHostBuiltinActions = hostmodel.KnownHostBuiltinActions
)

func DefaultHostActionsPrefs() HostActionsPrefs { return hostmodel.DefaultHostActionsPrefs() }
func NormalizeHostActionsPrefs(in HostActionsPrefs) HostActionsPrefs {
	return hostmodel.NormalizeHostActionsPrefs(in)
}
func ResolveHostExtensionVisibility(prefs HostActionsPrefs, connectorStates map[string]bool) map[string]bool {
	return hostmodel.ResolveHostExtensionVisibility(prefs, connectorStates)
}
