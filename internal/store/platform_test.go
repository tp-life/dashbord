package store

import "testing"

func TestPlatformMatches(t *testing.T) {
	cases := []struct {
		platforms, family string
		want              bool
	}{
		{"", OSDarwin, true},
		{"debian", OSDebian, true},
		{"debian", OSDarwin, false},
		{"debian", "", true}, // hosts probed before os_family existed
		{"darwin", "", false},
		{"linux", OSRHEL, true},
		{"linux", OSDarwin, false},
		{"darwin, debian", OSDarwin, true},
	}
	for _, c := range cases {
		if got := PlatformMatches(c.platforms, c.family); got != c.want {
			t.Errorf("PlatformMatches(%q, %q) = %v, want %v", c.platforms, c.family, got, c.want)
		}
	}
}

func TestPlatformKeys(t *testing.T) {
	if got := (&Host{Arch: "arm64", OSFamily: OSDebian}).TargetPlatform(); got != "arm64" {
		t.Errorf("linux platform = %q", got)
	}
	if got := (&Host{Arch: "arm64", OSFamily: OSDarwin}).TargetPlatform(); got != "darwin/arm64" {
		t.Errorf("darwin platform = %q", got)
	}
	if os, arch := SplitPlatform("darwin/arm64"); os != "darwin" || arch != "arm64" {
		t.Errorf("split darwin = %s %s", os, arch)
	}
	if os, arch := SplitPlatform(""); os != "linux" || arch != "amd64" {
		t.Errorf("split empty = %s %s", os, arch)
	}
}
