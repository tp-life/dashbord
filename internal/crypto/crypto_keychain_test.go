package crypto

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A missing master.key with the keychain marker present must not mint a new key.
func TestLoadOrCreateRefusesWhenKeyInKeychain(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeychainMarker), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "master.key")
	if _, err := LoadOrCreate(keyPath); !errors.Is(err, ErrKeyInKeychain) {
		t.Fatalf("want ErrKeyInKeychain, got %v", err)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatal("a new master.key was created")
	}
}

func TestFromKeyRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	c, err := FromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := c.Encrypt("hello")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.Decrypt(enc); err != nil || got != "hello" {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	if _, err := FromKey(key[:16]); err == nil {
		t.Fatal("short key accepted")
	}
}
