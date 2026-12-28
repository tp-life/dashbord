package main

import (
	"os"
	"path/filepath"

	"github.com/tp-life/workbench/module"

	"dashbord/extension"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	assetsmod "dashbord/modules/assets"
	booksmod "dashbord/modules/books"
	"dashbord/modules/codelab"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/devtools"
	frpmod "dashbord/modules/frp"
	githubmod "dashbord/modules/github"
	"dashbord/modules/hot"
	"dashbord/modules/localsvc"
	"dashbord/modules/market"
	"dashbord/modules/notes"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/push"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// moduleBundle is the flagship's declarative list of feature modules built over hostServices.
type moduleBundle struct {
	builtins     []module.Module
	homeBuiltins []module.Module
	warnings     module.Module
	books        module.Module
	push         module.Module
}

// assembleModules constructs the flagship's feature modules over h's host-owned stores and wires
// the remaining host-only hooks (runtime probes, deploy tailnet/sync bridges, extension zip).
// Cross-module interactions happen in host.Registrar.Register via capabilities, events and slots.
func assembleModules(h *hostServices) (*moduleBundle, error) {
	st, cfg := h.st, h.cfg

	deployRecs := st.DeployRecords()
	depEngine := &deployer.Engine{
		Store:        deployRecs,
		ArtifactsDir: cfg.ArtifactsDir,
		BuildGuard:   func() error { return h.caps.Check(features.CapLocalBuild) },
		LocalGuard:   func() error { return h.caps.Check(features.CapLocalServices) },
	}
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		return nil, err
	}
	localMod.Deployments = deployRecs
	localMod.Events = h.bus
	h.connectors.SetRuntimeProbe(integrations.RuntimeProbe(localMod))
	h.connectors.SetServiceController(integrations.ServiceController(localMod))
	h.extConns.Probe = integrations.RuntimeProbe(localMod)
	h.extConns.Control = integrations.ServiceController(localMod)

	deployMod := deploy.NewServer(deployRecs, depEngine)
	deployMod.TailnetKey = h.tailscaleInteg.CreatePreauthKey
	deployMod.AutoInspectMinutes = func() int {
		if ps, err := st.GetPanelSettings(false); err == nil {
			return ps.AutoInspectMinutes
		}
		return 0
	}
	deployMod.RemoteSync = deployRemoteSync(st)

	warningsMod := warnings.NewWithStore(st.WarningsStore())
	scheduleMod := schedule.New(h.wbStore, nil, nil)
	pushMod := push.New(h.wbStore, nil, push.Subject(os.Getenv("DASHBORD_ALLOWED_HOSTS")))
	notesMod := notes.NewWithStore(st.NotesStore(), filepath.Join(cfg.DataDir, "notes-assets"))
	h.pluginHost.Notes = notesMod

	rssMod := rss.NewWithStore(st.RSSStore())
	hotMod := hot.NewWithStore(st.HotStore())
	collectMod := collectmod.NewWithStore(st.CollectStore(), cfg.DataDir)
	collectMod.WriteExtensionZip = extension.WriteZip
	// 书架 (local books) lives in 阅读: its lifecycle and routes follow rss (module.FeatureBinder).
	booksMod := booksmod.NewWithStore(st.BooksStore(), cfg.DataDir)
	assetsMod := assetsmod.NewWithStore(st.AssetsStore(), cfg.DataDir)
	practiceMod := practice.NewWithStore(st.PracticeStore(), cfg.DataDir)
	codelabMod := codelab.NewWithStore(st.CodelabStore(), cfg.DataDir)
	devtoolsMod := devtools.NewWithStore(st.DevtoolsStore())
	githubMod := githubmod.NewWithStore(st.GitHubStore())
	// frp runs and lists its local frpc unit through 本机服务's capabilities (local.*).
	frpMod := frpmod.NewWithStore(st.FrpStore(), h.localRunner, nil, deployRecs, cfg.DataDir)
	marketMod := market.NewWithStore(st.MarketStore(), nil)
	projectsMod := projects.NewWithStore(st.ProjectsStore())
	h.bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypePreferencesChanged {
			if ps, err := st.GetPanelSettings(false); err == nil {
				projectsMod.SetRepoRefreshMinutes(ps.RepoRefreshMinutes)
			}
		}
	})

	return &moduleBundle{
		builtins: []module.Module{
			warningsMod, projectsMod, deployMod, localMod, scheduleMod, notesMod, rssMod, marketMod,
			hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod, booksMod, frpMod,
		},
		homeBuiltins: []module.Module{
			projectsMod, deployMod, localMod, frpMod, scheduleMod, notesMod, rssMod, marketMod,
			hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod,
		},
		warnings: warningsMod,
		books:    booksMod,
		push:     pushMod,
	}, nil
}
