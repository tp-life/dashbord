package sftpkit

import "testing"

func TestResolvePath(t *testing.T) {
	cases := []struct {
		raw, home, want string
		wantErr         bool
	}{
		{"", "/home/alice", "/home/alice", false},
		{"~", "/home/alice", "/home/alice", false},
		{"~/work/a.txt", "/home/alice", "/home/alice/work/a.txt", false},
		{"rel/file", "/home/alice", "/home/alice/rel/file", false},
		{"/etc/nginx/../hosts", "/home/alice", "/etc/hosts", false},
		{"bad\x00path", "/home/alice", "", true},
	}
	for _, tc := range cases {
		got, err := ResolvePath(tc.raw, tc.home)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolvePath(%q, %q) expected error", tc.raw, tc.home)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ResolvePath(%q, %q) = (%q, %v), want (%q, nil)", tc.raw, tc.home, got, err, tc.want)
		}
	}
}

func TestValidateDeletePath(t *testing.T) {
	for _, bad := range []string{"/", "/etc", "/home", "/home/alice", "/Users"} {
		if err := ValidateDeletePath(bad, "/home/alice"); err == nil {
			t.Errorf("expected ValidateDeletePath(%q) to fail", bad)
		}
	}
	if err := ValidateDeletePath("/home/alice/tmp/file.txt", "/home/alice"); err != nil {
		t.Errorf("unexpected error for safe path: %v", err)
	}
}

func TestIsLikelyBinary(t *testing.T) {
	if IsLikelyBinary([]byte("hello 世界\nline 2\t\r\n")) {
		t.Fatal("valid UTF-8 text should not be marked binary")
	}
	if !IsLikelyBinary([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01}) {
		t.Fatal("binary with NUL byte should be marked binary")
	}
}
