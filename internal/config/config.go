package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	ListenAddr   string
	DataDir      string
	DBPath       string
	KeyPath      string
	ArtifactsDir string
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
	}, nil
}
