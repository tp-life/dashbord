package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/datadir"

	"dashbord/internal/apphost"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/features"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/store"
	"dashbord/modules/deploy"
)

// Process bootstrap for main: data directory lock, secrets handed over by the desktop shell, the
// database, host capabilities and the proxyd console sibling port.

// acquireDataDirLock enforces one writer per data directory (docs/plans/desktop-app.md §4.0).
// Taken before the master key and database are touched; released when the process exits.
func acquireDataDirLock(cfg *config.Config, panelConsoleAddr string) *datadir.Lock {
	holder := datadir.Holder{PID: os.Getpid(), Addr: cfg.ListenAddr, ConsoleAddr: panelConsoleAddr, Version: version}
	lock, cur, err := datadir.Acquire(cfg.DataDir, config.EffectiveLockFile(), holder)
	if errors.Is(err, datadir.ErrLocked) {
		if cur != nil {
			log.Printf("%s（数据目录 %s，pid %d，地址 http://%s）", err, cfg.DataDir, cur.PID, cur.Addr)
		} else {
			log.Printf("%s（数据目录 %s）", err, cfg.DataDir)
		}
		os.Exit(datadir.ExitLocked)
	}
	if err != nil {
		log.Fatalf("lock data directory: %v", err)
	}
	return lock
}

// loadCipher returns the master key cipher: from the desktop shell's inherited pipe (key ring mode)
// or master.key. Exits on failure.
func loadCipher(cfg *config.Config, fd int) *crypto.Cipher {
	if fd >= 0 {
		key, err := readSecretFD(fd, 32)
		var cipher *crypto.Cipher
		if err == nil {
			cipher, err = crypto.FromKey(key)
			clear(key)
		}
		if err != nil {
			log.Fatalf("init master key from fd %d: %v", fd, err)
		}
		return cipher
	}
	cipher, err := crypto.LoadOrCreate(cfg.KeyPath)
	if err != nil {
		if errors.Is(err, crypto.ErrKeyInKeychain) {
			log.Fatalf("init master key: 主密钥保存在系统钥匙串中：请通过 Dashbord 桌面端启动，或先在桌面端「设置 › 桌面端」导出回 master.key 文件")
		}
		log.Fatalf("init master key: %v", err)
	}
	return cipher
}

// readEventsToken reads the desktop notifier's loopback /api/events/stream token ("" without fd).
func readEventsToken(fd int) string {
	if fd < 0 {
		return ""
	}
	tok, err := readSecretFD(fd, 256)
	if err != nil {
		log.Fatalf("read events token from fd %d: %v", fd, err)
	}
	defer clear(tok)
	return strings.TrimSpace(string(tok))
}

// openDatabase opens dashbord.db (exit code datadir.ExitSchemaTooNew for a newer schema).
func openDatabase(cfg *config.Config, cipher *crypto.Cipher) *store.Store {
	st, err := store.Open(cfg.DBPath, cipher)
	if errors.Is(err, store.ErrSchemaTooNew) {
		log.Printf("open database: %v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		log.Printf("[store] 初始化模块 schema 版本基线失败: %v", err)
	}
	return st
}

// deployRemoteSync gives deploy the sync settings a remote Dashbord server it installs should use.
func deployRemoteSync(st *store.Store) func(deviceName string) (*deploy.RemoteSyncConfig, error) {
	return func(deviceName string) (*deploy.RemoteSyncConfig, error) {
		cur, err := st.GetSyncSettings()
		if err != nil {
			return nil, err
		}
		sc, err := store.ServerSyncSettings(cur, deviceName)
		if err != nil {
			return nil, err
		}
		return &deploy.RemoteSyncConfig{Bucket: sc.Bucket, Provider: sc.Provider, DeviceName: sc.DeviceName, Settings: sc}, nil
	}
}

// deviceInfo is this device's sync ID and name (host.Context.DeviceInfo).
func deviceInfo(st *store.Store) func() (string, string) {
	return func() (string, string) {
		cfg, _ := st.GetSyncSettings()
		return cfg.DeviceID, cfg.DeviceName
	}
}

// startConsoleProxy serves the single-sign-on proxy for the full proxyd console on its sibling
// port (see proxyd.ConsoleProxy) until ctx ends.
func startConsoleProxy(ctx context.Context, srv *apphost.Server, listenAddr string, integ *proxyd.Integration, conns *connector.Manager) {
	addr := integ.ConsoleAddr
	if addr == "" {
		return
	}
	_, panelPort, _ := net.SplitHostPort(listenAddr)
	console := &http.Server{
		Addr: addr,
		Handler: srv.GuardSibling(func(r *http.Request) string {
			h := r.Host
			if hh, _, err := net.SplitHostPort(r.Host); err == nil {
				h = hh
			}
			return "http://" + net.JoinHostPort(h, panelPort) + "/"
		}, &proxyd.ConsoleProxy{Integration: integ, Enabled: func() bool { return conns.Enabled(proxyd.ID) }}),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		if err := console.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("proxyd 控制台单点登录代理未启动 (%s): %v", addr, err)
		}
	}()
	go func() {
		<-ctx.Done()
		_ = console.Close()
	}()
}

