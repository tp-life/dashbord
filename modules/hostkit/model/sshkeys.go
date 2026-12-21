package model

import "time"

// SSHKey is a reusable managed SSH private key stored encrypted in the local vault and
// optionally synced (E2EE) across devices when sync_credentials is enabled.
type SSHKey struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Fingerprint   string    `json:"fingerprint"`
	HasPrivateKey bool      `json:"has_private_key"`
	HasPassphrase bool      `json:"has_passphrase"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	// Decrypted secrets (never serialized to API JSON).
	PrivateKey string `json:"-"`
	Passphrase string `json:"-"`
}

// SSHKeyInput is the create/update payload for an SSHKey.
type SSHKeyInput struct {
	Name            string `json:"name"`
	PrivateKey      string `json:"private_key"`
	Passphrase      string `json:"passphrase"`
	ClearPassphrase bool   `json:"clear_passphrase,omitempty"`
}
