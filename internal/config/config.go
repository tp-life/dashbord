package config

import (
	"net"
	"os"
	"path/filepath"
	"strings"
)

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

func Load() (*Config, error) {
	dataDir := os.Getenv("DASHBORD_DATA_DIR")
	if dataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dataDir = filepath.Join(home, ".dashbord")
	}

	artifactsDir := filepath.Join(dataDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		return nil, err
	}

	addr := os.Getenv("DASHBORD_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9527"
	}

	return &Config{
		ListenAddr:   addr,
		DataDir:      dataDir,
		DBPath:       filepath.Join(dataDir, "dashbord.db"),
		KeyPath:      filepath.Join(dataDir, "master.key"),
		ArtifactsDir: artifactsDir,
		Profile:      ParseProfile(os.Getenv("DASHBORD_PROFILE")),
		AllowExec:    envBool("DASHBORD_ALLOW_EXEC"),
	}, nil
}
