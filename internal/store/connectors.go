package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Connector is the saved configuration of one external-tool integration.
//
// Settings holds non-secret values (URL, username, binary path, execution target ...). Secrets holds
// credentials; both are stored encrypted, and Secrets is never serialized to API responses — handlers
// report only which secret keys are set.
type Connector struct {
	ID        string            `json:"id"`
	Enabled   bool              `json:"enabled"`
	Settings  map[string]string `json:"settings"`
	Secrets   map[string]string `json:"-"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// ConnectorInput replaces a connector's configuration.
//
// Secrets with an empty value keep the stored secret (so the UI never needs to round-trip it);
// keys listed in ClearSecrets are removed.
type ConnectorInput struct {
	Enabled      bool              `json:"enabled"`
	Settings     map[string]string `json:"settings"`
	Secrets      map[string]string `json:"secrets"`
	ClearSecrets []string          `json:"clear_secrets"`
}

type connectorPayload struct {
	Settings map[string]string `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
}

func (s *Store) migrateConnectors() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS connectors (
	id TEXT PRIMARY KEY,
	enabled INTEGER NOT NULL DEFAULT 0,
	config_enc TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);`)
	return err
}

// GetConnector returns the saved connector, or a disabled empty one when it was never configured.
func (s *Store) GetConnector(id string) (*Connector, error) {
	var enabled int
	var enc string
	var updated time.Time
	err := s.db.QueryRow(`SELECT enabled, config_enc, updated_at FROM connectors WHERE id=?`, id).Scan(&enabled, &enc, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return &Connector{ID: id, Settings: map[string]string{}, Secrets: map[string]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var p connectorPayload
	s.unmarshalProtectedJSON(enc, &p)
	c := &Connector{ID: id, Enabled: enabled == 1, Settings: p.Settings, Secrets: p.Secrets, UpdatedAt: updated}
	if c.Settings == nil {
		c.Settings = map[string]string{}
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	return c, nil
}

// SaveConnector replaces the connector's settings and merges secrets (see ConnectorInput).
func (s *Store) SaveConnector(id string, in ConnectorInput) (*Connector, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("connector id 不能为空")
	}
	cur, err := s.GetConnector(id)
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	for k, v := range in.Settings {
		if k = strings.TrimSpace(k); k != "" {
			settings[k] = strings.TrimSpace(v)
		}
	}
	secrets := map[string]string{}
	for k, v := range cur.Secrets {
		secrets[k] = v
	}
	for k, v := range in.Secrets {
		if k = strings.TrimSpace(k); k != "" && v != "" {
			secrets[k] = v
		}
	}
	for _, k := range in.ClearSecrets {
		delete(secrets, k)
	}
	enc, err := s.marshalEncryptedJSON(connectorPayload{Settings: settings, Secrets: secrets})
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`
		INSERT INTO connectors (id, enabled, config_enc, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, config_enc=excluded.config_enc, updated_at=excluded.updated_at
	`, id, boolToInt(in.Enabled), enc, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.GetConnector(id)
}
