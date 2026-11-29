package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"dashbord/internal/config"
	"dashbord/internal/core"
	"dashbord/internal/crypto"
	"dashbord/internal/deployer"
	"dashbord/internal/modules/deploy"
	"dashbord/internal/modules/localsvc"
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
	localMod, err := localsvc.New(st, filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		log.Fatalf("init local services module: %v", err)
	}
	localMod.Start()

	srv := core.New(st,
		deploy.NewServer(st, depEngine),
		localMod,
	)
	defer srv.Close()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("Dashbord 已启动 -> http://%s (数据目录: %s)", cfg.ListenAddr, cfg.DataDir)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}
