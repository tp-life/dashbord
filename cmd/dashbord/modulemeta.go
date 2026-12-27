package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/config"
	"dashbord/internal/store"
)

type moduleMetaDump struct {
	Modules []module.Manifest `json:"modules"`
}

// dumpModuleMeta assembles the flagship's modules against a throwaway temp directory (touching no
// user data and opening no network sockets) and writes their enriched Manifests as JSON to stdout.
func dumpModuleMeta() error {
	dir, err := os.MkdirTemp("", "dashbord-modulemeta-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	cfg := config.Config{
		DataDir:      dir,
		ArtifactsDir: filepath.Join(dir, "artifacts"),
		ListenAddr:   "127.0.0.1:0",
		Profile:      config.ProfileDesktop,
		AllowExec:    true,
	}
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		return fmt.Errorf("create temp key: %w", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		return fmt.Errorf("open temp store: %w", err)
	}
	defer st.Close()

	host, err := newHostServices(&cfg, st, "", "")
	if err != nil {
		return fmt.Errorf("init host services: %w", err)
	}
	mods, err := assembleModules(host)
	if err != nil {
		return fmt.Errorf("assemble modules: %w", err)
	}
	srv := host.buildServer(mods)
	defer srv.Close()
	app, err := srv.App()
	if err != nil {
		return fmt.Errorf("build workbench app: %w", err)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(moduleMetaDump{Modules: app.Manifests()})
}
