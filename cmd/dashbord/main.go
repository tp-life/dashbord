package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/tp-life/workbench/datadir"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/internal/config"
	"dashbord/internal/localmodels"
	"dashbord/internal/mcp"
)

// version is stamped at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Println(config.EffectiveAppID(), version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--dump-module-meta" {
		if err := dumpModuleMeta(); err != nil {
			log.Fatalf("dump module meta: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp-stdio" {
		cfg, err := config.Load()
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := mcp.RunStdioBridge(ctx, cfg.DataDir, os.Args[2:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "dashbord mcp-stdio: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// 子进程只加载本地模型，必须在打开宿主数据库和注册模块前分流，防止重复启动整个面板。
	if len(os.Args) > 1 && os.Args[1] == "local-tts-worker" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := localmodels.RunWorker(ctx, os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "dashbord local-tts-worker: %v\n", err)
			os.Exit(1)
		}
		return
	}

	flags := flag.NewFlagSet(config.EffectiveAppID(), flag.ExitOnError)
	parentPID := flags.Int("parent-pid", 0, "exit gracefully when this parent process goes away (set by the desktop shell)")
	masterKeyFD := flags.Int("master-key-fd", -1, "read the 32-byte master key from this inherited pipe instead of master.key (desktop shell, key ring mode)")
	eventsTokenFD := flags.Int("events-token-fd", -1, "read a loopback-only /api/events/stream token from this inherited pipe (desktop shell notifier)")
	_ = flags.Parse(os.Args[1:])

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	panelConsoleAddr := consoleAddr(cfg)
	dirLock := acquireDataDirLock(cfg, panelConsoleAddr)
	defer dirLock.Release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *parentPID > 0 {
		go watchParent(ctx, *parentPID, stop)
	}

	st := openDatabase(cfg, loadCipher(cfg, *masterKeyFD))
	defer st.Close()

	host, err := newHostServices(cfg, st, panelConsoleAddr, readEventsToken(*eventsTokenFD))
	if err != nil {
		log.Fatalf("init host services: %v", err)
	}
	mods, err := assembleModules(host)
	if err != nil {
		log.Fatalf("init feature modules: %v", err)
	}

	srv := host.buildServer(mods)
	defer srv.Close()
	app, err := srv.App()
	if errors.Is(err, wbstore.ErrModuleSchemaTooNew) {
		// A module's tables were migrated by a newer Dashbord: same exit as a too-new dashbord.db.
		log.Printf("init panel host: %v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init panel host: %v", err)
	}
	host.appRef.Store(app)
	host.registerSync(app)
	cleanupRuntime := mcp.WriteRuntimeInfo(cfg.DataDir, cfg.ListenAddr)
	defer cleanupRuntime()
	startConsoleProxy(ctx, srv, cfg.ListenAddr, host.proxydInteg, host.connectors)

	// The App starts enabled lifecycles, resident Starters and the activity hub, then serves the
	// panel until ctx is cancelled (graceful shutdown ends event streams first).
	if err := srv.Run(ctx); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
