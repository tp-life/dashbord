package store

import (
	"testing"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
)

func TestPlatformMatches(t *testing.T) {
	cases := []struct {
		platforms, family string
		want              bool
	}{
		{"", hostmodel.OSDarwin, true},
		{"debian", hostmodel.OSDebian, true},
		{"debian", hostmodel.OSDarwin, false},
		{"debian", "", true}, // hosts probed before os_family existed
		{"darwin", "", false},
		{"linux", hostmodel.OSRHEL, true},
		{"linux", hostmodel.OSDarwin, false},
		{"darwin, debian", hostmodel.OSDarwin, true},
	}
	for _, c := range cases {
		if got := PlatformMatches(c.platforms, c.family); got != c.want {
			t.Errorf("PlatformMatches(%q, %q) = %v, want %v", c.platforms, c.family, got, c.want)
		}
	}
}

func TestPlatformKeys(t *testing.T) {
	if got := (&hostmodel.Host{Arch: "arm64", OSFamily: hostmodel.OSDebian}).TargetPlatform(); got != "arm64" {
		t.Errorf("linux platform = %q", got)
	}
	if got := (&hostmodel.Host{Arch: "arm64", OSFamily: hostmodel.OSDarwin}).TargetPlatform(); got != "darwin/arm64" {
		t.Errorf("darwin platform = %q", got)
	}
	if os, arch := SplitPlatform("darwin/arm64"); os != "darwin" || arch != "arm64" {
		t.Errorf("split darwin = %s %s", os, arch)
	}
	if os, arch := SplitPlatform(""); os != "linux" || arch != "amd64" {
		t.Errorf("split empty = %s %s", os, arch)
	}
}
