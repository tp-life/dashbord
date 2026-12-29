package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	wbbroker "github.com/tp-life/workbench/broker"
	wbconnectors "github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/module"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/internal/apphost"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	assetsmod "dashbord/modules/assets"
	booksmod "dashbord/modules/books"
	"dashbord/modules/codelab"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/devtools"
	frpmod "dashbord/modules/frp"
	githubmod "dashbord/modules/github"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hot"
	"dashbord/modules/localsvc"
	"dashbord/modules/notes"
	"dashbord/modules/portfolio"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/remoteaccess"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

type catalogEntry struct {
	Title          string         `json:"title"`
	Order          int            `json:"order"`
	Priority       int            `json:"priority"`
	DefaultEnabled bool           `json:"default_enabled"`
	PerMachine     bool           `json:"per_machine"`
	BlobChannel    bool           `json:"blob_channel"`
	Refresh        []refreshEntry `json:"refresh"`
}

type refreshEntry struct {
	Type    string `json:"type"`
	Summary string `json:"summary"`
	Payload any    `json:"payload,omitempty"`
}

// TestSyncCatalogMatchesPreRegistrySnapshot wires the sync engine the way main does (business
// modules through App.SyncModules and their declared syncer.MetaProvider, host-owned modules
// through registerHostSync) and requires the settings catalog and the live-refresh events published
// after a remote merge to equal the snapshot frozen before the service-registry refactor
// (testdata/sync_catalog.golden.json, Phase 2C).
func TestSyncCatalogMatchesPreRegistrySnapshot(t *testing.T) {
	st := openStore(t)
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bus := events.New()
	featReg := features.New(st, bus)
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	runner := cmdkit.NewExecRunner(nil)
	builtins := []module.Module{
		warnings.NewWithStore(st.WarningsStore()), projects.NewWithStore(st.ProjectsStore()),
		deploy.NewServer(st.DeployRecords(), nil), localMod, schedule.New(wb, nil, nil),
		notes.NewWithStore(st.NotesStore(), filepath.Join(dir, "notes-assets")), rss.NewWithStore(st.RSSStore()),
		hot.NewWithStore(st.HotStore()),
		practice.NewWithStore(st.PracticeStore(), dir), codelab.NewWithStore(st.CodelabStore(), dir),
		devtools.NewWithStore(st.DevtoolsStore()), githubmod.NewWithStore(st.GitHubStore()),
		collectmod.NewWithStore(st.CollectStore(), dir), assetsmod.NewWithStore(st.AssetsStore(), dir),
		booksmod.NewWithStore(st.BooksStore(), dir),
		frpmod.NewWithStore(st.FrpStore(), runner, nil, dir),
		remoteaccess.New(wb, dir, runner), portfolio.New(wb),
	}
	capBroker := wbbroker.New(featReg.Enabled, func() bool { return true })
	srv := apphost.New(st, append([]module.Module{featReg, capBroker}, builtins...)...)
	srv.Features, srv.Bus, srv.DataDir = featReg, bus, dir
	t.Cleanup(srv.Close)
	app, err := srv.App()
	if err != nil {
		t.Fatal(err)
	}

	eng := syncer.New(st, dir)
	eng.Events = bus
	for _, sm := range app.SyncModules() {
		eng.RegisterModule(sm.Adapter, sm.Meta, sm.Refresh)
	}
	registerHostSync(eng, st, wb, proxyd.New(), tailscale.New(st, runner), wbconnectors.New(connectorStore(st), bus), app.PrefSpecs())
	// Modules contribute their "preferences" items; with the host's they keep the former order.
	var prefIDs []string
	for _, sp := range syncadapters.NewPreferencesAdapter(st, app.PrefSpecs()...).Specs() {
		id := sp.ID
		if id == "" {
			id = sp.EntityType
		}
		prefIDs = append(prefIDs, id)
	}
	if got, want := strings.Join(prefIDs, ","), "ssh_key,git_account,cloudflare,ai,github,notes_image_store,workbench_layout,sidebar_order,weekly_review,mcp_prefs,briefing_prefs,neutts_voice,schedule_settings,planner_settings,ai_user_profile,remote_access_prefs"; got != want {
		t.Fatalf("preferences items:\n got %s\nwant %s", got, want)
	}

	var mu sync.Mutex
	var published []refreshEntry
	bus.Tap(func(ev events.Event) {
		mu.Lock()
		defer mu.Unlock()
		published = append(published, refreshEntry{Type: ev.Type, Summary: ev.Summary, Payload: ev.Payload})
	})
	got := map[string]catalogEntry{}
	for _, m := range eng.Modules() {
		mu.Lock()
		published = nil
		mu.Unlock()
		eng.Notify(wbsyncer.Notice{Kind: wbsyncer.NoticeModuleChanged, Module: m.ID, Severity: "info"})
		mu.Lock()
		refresh := append([]refreshEntry(nil), published...)
		mu.Unlock()
		got[m.ID] = catalogEntry{Title: m.Title, Order: m.Order, Priority: m.Priority, DefaultEnabled: m.DefaultEnabled,
			PerMachine: m.PerMachine, BlobChannel: m.BlobChannel, Refresh: refresh}
	}
	if len(got) != len(store.AllSyncModules) {
		t.Fatalf("catalog has %d modules, want %d (store.AllSyncModules)", len(got), len(store.AllSyncModules))
	}

	raw, err := os.ReadFile(filepath.Join("testdata", "sync_catalog.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]catalogEntry
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	// Compare through JSON so payload structs and decoded maps line up.
	norm := func(v any) any {
		b, _ := json.Marshal(v)
		var out any
		_ = json.Unmarshal(b, &out)
		return out
	}
	for id, w := range want {
		g, ok := got[id]
		if !ok {
			t.Errorf("module %s missing from the catalog", id)
			continue
		}
		if !reflect.DeepEqual(norm(g), norm(w)) {
			gb, _ := json.Marshal(g)
			wb, _ := json.Marshal(w)
			t.Errorf("module %s:\n got  %s\n want %s", id, gb, wb)
		}
	}
	for id := range got {
		if _, ok := want[id]; !ok {
			t.Errorf("unexpected catalog module %s", id)
		}
	}
}
