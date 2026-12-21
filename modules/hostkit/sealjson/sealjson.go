// Package sealjson encrypts JSON column values with the host master key using the flagship store's
// "enc:v1:" format, so host-module stores read and write the same rows as internal/store.
package sealjson

import (
	"encoding/json"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
)

// Prefix marks an encrypted column value; values without it are legacy plaintext JSON.
const Prefix = "enc:v1:"

// Marshal JSON-encodes v and encrypts it with c.
func Marshal(c *crypto.Cipher, v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc, err := c.Encrypt(string(raw))
	if err != nil {
		return "", err
	}
	return Prefix + enc, nil
}

// Unmarshal decodes a value written by Marshal (or legacy plaintext JSON) into dest, ignoring errors.
func Unmarshal(c *crypto.Cipher, stored string, dest any) { _ = UnmarshalChecked(c, stored, dest) }

// UnmarshalChecked is Unmarshal reporting whether the value decoded cleanly ("" counts as clean).
func UnmarshalChecked(c *crypto.Cipher, stored string, dest any) bool {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return true
	}
	if strings.HasPrefix(stored, Prefix) {
		plain, err := c.Decrypt(strings.TrimPrefix(stored, Prefix))
		if err != nil || plain == "" {
			return false
		}
		return json.Unmarshal([]byte(plain), dest) == nil
	}
	return json.Unmarshal([]byte(stored), dest) == nil
}