// readSecretFD reads a secret the desktop shell wrote into an inherited pipe and closed, so it never
// appears in argv or the environment (/proc/<pid>/cmdline, /proc/<pid>/environ). At most max bytes.
func readSecretFD(fd, max int) ([]byte, error) {
	f := os.NewFile(uintptr(fd), "secret-fd")
	if f == nil {
		return nil, fmt.Errorf("invalid fd %d", fd)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		clear(data)
		return nil, fmt.Errorf("secret longer than %d bytes", max)
	}
	return data, nil
}

// watchParent stops the server once the process that launched it (the desktop shell, passed as
// --parent-pid) is gone, so a crashed shell never leaves an orphaned backend behind that the next
// launch would mistake for an independent service. An orphan is re-parented, so its parent pid
// changes; comparing pids is immune to pid reuse.
func watchParent(ctx context.Context, pid int, stop context.CancelFunc) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if os.Getppid() != pid {
			log.Printf("父进程 %d 已退出，正在关闭 %s", pid, config.EffectiveAppName())
			stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// consoleAddr returns the proxyd console proxy listen address: DASHBORD_PROXYD_CONSOLE_ADDR, "off"
// to disable, or by default the panel's listen host with port 9528 (off in the server profile: a
// second plain-HTTP port would bypass the HTTPS reverse proxy in front of the panel).
func consoleAddr(cfg *config.Config) string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_PROXYD_CONSOLE_ADDR")); v != "" {
		if strings.EqualFold(v, "off") {
			return ""
		}
		return v
	}
	if cfg.IsServer() {
		return ""
	}
	host, _, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(config.DefaultConsolePort)
	if port == "" {
		port = "9528"
	}
	return net.JoinHostPort(host, port)
}

// trustedProxies returns DASHBORD_TRUSTED_PROXIES, defaulting to loopback in the server profile
// (Caddy on the same host).
func trustedProxies(cfg *config.Config) string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_TRUSTED_PROXIES")); v != "" {
		return v
	}
	if cfg.IsServer() {
		return "127.0.0.1,::1"
	}
	return ""
}

// newCapabilities declares the host-bound capabilities (see features/capabilities.go). Exec-group
// capabilities are restricted in the server profile unless DASHBORD_ALLOW_EXEC=1.
func newCapabilities(cfg *config.Config) *features.Capabilities {
	caps := features.NewCapabilities(cfg.IsServer(), cfg.AllowExec)
	caps.Register(features.CapLocalServices, "本机服务", true, nil)
	caps.Register(features.CapProjectScripts, "项目脚本与本地仓库写入", true, nil)
	caps.Register(features.CapLocalBuild, "本地构建", true, nil)
	caps.Register(features.CapFileBrowser, "本机文件浏览", true, nil)
	caps.Register(features.CapCodeRunner, "代码运行", true, nil)
	caps.Register(features.CapLocalTerminal, "本机终端", true, nil)
	caps.Register(features.CapLocalInstall, "在本机安装外部工具", true, nil)
	caps.Register(features.CapPrivateNet, "访问本机与内网地址", true, nil)
	caps.Register(features.CapAutostart, "开机自启", true, nil)
	caps.Register(features.CapToolBinaries, "辅助程序路径与更新", true, nil)
	caps.Register(features.CapLocalFrpc, "本机 frpc", false, func() (features.CapStatus, string) {
		if cfg.IsServer() {
			return features.CapUnavailable, "服务器上的 frpc 只会暴露服务器自身的服务；本机 frpc 请在桌面端管理"
		}
		return features.CapAvailable, ""
	})
	return caps
}
