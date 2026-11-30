package sshkit

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestParsePrivateKeyPassphrase(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	plain, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	// A stray (wrong) passphrase must not break an unencrypted key.
	if _, err := parsePrivateKey(pem.EncodeToMemory(plain), "wrong"); err != nil {
		t.Fatalf("unencrypted key with stray passphrase: %v", err)
	}
	enc, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("right"))
	if err != nil {
		t.Fatal(err)
	}
	encPEM := pem.EncodeToMemory(enc)
	if _, err := parsePrivateKey(encPEM, "right"); err != nil {
		t.Fatalf("encrypted key: %v", err)
	}
	if _, err := parsePrivateKey(encPEM, "wrong"); err == nil {
		t.Fatal("wrong passphrase must fail")
	}
	if _, err := parsePrivateKey(encPEM, ""); err == nil {
		t.Fatal("missing passphrase must fail")
	}
}
