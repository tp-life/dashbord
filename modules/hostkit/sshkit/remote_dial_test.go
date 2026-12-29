package sshkit

import "testing"

func TestExtractCheckURL(t *testing.T) {
	banner := "To authenticate, visit: https://login.tailscale.com/a/1234567890abcdef.\n"
	got := extractCheckURL(banner)
	want := "https://login.tailscale.com/a/1234567890abcdef"
	if got != want {
		t.Fatalf("extractCheckURL = %q, want %q", got, want)
	}
	if extractCheckURL("Welcome to Ubuntu 24.04 LTS") != "" {
		t.Fatal("expected empty check URL for ordinary banner")
	}
}

func TestBuildStrictAuthMethodsNoFallback(t *testing.T) {
	if _, err := buildStrictAuthMethods(StrictDialOptions{AuthType: "password"}); err == nil {
		t.Fatal("password auth without password must fail")
	}
	if _, err := buildStrictAuthMethods(StrictDialOptions{AuthType: "key_file"}); err == nil {
		t.Fatal("key_file auth without path must fail")
	}
	if _, err := buildStrictAuthMethods(StrictDialOptions{AuthType: "managed_key"}); err == nil {
		t.Fatal("managed_key auth without key content must fail")
	}
	methods, err := buildStrictAuthMethods(StrictDialOptions{AuthType: "tailscale_ssh"})
	if err != nil || len(methods) != 1 {
		t.Fatalf("tailscale_ssh expected 1 method, got (%d, %v)", len(methods), err)
	}
}
