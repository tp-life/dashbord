package contracts_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/modules/assets"
	"dashbord/modules/books"
	"dashbord/modules/collect"
	"dashbord/modules/devtools"
	"dashbord/modules/github"
	"dashbord/modules/notes"
	"dashbord/modules/push"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// Phase 2C: the bridges main used to inject (notes' embedded cards, uploads into 素材中心, the
// 收藏 / 书架 blob channels and page tools, push's reminder subscription, devtools' legacy GitHub
// restore) are installed by the modules themselves from host.Context and capabilities.
type bridgesEnv struct {
	app *workbench.App
	nm  *notes.Module
	sm  *schedule.Module
	wm  *warnings.Module
	bm  *books.Module
	cm  *collect.Module
	dm  *devtools.Module
	gm  *github.Module
}

func newBridgesEnv(t *testing.T) bridgesEnv {
	t.Helper()
	feats := []features.Feature{}
	for _, id := range []string{"notes", "rss", "schedule", "collect", "assets", "github"} {
		feats = append(feats, features.Feature{ID: id, Title: id, DefaultEnabled: true})
	}
	app, h := moduletest.NewHost(t, "notes", workbench.WithFeatures(feats...))
	wb, dir := h.Store(), t.TempDir()
	e := bridgesEnv{
		app: app, nm: notes.New(wb, dir), sm: schedule.New(wb, nil, nil), wm: warnings.New(wb),
		bm: books.New(wb, dir), cm: collect.New(wb, dir), dm: devtools.New(wb), gm: github.New(wb),
	}
	mods := []module.Module{e.nm, rss.New(wb), e.sm, e.wm, e.bm, e.cm, assets.New(wb, dir), marketEventSource{},
		e.dm, e.gm, push.New(wb, nil, "mailto:test@localhost")}
	if err := app.Register(mods...); err != nil {
		t.Fatalf("register: %v", err)
	}
	return e
}

func TestHostBridgesRegisterWithoutDanglingTopology(t *testing.T) {
	e := newBridgesEnv(t)
	if problems := e.app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
	if e.nm.Calendar == nil || e.nm.Market == nil || e.nm.Warnings == nil || e.nm.Collect == nil ||
		e.nm.AssetSourceBridge == nil || e.nm.HostLookup == nil || e.nm.HostDial == nil {
		t.Fatal("notes bridges not installed by Register")
	}
	if e.cm.Pages == nil || e.cm.Blobs == nil || e.cm.DeviceName == nil || e.bm.Blobs == nil || e.bm.Chats == nil || e.bm.ClientFor == nil {
		t.Fatal("collect / books bridges not installed by Register")
	}
}

// Notes renders schedule and warning cards through schedule.occurrences / next_occurrence and
// warnings.get_summary.
func TestNotesCardsThroughContracts(t *testing.T) {
	e := newBridgesEnv(t)
	start := time.Now().Add(time.Hour).Truncate(time.Minute)
	ev, err := e.sm.Store().CreateScheduleEvent(schedule.ScheduleEvent{Title: "周会", StartAt: start, EndAt: start.Add(time.Hour), RemindMinutes: schedule.NoReminder})
	if err != nil {
		t.Fatal(err)
	}
	items, err := e.nm.Calendar.Range(start.Add(-time.Hour), start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Title != "周会" || !items[0].Start.Equal(start) {
		t.Fatalf("calendar range = %+v", items)
	}
	if it, ok := e.nm.Calendar.Event(ev.ID); !ok || it.Title != "周会" {
		t.Fatalf("calendar event = %+v %v", it, ok)
	}
	if _, ok := e.nm.Calendar.Event("missing"); ok {
		t.Fatal("unknown event found")
	}

	w, err := e.wm.Store().CreateWarning(warnings.Warning{Text: "磁盘将满", Level: "warning"})
	if err != nil {
		t.Fatal(err)
	}
	if text, level, _, ok := e.nm.Warnings.GetSummaryForRender(w.ID); !ok || text != "磁盘将满" || level != "warning" {
		t.Fatalf("warning summary = %q %q %v", text, level, ok)
	}
	// deploy is not installed: host lookups fail instead of panicking.
	if _, err := e.nm.HostLookup("h1"); err == nil {
		t.Fatal("host lookup without deploy succeeded")
	}
}

// Without a configured sync bucket the blob channels report why instead of opening.
func TestBlobChannelsWithoutSync(t *testing.T) {
	e := newBridgesEnv(t)
	if _, err := e.cm.Blobs.OpenBlobStore(context.Background()); err == nil {
		t.Fatal("collect blob channel opened without sync")
	}
	if _, err := e.bm.Blobs.OpenBooksBlobStore(context.Background()); err == nil {
		t.Fatal("books blob channel opened without sync")
	}
	if e.bm.Blobs.BooksChannelHint() == "" {
		t.Fatal("books channel hint empty without sync")
	}
}

// A devtools snapshot from before GitHub became its own sync module hands its github_settings
// record to github (github.restore_legacy_settings.v1).
func TestDevtoolsLegacyGitHubRestore(t *testing.T) {
	e := newBridgesEnv(t)
	payload, _ := json.Marshal(github.GitHubWatchSettings{WatchedRepos: []string{"tp/x"}, WatchStarReleases: true})
	res, err := e.dm.SyncAdapter().RestoreSnapshot(context.Background(), []wbsyncer.ChangeRecord{
		{EntityType: "github_settings", EntityID: "github_settings", Payload: payload},
	}, wbsyncer.ApplyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Restored != 1 {
		t.Fatalf("restore result = %+v", res)
	}
	cfg, err := e.gm.Store.GetGitHubWatchSettings()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.WatchedRepos) != 1 || cfg.WatchedRepos[0] != "tp/x" || !cfg.WatchStarReleases {
		t.Fatalf("github settings = %+v", cfg)
	}
}

// marketEventSource 仅在宿主拓扑测试中代替受托管的外部进程，不提供内置报价或启动网络请求。
type marketEventSource struct{}

// ID 无参数，返回宿主事件适配器的稳定标识，无错误。
func (marketEventSource) ID() string { return "market-v2" }

// Mount 接收宿主路由，不挂载旧接口，无返回值或错误。
func (marketEventSource) Mount(chi.Router) {}

// Close 无参数，无常驻资源，返回空错误。
func (marketEventSource) Close() error { return nil }

// Manifest 无参数，返回测试用的提醒事件声明，不产生外部错误。
func (marketEventSource) Manifest() module.Manifest {
	return module.Manifest{ManifestVersion: 2, ID: "market-v2", Kind: module.KindConnector, Title: "外部行情", Enabled: true, Emits: []module.EventSpec{{Type: "market.alert", Title: "行情提醒"}}}
}
