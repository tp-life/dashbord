// 宿主偏好拥有托管密钥。历史建表仅兼容旧库，运行时不读取主机或部署私有表。
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	hostmodel "dashbord/modules/hostkit/model"
)

// SSH key vault types live in modules/hostkit/model (hosts reference vault keys).
type (
	SSHKey      = hostmodel.SSHKey
	SSHKeyInput = hostmodel.SSHKeyInput
)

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

// scanSSHKey 接收 r（rowScanner，密钥查询行），返回本机密钥或不存在、扫描及解密错误。
// 解密失败不能当作空凭据，否则元数据合入和改名可能把仍可恢复的密文写成空值。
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
		k.PrivateKey, err = s.cipher.Decrypt(privEnc)
		if err != nil {
			return nil, errors.New("无法解密本机托管密钥")
		}
		k.HasPrivateKey = k.PrivateKey != ""
	}
	if passEnc != "" {
		k.Passphrase, err = s.cipher.Decrypt(passEnc)
		if err != nil {
			return nil, errors.New("无法解密本机托管密钥口令")
		}
		k.HasPassphrase = k.Passphrase != ""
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

// UpdateSSHKey 接收 id（密钥标识）及 in（SSHKeyInput，名称与可选凭据），返回更新记录或校验、加密和读写错误。
// 本机密钥锁保护读取旧凭据到单条更新和登记的过程，避免删除后遗留修改出站。
func (s *Store) UpdateSSHKey(id string, in SSHKeyInput) (*SSHKey, error) {
	s.managedKeyMu.Lock()
	defer s.managedKeyMu.Unlock()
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

// SyncUpsertSSHKey 接收 k（SSHKey，已授权的远端密钥投影），返回读取、加密或写入错误。
// 空凭据必须保留本机已有内容。持有密钥锁至合入事务提交，防止本机删除与远端恢复交错。
func (s *Store) SyncUpsertSSHKey(k SSHKey) error {
	s.managedKeyMu.Lock()
	defer s.managedKeyMu.Unlock()
	cur, readErr := s.GetSSHKey(k.ID)
	if readErr != nil && !errors.Is(readErr, ErrNotFound) && !errors.Is(readErr, sql.ErrNoRows) {
		return readErr
	}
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
	return s.applyRemoteKey(k.ID, `
		INSERT INTO ssh_keys (id, name, private_key_enc, passphrase_enc, fingerprint, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, private_key_enc=excluded.private_key_enc,
			passphrase_enc=excluded.passphrase_enc, fingerprint=excluded.fingerprint,
			updated_at=excluded.updated_at
	`, k.ID, k.Name, privEnc, passEnc, k.Fingerprint, k.CreatedAt.UTC(), now)
}

// SyncDeleteSSHKey 接收 id（远端删除的密钥标识），返回合入事务错误。保留可能暂时悬空的本机绑定，不再产生同步变更。
func (s *Store) SyncDeleteSSHKey(id string) error {
	s.managedKeyMu.Lock()
	defer s.managedKeyMu.Unlock()
	return s.applyRemoteKey(id, "DELETE FROM ssh_keys WHERE id=?", id)
}
