package config

import (
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Build-time overridable defaults (via -ldflags "-X dashbord/internal/config.<Var>=...").
// Standard `make build` keeps every original Dashbord value intact; `make build-next` stamps
// isolated defaults (`dashbord-next`, `~/.dashbord-next/dashbord-next.db`, `127.0.0.1:9537`)
// so a preview binary can run side-by-side with an existing Dashbord instance with zero conflict.
var (
	AppID              = "dashbord"
	AppName            = "Dashbord"
	DefaultDataDirName = ".dashbord"
	DefaultDBFileName  = "dashbord.db"
	DefaultLockFile    = "dashbord.lock"
	DefaultListenAddr  = "127.0.0.1:9527"
	DefaultConsolePort = "9528"
)

// EffectiveLockFile returns DefaultLockFile (default "dashbord.lock"), overridable via -ldflags
// for side-by-side preview builds (e.g. `make build-next`).
func EffectiveLockFile() string {
	if v := strings.TrimSpace(DefaultLockFile); v != "" {
		return v
	}
	return "dashbord.lock"
}

// EffectiveAppName returns DASHBORD_APP_NAME when set, otherwise the build-time AppName.
func EffectiveAppName() string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_APP_NAME")); v != "" {
		return v
	}
	if strings.TrimSpace(AppName) != "" {
		return AppName
	}
	return "Dashbord"
}

// EffectiveAppID returns AppID (default "dashbord").
func EffectiveAppID() string {
	if strings.TrimSpace(AppID) != "" {
		return strings.TrimSpace(AppID)
	}
	return "dashbord"
}

// Runtime profiles. The profile only comes from the environment (DASHBORD_PROFILE) and is never
// persisted or synced: it describes the machine this process runs on, not user data.
const (
	ProfileDesktop = "desktop" // the user's own workstation (default)
	ProfileServer  = "server"  // a remote/headless host accessed through a browser over the network
)

type Config struct {
	ListenAddr   string
	DataDir      string
	DBPath       string
	KeyPath      string
	ArtifactsDir string

	// Profile is ProfileDesktop or ProfileServer.
	Profile string
	// AllowExec unlocks shell-equivalent capabilities (local services, scripts, code runner, file
	// browser, local terminals) in the server profile. Environment only (DASHBORD_ALLOW_EXEC=1), so a
	// holder of the panel password cannot turn it on remotely.
	AllowExec bool
}

// IsServer reports whether the process runs in the server profile.
func (c *Config) IsServer() bool { return c.Profile == ProfileServer }

// RequireAuth reports whether the panel must never run without authentication: in the server
// profile, or whenever the panel listens on a non-loopback address.
func (c *Config) RequireAuth() bool {
	return c.IsServer() || !IsLoopbackListen(c.ListenAddr)
}

// IsLoopbackListen reports whether addr (host:port) only accepts loopback connections.
// An empty host ("":9527) or an unspecified IP listens on every interface.
func IsLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ParseProfile normalizes a DASHBORD_PROFILE value.
func ParseProfile(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), ProfileServer) {
		return ProfileServer
	}
	return ProfileDesktop
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func resolveDBPath(dataDir string) (string, error) {
	raw := strings.TrimSpace(os.Getenv("DASHBORD_DB_FILE"))
	if raw == "" {
		name := strings.TrimSpace(DefaultDBFileName)
		if name == "" {
			name = "dashbord.db"
		}
		return filepath.Join(dataDir, name), nil
	}
	if filepath.IsAbs(raw) || strings.ContainsRune(raw, filepath.Separator) || strings.ContainsRune(raw, '/') {
		if err := os.MkdirAll(filepath.Dir(raw), 0o700); err != nil {
			return "", err
		}
		return raw, nil
	}
	return filepath.Join(dataDir, raw), nil
}

func Load() (*Config, error) {
	dataDir := os.Getenv("DASHBORD_DATA_DIR")
	if dataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dirName := strings.TrimSpace(DefaultDataDirName)
		if dirName == "" {
			dirName = ".dashbord"
		}
		dataDir = filepath.Join(home, dirName)
	}

	artifactsDir := filepath.Join(dataDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		return nil, err
	}

	dbPath, err := resolveDBPath(dataDir)
	if err != nil {
		return nil, err
	}

	addr := os.Getenv("DASHBORD_ADDR")
	if addr == "" {
		addr = strings.TrimSpace(DefaultListenAddr)
		if addr == "" {
			addr = "127.0.0.1:9527"
		}
	}

	return &Config{
		ListenAddr:   addr,
		DataDir:      dataDir,
		DBPath:       dbPath,
		KeyPath:      filepath.Join(dataDir, "master.key"),
		ArtifactsDir: artifactsDir,
		Profile:      ParseProfile(os.Getenv("DASHBORD_PROFILE")),
		AllowExec:    envBool("DASHBORD_ALLOW_EXEC"),
	}, nil
}
