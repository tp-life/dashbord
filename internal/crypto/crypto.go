package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type Cipher struct {
	aead cipher.AEAD
}

// KeychainMarker is written next to master.key's location when the desktop shell moved the key
// into the system key ring (docs/plans/desktop-app.md §7). Its presence stops LoadOrCreate from
// silently generating a fresh key — which would make every encrypted field unreadable — when a
// headless start (systemd / launchd / terminal) finds no master.key.
const KeychainMarker = "master.key.keychain"

// ErrKeyInKeychain is returned by LoadOrCreate when the key lives in the system key ring.
var ErrKeyInKeychain = errors.New("主密钥保存在系统钥匙串中：请通过 Dashbord 桌面端启动，或先在桌面端「设置 › 桌面端」导出回 master.key 文件")

func LoadOrCreate(keyPath string) (*Cipher, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read master key: %w", err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(keyPath), KeychainMarker)); err == nil {
			return nil, ErrKeyInKeychain
		}
		key := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate master key: %w", err)
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			return nil, fmt.Errorf("write master key: %w", err)
		}
		return FromKey(key)
	}
	return FromKey(data)
}

// FromKey builds a cipher from a 32-byte master key (the desktop shell passes it through a pipe,
// see --master-key-fd). The caller may wipe key afterwards.
func FromKey(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("invalid master key length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

func (c *Cipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *Cipher) Decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
