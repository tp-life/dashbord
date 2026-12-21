package crypto

import (
	"errors"

	wbcrypto "github.com/tp-life/dashbord/pkg/workbench/crypto"
)

// Cipher aliases pkg/workbench/crypto.Cipher so Dashbord's store and standalone Workbench modules
// share the exact same master-key encryption instance without wrapping.
type Cipher = wbcrypto.Cipher

// KeychainMarker is written next to master.key's location when the desktop shell moved the key
// into the system key ring.
const KeychainMarker = wbcrypto.KeychainMarker

// ErrKeyInKeychain is returned by LoadOrCreate when the key lives in the system key ring.
var ErrKeyInKeychain = errors.New("主密钥保存在系统钥匙串中：请通过 Dashbord 桌面端启动，或先在桌面端「设置 › 桌面端」导出回 master.key 文件")

func LoadOrCreate(keyPath string) (*Cipher, error) {
	c, err := wbcrypto.LoadOrCreate(keyPath)
	if errors.Is(err, wbcrypto.ErrKeyInKeychain) {
		return nil, ErrKeyInKeychain
	}
	return c, err
}

func FromKey(key []byte) (*Cipher, error) {
	return wbcrypto.FromKey(key)
}
