package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	wbactivity "github.com/tp-life/workbench/activity"
	wbbroker "github.com/tp-life/workbench/broker"
	wbconnectors "github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/apphost"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/syncer"
	"dashbord/internal/weekly"
	booksmod "dashbord/modules/books"
	"dashbord/modules/deploy"
	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/localsvc"
)

type spyStarter struct {
	id     string
	starts atomic.Int32
	onRun  func(id string)
}

func (s *spyStarter) ID() string       { return s.id }
func (s *spyStarter) Mount(chi.Router) {}
func (s *spyStarter) Close() error     { return nil }
func (s *spyStarter) Start() {
	s.starts.Add(1)
	if s.onRun != nil {
		s.onRun(s.id)
	}
}

type spyLifecycle struct {
	spyStarter
	stops atomic.Int32
}

func (s *spyLifecycle) Stop() { s.stops.Add(1) }

type spyFollower struct {
	spyLifecycle
	follow string
}

func (s *spyFollower) LifecycleFeatureID() string { return s.follow }

type spyBinder struct {
	spyLifecycle
	parent string
}

func (s *spyBinder) FeatureID() string { return s.parent }

// TestKernelLifecycleStartsEachModuleOnceAndFollowsFeatures verifies B5.2:
// with WithHostLifecycle removed, App.Run starts resident Starters in registration order and
// enabled Lifecycles exactly once, binds FeatureBinder / FeatureFollower to their parent feature,
// and keeps FeatureFollower (deploy) APIs and capabilities ungated when "projects" is off.
func TestKernelLifecycleStartsEachModuleOnceAndFollowsFeatures(t *testing.T) {
	st := openStore(t)
	dir := t.TempDir()
	bus := events.New()
	featReg := features.New(st, bus)
	var appRef atomic.Pointer[workbench.App]
	capBroker := wbbroker.New(func(id string) bool {
		if a := appRef.Load(); a != nil {
			return a.ModuleEnabled(id)
		}
		return featReg.Enabled(id)
	}, func() bool { return true })

	var orderMu sync.Mutex
	var startOrder []string
	record := func(id string) {
		orderMu.Lock()
		startOrder = append(startOrder, id)
		orderMu.Unlock()
	}

	resLocal := &spyStarter{id: "res-local", onRun: record}
	resConns := &spyStarter{id: "res-conns", onRun: record}
	rssLC := &spyLifecycle{spyStarter: spyStarter{id: "rss", onRun: record}}
	booksLC := &spyBinder{spyLifecycle: spyLifecycle{spyStarter: spyStarter{id: "books-spy", onRun: record}}, parent: "rss"}
	hotLC := &spyLifecycle{spyStarter: spyStarter{id: "hot", onRun: record}}
	followProjects := &spyFollower{spyLifecycle: spyLifecycle{spyStarter: spyStarter{id: "deploy-spy", onRun: record}}, follow: "projects"}

	deployRecs := st.DeployRecords()
	deployMod := deploy.NewServer(deployRecs, &deployer.Engine{Store: deployRecs})
	var inspectRead atomic.Int32
	deployMod.AutoInspectMinutes = func() int {
		inspectRead.Add(1)
		return 0
	}
	booksReal := booksmod.NewWithStore(st.BooksStore(), dir)
	hub := wbactivity.New(st, bus)

	srv := apphost.New(st, featReg, capBroker, hub, resLocal, rssLC, booksLC, booksReal, hotLC, deployMod, followProjects, resConns)
	srv.Features, srv.Bus, srv.DataDir = featReg, bus, dir
	srv.ListenAddr = "127.0.0.1:0"
	ready := make(chan struct{})
	srv.StartupLog = func(string) { close(ready) }
	t.Cleanup(srv.Close)

	app, err := srv.App()
	if err != nil {
		t.Fatalf("App: %v", err)
	}
	appRef.Store(app)
	h := srv.Router()

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	select {
	case <-ready:
	case err := <-runErr:
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not reach StartupLog")
	}

	// Each resident Starter and enabled Lifecycle started exactly once, in order; disabled hot did not.
	orderMu.Lock()
	gotOrder := strings.Join(startOrder, ",")
	orderMu.Unlock()
	if gotOrder != "res-local,rss,books-spy,deploy-spy,res-conns" {
		t.Fatalf("start order = %q, want res-local,rss,books-spy,deploy-spy,res-conns", gotOrder)
	}
	if resLocal.starts.Load() != 1 || resConns.starts.Load() != 1 || rssLC.starts.Load() != 1 || booksLC.starts.Load() != 1 || followProjects.starts.Load() != 1 {
		t.Fatalf("expected exactly 1 start each: local=%d conns=%d rss=%d books=%d deploy=%d",
			resLocal.starts.Load(), resConns.starts.Load(), rssLC.starts.Load(), booksLC.starts.Load(), followProjects.starts.Load())
	}
	if inspectRead.Load() != 1 {
		t.Fatalf("deploy.Start called %d times, want 1", inspectRead.Load())
	}
	if hotLC.starts.Load() != 0 {
		t.Fatalf("disabled hot started %d times, want 0", hotLC.starts.Load())
	}

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Turning "projects" OFF stops deploy (FeatureFollower) without gating /api/hosts or deploy capabilities.
	if err := featReg.Set("projects", false); err != nil {
		t.Fatal(err)
	}
	if followProjects.stops.Load() != 1 {
		t.Fatalf("deploy-spy stops = %d, want 1", followProjects.stops.Load())
	}
	if rec := doGet("/api/hosts"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hosts with projects off = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !deploycontract.HostLookupV1.Available(capBroker) {
		t.Fatal("deploy.host_lookup.v1 became unavailable when projects was disabled")
	}

	// Turning "projects" back ON restarts deploy once.
	if err := featReg.Set("projects", true); err != nil {
		t.Fatal(err)
	}
	if followProjects.starts.Load() != 2 || inspectRead.Load() != 2 {
		t.Fatalf("deploy restart counts: spy=%d real=%d, want 2/2", followProjects.starts.Load(), inspectRead.Load())
	}

	// Turning "rss" OFF stops rss + books (FeatureBinder) and gates /api/books with 409 module=rss.
	if err := featReg.Set("rss", false); err != nil {
		t.Fatal(err)
	}
	if rssLC.stops.Load() != 1 || booksLC.stops.Load() != 1 {
		t.Fatalf("rss/books stops = %d/%d, want 1/1", rssLC.stops.Load(), booksLC.stops.Load())
	}
	if rec := doGet("/api/books"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"module":"rss"`) {
		t.Fatalf("GET /api/books with rss off = %d %s, want 409 module=rss", rec.Code, rec.Body.String())
	}
	if err := featReg.Set("rss", true); err != nil {
		t.Fatal(err)
	}
	if rssLC.starts.Load() != 2 || booksLC.starts.Load() != 2 {
		t.Fatalf("rss/books restarts = %d/%d, want 2/2", rssLC.starts.Load(), booksLC.starts.Load())
	}
	if rec := doGet("/api/books"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/books with rss back on = %d, want 200", rec.Code)
	}

	// Toggling disabled-by-default "hot" ON then OFF starts and stops it once.
	if err := featReg.Set("hot", true); err != nil {
		t.Fatal(err)
	}
	if hotLC.starts.Load() != 1 {
		t.Fatalf("hot starts = %d, want 1", hotLC.starts.Load())
	}
	if err := featReg.Set("hot", false); err != nil {
		t.Fatal(err)
	}
	if hotLC.stops.Load() != 1 {
		t.Fatalf("hot stops = %d, want 1", hotLC.stops.Load())
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit on cancel")
	}
}

func TestDeploySkippedWhenProjectsDisabledAtStartup(t *testing.T) {
	st := openStore(t)
	bus := events.New()
	featReg := features.New(st, bus)
	if err := featReg.Set("projects", false); err != nil {
		t.Fatal(err)
	}
	deployRecs := st.DeployRecords()
	deployMod := deploy.NewServer(deployRecs, &deployer.Engine{Store: deployRecs})
	var starts atomic.Int32
	deployMod.AutoInspectMinutes = func() int {
		starts.Add(1)
		return 0
	}
	srv := apphost.New(st, featReg, deployMod)
	srv.Features, srv.Bus, srv.DataDir = featReg, bus, t.TempDir()
	srv.ListenAddr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	srv.StartupLog = func(string) { cancel() }
	t.Cleanup(srv.Close)

	if err := srv.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if starts.Load() != 0 {
		t.Fatalf("deploy started %d times when projects was disabled at startup, want 0", starts.Load())
	}
}

// TestResidentStartersAreIdempotent verifies every host/kernel resident Starter tolerates repeated
// Start() calls and closes cleanly without goroutine leaks or races.
func TestResidentStartersAreIdempotent(t *testing.T) {
	st := openStore(t)
	dir := t.TempDir()
	bus := events.New()

	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	conns := connector.NewManager(st, bus)
	weeklyMod := weekly.New(st)
	syncMod := syncer.New(st, dir)
	pluginsMod := plugins.New(st.Plugins(), filepath.Join(dir, "plugins"))
	extConns := wbconnectors.New(connectorStore(st), bus)
	extConns.DataDir = dir
	hub := wbactivity.New(st, bus)

	mods := []interface {
		module.Starter
		Close() error
	}{localMod, conns, weeklyMod, syncMod, pluginsMod, extConns, hub}

	for _, m := range mods {
		m.Start()
		m.Start()
	}
	for _, m := range mods {
		if err := m.Close(); err != nil {
			t.Fatalf("Close %T: %v", m, err)
		}
	}
}

// TestFullHostAssemblyDesktopAndServerSmoke exercises the exact production assembly path
// (newHostServices -> assembleModules -> buildServer -> App -> registerSync -> Run) in both
// desktop and server profiles, checking topology, /api/health module versions, feature toggles
// (deploy ungated / books gated), and server-profile auth/capability restrictions.
// TestFullHostAssemblyDesktopAndServerSmoke 通过完整宿主检验桌面和服务器行为。参数 t 为测试上下文，无返回值，组装或路由异常时报错。
func TestFullHostAssemblyDesktopAndServerSmoke(t *testing.T) {
	for _, profile := range []string{config.ProfileDesktop, config.ProfileServer} {
		t.Run(profile, func(t *testing.T) {
			st := openStore(t)
			if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
				t.Fatal(err)
			}
			// 模拟旧设备曾关闭账本。写入临时库时宿主尚未启动，没有并发写入，无需额外锁。
			if profile == config.ProfileDesktop {
				if err := st.SaveLocalFeatures(map[string]bool{"portfolio": false}); err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			cfg := &config.Config{
				ListenAddr:   "127.0.0.1:0",
				DataDir:      dir,
				DBPath:       filepath.Join(dir, "dashbord.db"),
				KeyPath:      filepath.Join(dir, "master.key"),
				ArtifactsDir: filepath.Join(dir, "artifacts"),
				Profile:      profile,
			}
			host, err := newHostServices(cfg, st, "", "")
			if err != nil {
				t.Fatalf("newHostServices: %v", err)
			}
			mods, err := assembleModules(host)
			if err != nil {
				t.Fatalf("assembleModules: %v", err)
			}
			srv := host.buildServer(mods)
			ready := make(chan string, 1)
			srv.StartupLog = func(tok string) { ready <- tok }
			t.Cleanup(srv.Close)

			app, err := srv.App()
			if err != nil {
				t.Fatalf("App: %v", err)
			}
			if probs := app.ValidateTopology(); len(probs) != 0 {
				t.Fatalf("topology problems: %v", probs)
			}
			host.appRef.Store(app)
			host.registerSync(app)

			ctx, cancel := context.WithCancel(context.Background())
			runErr := make(chan error, 1)
			go func() { runErr <- srv.Run(ctx) }()

			var setupTok string
			select {
			case setupTok = <-ready:
			case err := <-runErr:
				t.Fatalf("Run exited early: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not reach StartupLog")
			}

			h := srv.Router()
			doGet := func(path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				return rec
			}

			// /api/health is always unauthenticated and includes module_schema_versions.
			hrec := doGet("/api/health")
			if hrec.Code != http.StatusOK || !strings.Contains(hrec.Body.String(), `"module_schema_versions"`) {
				t.Fatalf("GET /api/health = %d %s", hrec.Code, hrec.Body.String())
			}

			if profile == config.ProfileServer {
				if setupTok == "" {
					t.Fatal("server profile should emit a one-time setup token when no password is set")
				}
				if rec := doGet("/api/modules"); rec.Code != http.StatusUnauthorized {
					t.Fatalf("server profile unauthenticated /api/modules = %d, want 401", rec.Code)
				}
				if host.caps.Available(features.CapLocalServices) {
					t.Fatal("server profile without AllowExec must restrict CapLocalServices")
				}
			} else {
				if setupTok != "" {
					t.Fatalf("desktop loopback should not require setup token, got %q", setupTok)
				}
				if rec := doGet("/api/modules"); rec.Code != http.StatusOK {
					t.Fatalf("desktop /api/modules = %d, want 200", rec.Code)
				}
				// 无连接器时只允许系统协议代理存在。误注册为连接器会让壳层生成常驻图标。
				if _, ok := app.Manifest("market"); ok {
					t.Fatal("仍然装配了内置行情")
				}
				if m, ok := app.Manifest("market-v2"); !ok || m.Kind != module.KindSystem {
					t.Fatal("外部行情代理不得注册为页面")
				}
				if rec := doGet("/api/features"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"id":"market`) || strings.Contains(rec.Body.String(), `"id":"portfolio"`) {
					t.Fatalf("功能启用列表异常 %d %s", rec.Code, rec.Body.String())
				}
				if rec := doGet("/api/portfolio"); rec.Code != http.StatusForbidden {
					t.Fatalf("移除开关后，旧设备停用的账本仍应拒绝访问，实际返回 %d", rec.Code)
				}
				if rec := doGet("/api/market/watchlist"); rec.Code != http.StatusNotFound {
					t.Fatalf("旧行情接口仍可访问 %d", rec.Code)
				}
				// 新装工作台默认关闭收藏，仅在临时宿主启用并验证真实路由。
				if err := host.featReg.Set("collect", true); err != nil {
					t.Fatal(err)
				}
				// 切换其他模块会重写整份开关快照，重启后仍须保留账本的停用状态。
				flags, err := st.GetLocalFeatures()
				if enabled, exists := flags["portfolio"]; err != nil || !exists || enabled {
					t.Fatalf("保存其他开关后丢失账本停用状态 %v，错误 %v", flags, err)
				}
				verifyCaptureReplay(t, h)
				if err := host.featReg.Set("projects", false); err != nil {
					t.Fatal(err)
				}
				if rec := doGet("/api/hosts"); rec.Code != http.StatusOK {
					t.Fatalf("desktop /api/hosts with projects off = %d, want 200", rec.Code)
				}
				// 宿主真实路由必须同时遵守两个开关，关闭部署不妨碍临时终端和桌面使用。
				for _, step := range []struct {
					feature string
					enabled bool
					want    int
				}{
					{"remote_access", true, 200}, {"remote_access", false, 409}, {"network", false, 409},
					{"remote_access", true, 409}, {"network", true, 200},
				} {
					if err := host.featReg.Set(step.feature, step.enabled); err != nil {
						t.Fatal(err)
					}
					if rec := doGet("/api/remote-access/sessions"); rec.Code != step.want {
						t.Fatalf("功能 %s=%v 时远程访问返回 %d，希望 %d", step.feature, step.enabled, rec.Code, step.want)
					}
					if step.feature == "remote_access" && !step.enabled && !host.featReg.Enabled("network") {
						t.Fatal("独立关闭不应停用组网")
					}
				}
				if err := host.featReg.Set("projects", true); err != nil {
					t.Fatal(err)
				}
				if err := host.featReg.Set("rss", false); err != nil {
					t.Fatal(err)
				}
				if rec := doGet("/api/books"); rec.Code != http.StatusConflict {
					t.Fatalf("desktop /api/books with rss off = %d, want 409", rec.Code)
				}
				if err := host.featReg.Set("rss", true); err != nil {
					t.Fatal(err)
				}
			}

			cancel()
			select {
			case err := <-runErr:
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not exit on cancel")
			}
		})
	}
}
