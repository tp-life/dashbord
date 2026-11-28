package main

import (
	"log"
	"net/http"
	"time"

	"dashbord/internal/api"
	"dashbord/internal/config"
	"dashbord/internal/crypto"
	"dashbord/internal/deployer"
	"dashbord/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	cipher, err := crypto.LoadOrCreate(cfg.KeyPath)
	if err != nil {
		log.Fatalf("init master key: %v", err)
	}

	st, err := store.Open(cfg.DBPath, cipher)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()

	depEngine := &deployer.Engine{
		Store:        st,
		ArtifactsDir: cfg.ArtifactsDir,
	}
	srv := api.NewServer(st, depEngine)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	log.Printf("Dashbord 已启动 -> http://%s (数据目录: %s)", cfg.ListenAddr, cfg.DataDir)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}
