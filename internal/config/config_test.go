package config

import (
	"path/filepath"
	"testing"
)

func TestLoadIsolatesBuildTimeNextDefaultsAndDBFileEnv(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("DASHBORD_DATA_DIR", "")
	t.Setenv("DASHBORD_DB_FILE", "")
	t.Setenv("DASHBORD_ADDR", "")

	origDir, origDB, origAddr := DefaultDataDirName, DefaultDBFileName, DefaultListenAddr
	t.Cleanup(func() {
		DefaultDataDirName, DefaultDBFileName, DefaultListenAddr = origDir, origDB, origAddr
	})

	DefaultDataDirName = ".dashbord-next"
	DefaultDBFileName = "dashbord-next.db"
	DefaultListenAddr = "127.0.0.1:9537"

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantDir := filepath.Join(tmpHome, ".dashbord-next")
	if cfg.DataDir != wantDir {
		t.Fatalf("DataDir = %q, want %q", cfg.DataDir, wantDir)
	}
	wantDB := filepath.Join(wantDir, "dashbord-next.db")
	if cfg.DBPath != wantDB {
		t.Fatalf("DBPath = %q, want %q", cfg.DBPath, wantDB)
	}
	if cfg.ListenAddr != "127.0.0.1:9537" {
		t.Fatalf("ListenAddr = %q, want 127.0.0.1:9537", cfg.ListenAddr)
	}

	// Explicit DASHBORD_DB_FILE overrides the database file while keeping DataDir intact.
	t.Setenv("DASHBORD_DB_FILE", "custom-preview.db")
	cfg2, err := Load()
	if err != nil {
		t.Fatalf("Load with DASHBORD_DB_FILE: %v", err)
	}
	if want := filepath.Join(wantDir, "custom-preview.db"); cfg2.DBPath != want {
		t.Fatalf("DBPath with DASHBORD_DB_FILE = %q, want %q", cfg2.DBPath, want)
	}
}
