package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const hostActionsPrefsKey = "host_actions_prefs"

// HostExtensionKeys lists all manageable built-in host extensions in default display order.
var HostExtensionKeys = []string{"tailscale", "headscale", "frps", "frpc", "proxynode"}

// HostExtensionConnectors maps each host extension to the connector ID it follows in "auto" mode.
// Empty string means the extension belongs to a builtin module (组网 · FRP) and is visible by default.
var HostExtensionConnectors = map[string]string{
	"tailscale": "tailscale",
	"headscale": "tailscale",
	"frps":      "",
	"frpc":      "",
	"proxynode": "proxyd",
}

// KnownHostBuiltinActions lists built-in quick actions that can be pinned in the host row menu.
var KnownHostBuiltinActions = map[string]bool{
	"workbench.ops":        true,
	"workbench.sftp":       true,
	"workbench.extensions": true,
	"workbench.shortcuts":  true,
	"ssh.copy":             true,
	"init":                 true,
}

// HostActionsPrefs configures extension visibility/order and pinned built-in items in the host menu.
type HostActionsPrefs struct {
	Extensions     map[string]string `json:"extensions"`      // key -> "auto" | "show" | "hide"
	ExtensionOrder []string          `json:"extension_order"` // ordered extension keys
	PinnedBuiltin  []string          `json:"pinned_builtin"`  // ordered pinned built-in action IDs
}

// HostActionsSettings bundles saved preferences with live connector states and resolved visibility.
type HostActionsSettings struct {
	Prefs               HostActionsPrefs `json:"prefs"`
	ConnectorStates     map[string]bool  `json:"connector_states"`
	EffectiveExtensions map[string]bool  `json:"effective_extensions"`
}

// DefaultHostActionsPrefs returns the initial host action preferences before user customization.
func DefaultHostActionsPrefs() HostActionsPrefs {
	ext := make(map[string]string, len(HostExtensionKeys))
	for _, k := range HostExtensionKeys {
		ext[k] = "auto"
	}
	order := append([]string(nil), HostExtensionKeys...)
	return HostActionsPrefs{
		Extensions:     ext,
		ExtensionOrder: order,
		PinnedBuiltin:  []string{"workbench.ops", "workbench.sftp", "ssh.copy"},
	}
}

// NormalizeHostActionsPrefs sanitizes user preferences, filling defaults for missing keys while
// preserving an explicit empty PinnedBuiltin slice.
func NormalizeHostActionsPrefs(in HostActionsPrefs) HostActionsPrefs {
	out := HostActionsPrefs{
		Extensions:     make(map[string]string, len(HostExtensionKeys)),
		ExtensionOrder: make([]string, 0, len(HostExtensionKeys)),
		PinnedBuiltin:  make([]string, 0, len(in.PinnedBuiltin)),
	}
	for _, k := range HostExtensionKeys {
		mode := strings.ToLower(strings.TrimSpace(in.Extensions[k]))
		switch mode {
		case "auto", "show", "hide":
			out.Extensions[k] = mode
		default:
			out.Extensions[k] = "auto"
		}
	}

	seenOrder := make(map[string]bool, len(HostExtensionKeys))
	for _, k := range in.ExtensionOrder {
		k = strings.ToLower(strings.TrimSpace(k))
		if _, ok := HostExtensionConnectors[k]; ok && !seenOrder[k] {
			seenOrder[k] = true
			out.ExtensionOrder = append(out.ExtensionOrder, k)
		}
	}
	for _, k := range HostExtensionKeys {
		if !seenOrder[k] {
			out.ExtensionOrder = append(out.ExtensionOrder, k)
		}
	}

	if in.PinnedBuiltin == nil {
		out.PinnedBuiltin = append([]string(nil), DefaultHostActionsPrefs().PinnedBuiltin...)
	} else {
		seenPin := make(map[string]bool, len(in.PinnedBuiltin))
		for _, id := range in.PinnedBuiltin {
			id = strings.TrimSpace(id)
			if KnownHostBuiltinActions[id] && !seenPin[id] {
				seenPin[id] = true
				out.PinnedBuiltin = append(out.PinnedBuiltin, id)
			}
		}
	}
	return out
}

// ResolveHostExtensionVisibility merges user visibility overrides ("show" / "hide") with connector
// enabled states when an extension is set to "auto".
func ResolveHostExtensionVisibility(prefs HostActionsPrefs, connectorStates map[string]bool) map[string]bool {
	norm := NormalizeHostActionsPrefs(prefs)
	res := make(map[string]bool, len(HostExtensionKeys))
	for _, k := range HostExtensionKeys {
		switch norm.Extensions[k] {
		case "show":
			res[k] = true
		case "hide":
			res[k] = false
		default: // "auto"
			connID := HostExtensionConnectors[k]
			if connID == "" {
				res[k] = true
			} else {
				res[k] = connectorStates[connID]
			}
		}
	}
	return res
}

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
