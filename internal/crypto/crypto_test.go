package crypto_test

import (
	"path/filepath"
	"testing"

	"dashbord/internal/crypto"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "master.key")

	c1, err := crypto.LoadOrCreate(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}

	secret := "SudoP@ssw0rd!2026"
	enc, err := c1.Encrypt(secret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if enc == secret || enc == "" {
		t.Fatalf("expected encrypted string, got %q", enc)
	}

	// Reload from persisted key file
	c2, err := crypto.LoadOrCreate(keyPath)
	if err != nil {
		t.Fatalf("reload LoadOrCreate: %v", err)
	}
	plain, err := c2.Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if plain != secret {
		t.Fatalf("want %q, got %q", secret, plain)
	}
}
