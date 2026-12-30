package main

import (
	"context"
	"errors"
	"net/http"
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
	"dashbord/modules/notes"
	"dashbord/modules/portfolio"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/push"
	"dashbord/modules/remoteaccess"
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
	remoteAccess *remoteaccess.Module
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
	// 功能目录不再提供账本开关，内核会将未登记项视为启用。启动时只读一次旧的本机选择，
	// 保留原先的默认值和显式停用状态。读取失败时禁止访问和同步，不影响其他模块启动。
	portfolioMod := portfolio.New(h.wbStore)
	localFeatures, featureErr := st.GetLocalFeatures()
	portfolioEnabled, configured := localFeatures[portfolioMod.ID()]
	// 无参数，返回本机是否允许使用账本（bool）。只读启动快照，无并发写入或运行时错误。
	portfolioMod.Enabled = func() bool { return featureErr == nil && (!configured || portfolioEnabled) }
	practiceMod := practice.NewWithStore(st.PracticeStore(), cfg.DataDir)
	// 旗舰单库对应一位面板所有者。接收已鉴权请求，返回库内稳定身份，无错误；不同库独立生成密钥。
	practiceMod.DraftOwner = func(*http.Request) string { return "panel-owner" }
	// 无参数，返回学习和推送能否在本机运行，无错误。动态检查开关，停用后不继续发通知。
	practiceMod.AdviceAvailable = func() bool { return h.featReg.Enabled(practiceMod.ID()) && h.featReg.Enabled(pushMod.ID()) }
	// 接收调用上下文和学习通知协议，仅转接公开通知能力。推送模块独立执行来源、通道及全局免打扰检查，返回投递错误。
	practiceMod.NotifyAdviceV1 = func(ctx context.Context, v practice.AdviceNoticeV1) error {
		if !practiceMod.AdviceAvailable() {
			return errors.New("学习或通知模块已停用")
		}
		_, err := pushMod.Notify(ctx, push.NotifyMessage{Source: "practice.advice.v1", Priority: "low", Title: v.Title, Body: v.Body, URL: v.URL, Tag: v.Tag, Link: &events.Link{Module: "practice", Tab: "today"}})
		return err
	}
	codelabMod := codelab.NewWithStore(st.CodelabStore(), cfg.DataDir)
	devtoolsMod := devtools.NewWithStore(st.DevtoolsStore())
	githubMod := githubmod.NewWithStore(st.GitHubStore())
	// frp runs and lists its local frpc unit through 本机服务's capabilities (local.*).
	frpMod := frpmod.NewWithStore(st.FrpStore(), h.localRunner, nil, cfg.DataDir)
	remoteAccessMod := remoteaccess.New(h.wbStore, cfg.DataDir, h.localRunner)
	// 内核按 network 绑定父开关，独立开关也必须主动停止会话。启动时同时核验两者，防止误恢复。
	remoteAccessMod.Enabled = func() bool {
		return h.featReg.Enabled("network") && h.featReg.Enabled(remoteAccessMod.ID())
	}
	h.featReg.Bind(remoteAccessMod.ID(), remoteAccessMod)
	remoteAccessMod.Catalog = hostTailscaleCatalog{ts: h.tailscaleInteg}
	remoteAccessMod.Keys = hostCredentialResolver{st: st}
	remoteAccessMod.AuthState = hostAuthState{st: st, cfg: cfg, caps: h.caps}
	projectsMod := projects.NewWithStore(st.ProjectsStore())
	// 旗舰每个数据库仅有一个面板所有者。参数为已通过宿主鉴权的请求，返回固定的库内身份，无异常。
	// 各数据库独立生成密钥，切换数据库不能沿用同源浏览器保存的旧草稿。
	projectsMod.DraftOwner = func(*http.Request) string { return "panel-owner" }
	h.bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypePreferencesChanged {
			if ps, err := st.GetPanelSettings(false); err == nil {
				projectsMod.SetRepoRefreshMinutes(ps.RepoRefreshMinutes)
			}
		}
	})

	return &moduleBundle{
		builtins: []module.Module{
			warningsMod, projectsMod, deployMod, localMod, scheduleMod, notesMod, rssMod,
			hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod, booksMod, frpMod, remoteAccessMod, portfolioMod,
		},
		homeBuiltins: []module.Module{
			projectsMod, deployMod, localMod, frpMod, scheduleMod, notesMod, rssMod,
			hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod,
		},
		warnings:     warningsMod,
		books:        booksMod,
		push:         pushMod,
		remoteAccess: remoteAccessMod,
	}, nil
}
