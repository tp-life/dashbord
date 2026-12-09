package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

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

func (s *Store) migrateSSHKeys() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS ssh_keys (
	id              TEXT PRIMARY KEY,
	name            TEXT NOT NULL,
	private_key_enc TEXT NOT NULL DEFAULT '',
	passphrase_enc  TEXT NOT NULL DEFAULT '',
	fingerprint     TEXT NOT NULL DEFAULT '',
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS host_local_overrides (
	host_id        TEXT PRIMARY KEY,
	local_key_path TEXT NOT NULL DEFAULT '',
	updated_at     DATETIME NOT NULL
);
`)
	if err != nil {
		return err
	}
	return s.ensureColumn("hosts", "ssh_key_id", "TEXT NOT NULL DEFAULT ''")
}

// computeSSHKeyFingerprint parses a PEM private key (with optional passphrase) and returns its SHA256 fingerprint.
func computeSSHKeyFingerprint(pemText, passphrase string) (string, error) {
	pemText = strings.TrimSpace(pemText)
	if pemText == "" {
		return "", errors.New("请粘贴 SSH 私钥内容（PEM 格式）")
	}
	signer, err := ssh.ParsePrivateKey([]byte(pemText))
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			if passphrase == "" {
				return "", errors.New("该私钥已加密，请填写私钥口令")
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(pemText), []byte(passphrase))
			if err != nil {
				return "", fmt.Errorf("私钥口令错误或私钥格式无效: %w", err)
			}
		} else {
			return "", fmt.Errorf("无法解析 SSH 私钥: %w", err)
		}
	}
	return ssh.FingerprintSHA256(signer.PublicKey()), nil
}

func (s *Store) scanSSHKey(r rowScanner) (*SSHKey, error) {
	var k SSHKey
	var privEnc, passEnc string
	err := r.Scan(&k.ID, &k.Name, &privEnc, &passEnc, &k.Fingerprint, &k.CreatedAt, &k.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if privEnc != "" {
		if plain, err := s.cipher.Decrypt(privEnc); err == nil {
			k.PrivateKey = plain
			k.HasPrivateKey = plain != ""
		}
	}
	if passEnc != "" {
		if plain, err := s.cipher.Decrypt(passEnc); err == nil {
			k.Passphrase = plain
			k.HasPassphrase = plain != ""
		}
	}
	return &k, nil
}

// ListSSHKeys returns all managed SSH keys ordered by name.
func (s *Store) ListSSHKeys() ([]SSHKey, error) {
	rows, err := s.db.Query(`SELECT id, name, private_key_enc, passphrase_enc, fingerprint, created_at, updated_at FROM ssh_keys ORDER BY name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SSHKey{}
	for rows.Next() {
		k, err := s.scanSSHKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

// GetSSHKey returns one managed SSH key with decrypted private key & passphrase (in memory).
func (s *Store) GetSSHKey(id string) (*SSHKey, error) {
	return s.scanSSHKey(s.db.QueryRow(`SELECT id, name, private_key_enc, passphrase_enc, fingerprint, created_at, updated_at FROM ssh_keys WHERE id=?`, id))
}

// CreateSSHKey validates and stores a new managed SSH key.
func (s *Store) CreateSSHKey(in SSHKeyInput) (*SSHKey, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("请填写密钥名称")
	}
	fp, err := computeSSHKeyFingerprint(in.PrivateKey, in.Passphrase)
	if err != nil {
		return nil, err
	}
	privEnc, err := s.cipher.Encrypt(strings.TrimSpace(in.PrivateKey))
	if err != nil {
		return nil, err
	}
	passEnc, err := s.cipher.Encrypt(in.Passphrase)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err = s.db.Exec(`INSERT INTO ssh_keys (id, name, private_key_enc, passphrase_enc, fingerprint, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, name, privEnc, passEnc, fp, now, now)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPreferences, "ssh_key", id, false)
	return s.GetSSHKey(id)
}

// UpdateSSHKey updates a managed SSH key's name and optionally replaces its private key or passphrase.
func (s *Store) UpdateSSHKey(id string, in SSHKeyInput) (*SSHKey, error) {
	cur, err := s.GetSSHKey(id)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = cur.Name
	}
	priv := cur.PrivateKey
	if strings.TrimSpace(in.PrivateKey) != "" {
		priv = strings.TrimSpace(in.PrivateKey)
	}
	pass := cur.Passphrase
	if in.Passphrase != "" {
		pass = in.Passphrase
	} else if in.ClearPassphrase {
		pass = ""
	}
	fp := cur.Fingerprint
	if priv != "" {
		if computed, err := computeSSHKeyFingerprint(priv, pass); err != nil {
			return nil, err
		} else {
			fp = computed
		}
	}
	privEnc, err := s.cipher.Encrypt(priv)
	if err != nil {
		return nil, err
	}
	passEnc, err := s.cipher.Encrypt(pass)
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`UPDATE ssh_keys SET name=?, private_key_enc=?, passphrase_enc=?, fingerprint=?, updated_at=? WHERE id=?`,
		name, privEnc, passEnc, fp, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPreferences, "ssh_key", id, false)
	return s.GetSSHKey(id)
}

// DeleteSSHKey deletes a managed SSH key if no host references it.
func (s *Store) DeleteSSHKey(id string) error {
	rows, err := s.db.Query(`SELECT name FROM hosts WHERE ssh_key_id=? AND auth_type='managed_key'`, id)
	if err == nil {
		var usedBy []string
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				usedBy = append(usedBy, n)
			}
		}
		_ = rows.Close()
		if len(usedBy) > 0 {
			return fmt.Errorf("无法删除：以下机器正在使用该托管密钥（%s），请先更改它们的认证方式", strings.Join(usedBy, "、"))
		}
	}
	res, err := s.db.Exec(`DELETE FROM ssh_keys WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var affectedGitAccounts []string
	if gRows, gErr := s.db.Query(`SELECT id FROM git_accounts WHERE ssh_key_id=?`, id); gErr == nil {
		for gRows.Next() {
			var gid string
			if gRows.Scan(&gid) == nil {
				affectedGitAccounts = append(affectedGitAccounts, gid)
			}
		}
		_ = gRows.Close()
	}
	_, _ = s.db.Exec(`UPDATE git_accounts SET ssh_key_id='' WHERE ssh_key_id=?`, id)
	s.RecordSyncChange(SyncModPreferences, "ssh_key", id, true)
	for _, gid := range affectedGitAccounts {
		s.RecordSyncChange(SyncModPreferences, "git_account", gid, false)
	}
	return nil
}

// SyncUpsertSSHKey inserts or updates a managed SSH key from sync without emitting to outbox.
// When incoming PrivateKey is empty (e.g. sync_credentials=false), any existing local key material is preserved.
func (s *Store) SyncUpsertSSHKey(k SSHKey) error {
	cur, _ := s.GetSSHKey(k.ID)
	priv := k.PrivateKey
	pass := k.Passphrase
	if priv == "" && cur != nil {
		priv = cur.PrivateKey
		if pass == "" {
			pass = cur.Passphrase
		}
	}
	privEnc, err := s.cipher.Encrypt(priv)
	if err != nil {
		return err
	}
	passEnc, err := s.cipher.Encrypt(pass)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if k.CreatedAt.IsZero() {
		k.CreatedAt = now
	}
	_, err = s.db.Exec(`
		INSERT INTO ssh_keys (id, name, private_key_enc, passphrase_enc, fingerprint, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, private_key_enc=excluded.private_key_enc,
			passphrase_enc=excluded.passphrase_enc, fingerprint=excluded.fingerprint,
			updated_at=excluded.updated_at
	`, k.ID, k.Name, privEnc, passEnc, k.Fingerprint, k.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteSSHKey removes a managed SSH key from sync without emitting to outbox.
func (s *Store) SyncDeleteSSHKey(id string) error {
	_, err := s.db.Exec(`DELETE FROM ssh_keys WHERE id=?`, id)
	return err
}

// SetHostLocalKeyPath sets or clears a machine-local key_file path override (NEVER synced!).
func (s *Store) SetHostLocalKeyPath(hostID, localPath string) error {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		_, err := s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, hostID)
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO host_local_overrides (host_id, local_key_path, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(host_id) DO UPDATE SET local_key_path=excluded.local_key_path, updated_at=excluded.updated_at
	`, hostID, localPath, time.Now().UTC())
	return err
}

// GetHostLocalKeyPath returns the local override key_file path for hostID, or "".
func (s *Store) GetHostLocalKeyPath(hostID string) string {
	var p string
	_ = s.db.QueryRow(`SELECT local_key_path FROM host_local_overrides WHERE host_id=?`, hostID).Scan(&p)
	return p
}

// checkLocalKeyFileExists checks whether a key_file path (supporting ~/) exists on disk on this machine.
func checkLocalKeyFileExists(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	_, err := os.Stat(p)
	return err == nil
}
