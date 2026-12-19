package store

import (
	"os"
	"os/user"
	"runtime"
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

func currentOSUsername() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return strings.TrimSpace(u.Username)
	}
	if v := strings.TrimSpace(os.Getenv("USER")); v != "" {
		return v
	}
	return "local"
}

func localRuntimeArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	case "amd64":
		return "amd64"
	default:
		if runtime.GOARCH != "" {
			return runtime.GOARCH
		}
		return "amd64"
	}
}

// LocalHost synthesizes a transient Host descriptor representing the machine running this Dashbord
// process. It is never persisted in the `hosts` table and never emitted to multi-device sync.
func (s *Store) LocalHost() *Host {
	fam := OSLinux
	if runtime.GOOS == "darwin" {
		fam = OSDarwin
	}
	arch := localRuntimeArch()
	osInfo := runtime.GOOS + "/" + arch
	if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		osInfo = strings.TrimSpace(hn) + " (" + osInfo + ")"
	}
	var sudoPass string
	if s != nil {
		sudoPass = s.LocalSudoPassword()
	}
	return &Host{
		ID:              LocalHostID,
		Name:            "本机",
		GroupName:       "本机",
		Host:            "127.0.0.1",
		Port:            0,
		Username:        currentOSUsername(),
		OSFamily:        fam,
		OSInfo:          osInfo,
		Arch:            arch,
		Status:          "online",
		SudoPassword:    sudoPass,
		HasSudoPassword: sudoPass != "",
	}
}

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
