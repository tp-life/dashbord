package store

import (
	"sort"
	"strings"
)

// OS families detected by the host probe. Linux distributions are grouped by their package manager
// lineage; anything systemd-based that is not recognised falls back to OSLinux.
const (
	OSDebian = "debian"
	OSRHEL   = "rhel"
	OSArch   = "arch"
	OSSUSE   = "suse"
	OSAlpine = "alpine"
	OSLinux  = "linux"
	OSDarwin = "darwin"
)

// IsDarwin reports whether the host runs macOS.
func (h *Host) IsDarwin() bool { return h != nil && h.OSFamily == OSDarwin }

// TargetOS is the GOOS-style operating system to build artifacts for.
func (h *Host) TargetOS() string {
	if h.IsDarwin() {
		return "darwin"
	}
	return "linux"
}

// TargetPlatform is the artifact platform key for this host. Linux keeps the bare arch ("amd64") so artifacts
// built before multi-OS support stay valid; other systems are prefixed with their OS ("darwin/arm64").
func (h *Host) TargetPlatform() string {
	arch := h.Arch
	if arch == "" {
		arch = "amd64"
	}
	return JoinPlatform(h.TargetOS(), arch)
}

// JoinPlatform builds a platform key; see Host.TargetPlatform.
func JoinPlatform(goos, arch string) string {
	if goos == "" || goos == "linux" {
		return arch
	}
	return goos + "/" + arch
}

// SplitPlatform parses a platform key ("amd64", "linux/arm64", "darwin/arm64") into OS and arch.
func SplitPlatform(p string) (goos, arch string) {
	p = strings.TrimSpace(p)
	if i := strings.IndexByte(p, '/'); i >= 0 {
		goos, arch = p[:i], p[i+1:]
	} else {
		arch = p
	}
	if goos == "" {
		goos = "linux"
	}
	if arch == "" {
		arch = "amd64"
	}
	return goos, arch
}

// NormalizePlatforms lower-cases, de-duplicates and sorts a comma-separated platform list.
func NormalizePlatforms(s string) string {
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(s, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// PlatformMatches reports whether a script tagged with platforms may run on a host of the given family.
// An empty tag list matches everything; "linux" matches every non-macOS family. An unprobed host
// (family "") only matches untagged scripts and generic "linux" ones, as before multi-OS support.
func PlatformMatches(platforms, family string) bool {
	platforms = NormalizePlatforms(platforms)
	if platforms == "" {
		return true
	}
	for _, p := range strings.Split(platforms, ",") {
		switch {
		case p == family && family != "":
			return true
		case p == OSLinux && family != OSDarwin:
			return true
		case family == "" && p == OSDebian:
			// Hosts probed before os_family existed were all treated as Debian/Ubuntu.
			return true
		}
	}
	return false
}
