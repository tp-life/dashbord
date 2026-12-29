package store

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"

	modassets "dashbord/modules/assets"
	modbooks "dashbord/modules/books"
	modcodelab "dashbord/modules/codelab"
	modcollect "dashbord/modules/collect"
	deploymodel "dashbord/modules/deploy/model"
	deployrecords "dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	moddevtools "dashbord/modules/devtools"
	modfrp "dashbord/modules/frp"
	modgithub "dashbord/modules/github"
	hostmodel "dashbord/modules/hostkit/model"
	modhot "dashbord/modules/hot"
	modlocal "dashbord/modules/localsvc"

	modnotes "dashbord/modules/notes"
	modpractice "dashbord/modules/practice"
	modprojects "dashbord/modules/projects"
	modrss "dashbord/modules/rss"
	modschedule "dashbord/modules/schedule"
	modwarnings "dashbord/modules/warnings"
)

// Module store factories bound to this flagship SQLite connection. Every instance gets the event
// sink (SetPublisher), so cross-module cleanup travels as contract events (notes.purged,
// notes.refs_changed, projects.deleted, deploy.host_deleted) that the referencing modules handle on
// their own tables; cross-module reads go through the broker from each module's Register. What
// stays here is host-owned data (git accounts, SSH keys, GitHub / panel settings, reading chats),
// the sync wire-compatibility bridges (remote deployments inside "projects", note digests inside
// "notes") and the deployrecords.Records composition.

// repairLegacyModuleConfigs 无参数，在旧库引导完成后将连接和密钥交给各模块的升级入口。
// 在开放访问前串行调用，各所有者独立提交可重入的修复事务。返回首个失败，下一次打开时重试。
func (s *Store) repairLegacyModuleConfigs() error {
	if err := modprojects.RepairLegacyConfig(s.db, s.cipher); err != nil {
		return err
	}
	return deploystore.RepairLegacyConfig(s.db, s.cipher)
}

// SetPublisher installs the event sink handed to every module store (normally the bus's Publish).
// Stores created before the call publish through it as well.
func (s *Store) SetPublisher(fn func(events.Event)) {
	s.pubMu.Lock()
	s.publisher = fn
	s.pubMu.Unlock()
}

// publish forwards ev to the installed event sink (dropped while none is set).
func (s *Store) publish(ev events.Event) {
	s.pubMu.RLock()
	fn := s.publisher
	s.pubMu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

func (s *Store) mustWorkbenchStore(name string) *wbstore.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic(name + ": " + err.Error())
	}
	return wb
}

func (s *Store) AssetsStore() *modassets.Store {
	return modassets.NewStore(s.mustWorkbenchStore("AssetsStore"))
}
func (s *Store) CodelabStore() *modcodelab.Store {
	wb := s.mustWorkbenchStore("CodelabStore")
	if v, err := wb.ModuleSchemaVersion("codelab"); err == nil && v < 3 {
		_ = wb.MigrateModule("codelab", modcodelab.Migrations())
	}
	return modcodelab.NewStore(wb)
}
func (s *Store) DevtoolsStore() *moddevtools.Store {
	return moddevtools.NewStore(s.mustWorkbenchStore("DevtoolsStore"))
}
func (s *Store) HotStore() *modhot.Store { return modhot.NewStore(s.mustWorkbenchStore("HotStore")) }
func (s *Store) LocalServicesStore() *modlocal.Store {
	return modlocal.NewStore(s.mustWorkbenchStore("LocalServicesStore"))
}
func (s *Store) PracticeStore() *modpractice.Store {
	return modpractice.NewStore(s.mustWorkbenchStore("PracticeStore"))
}
func (s *Store) ScheduleStore() *modschedule.Store {
	wb := s.mustWorkbenchStore("ScheduleStore")
	if v, err := wb.ModuleSchemaVersion("schedule"); err == nil && v < 3 {
		_ = wb.MigrateModule("schedule", modschedule.Migrations())
	}
	return modschedule.NewStore(wb)
}

func (s *Store) BooksStore() *modbooks.Store {
	bs := modbooks.NewStore(s.mustWorkbenchStore("BooksStore"))
	bs.OnDeleteBookChat = func(subject string) {
		_ = s.DeleteReadingChat(subject)
	}
	return bs
}

func (s *Store) CollectStore() *modcollect.Store {
	return modcollect.NewStore(s.mustWorkbenchStore("CollectStore"))
}

// deploymentReader 无参数，返回部署侧项目读取端口。装配总线后始终使用原总线，缺少提供方不回退。
// 独立存储环境没有应用注册流程，只注册同一只读处理器。读取开关异常时拒绝访问，不绕过权限。
func (s *Store) deploymentReader() deployrecords.ProjectReader {
	s.pubMu.RLock()
	b := s.moduleBroker
	s.pubMu.RUnlock()
	if b == nil {
		// 独立宿主按设备设置判断功能开关。每次调用单独读取，避免切换功能后沿用旧的授权。
		b = broker.New(func(id string) bool {
			flags, err := s.GetLocalFeatures()
			enabled, explicit := flags[id]
			return err == nil && (!explicit || enabled)
		}, nil)
		if err := s.ProjectsStore().ProvideDeploymentReader(b); err != nil {
			return deployrecords.ProjectReader{}
		}
	}
	return deployrecords.NewProjectReader(b)
}

// SetModuleBroker 在装配模块前绑定宿主总线 b（*broker.Broker），无返回值及错误。
// 读写指针由 pubMu 保护，调用能力时不持锁，避免与事件发布互锁。
func (s *Store) SetModuleBroker(b *broker.Broker) {
	s.pubMu.Lock()
	defer s.pubMu.Unlock()
	s.moduleBroker = b
}

// DeployStore 无参数，返回部署仓储。内核初始化失败保留原有行为，项目缺失延迟至读取时处理。
func (s *Store) DeployStore() *deploystore.Store {
	return s.deployStoreWithReader(s.deploymentReader())
}

// deployStoreWithReader 按 reader（deployrecords.ProjectReader）装配部署仓储，返回仓储指针。
// 只注入只读查询，不向部署传递项目仓储或写入权限。内核未初始化沿用宿主错误。
func (s *Store) deployStoreWithReader(reader deployrecords.ProjectReader) *deploystore.Store {
	return deploystore.NewStore(s.mustWorkbenchStore("DeployStore"), deploystore.Hooks{
        ManagedKeyMu:&s.managedKeyMu,
        ManagedKeyExists:s.managedKeyExists,
        DeleteManagedKey:s.deleteManagedKey,
		GetProject:        reader.GetProject,
		ProjectSummary:    reader.Summary,
		LocalSudoPassword: s.LocalServicesStore().LocalSudoPassword,
		Publish:           s.publish,
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := s.GetSSHKey(id)
			if err != nil || k == nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
}

type deployStoreEmbedded = deploystore.Store

// deployHostServices 限制组合对象的宿主权限。禁止通过嵌入整个宿主 Store 重新取得项目私有仓储。
type deployHostServices interface {
	CreateSSHKey(hostmodel.SSHKeyInput) (*hostmodel.SSHKey, error)
	GetSSHKey(string) (*hostmodel.SSHKey, error)
	ListSSHKeys() ([]hostmodel.SSHKey, error)
	UpdateSSHKey(string, hostmodel.SSHKeyInput) (*hostmodel.SSHKey, error)
	GetCloudflareConfig() (*hostmodel.CloudflareConfig, error)
	SaveCloudflareConfig(hostmodel.CloudflareConfigInput) (*hostmodel.CloudflareConfig, error)
	GetHostActionsSettings() (*deploymodel.HostActionsSettings, error)
}

// deployRecordsBridge 仅装配部署运行时所需服务和只读项目端口。
type deployRecordsBridge struct {
	deployHostServices
	*deployStoreEmbedded
	deployrecords.ProjectReader
}

// LocalHost synthesizes a transient Host descriptor representing the machine running this Dashbord
// process. It is never persisted in the `hosts` table and never emitted to multi-device sync.
func (s *Store) LocalHost() *deploymodel.Host {
	var sudoPass string
	if s != nil {
		sudoPass = s.LocalServicesStore().LocalSudoPassword()
	}
	return deploymodel.LocalHost(sudoPass)
}

// GetHostActionsSettings returns host quick-action prefs along with current connector enabled states
// and effective visibility (satisfies deploy/records.Records).
func (s *Store) GetHostActionsSettings() (*deploymodel.HostActionsSettings, error) {
	prefs, err := s.DeployStore().GetHostActionsPrefs()
	if err != nil {
		return nil, err
	}
	connStates := make(map[string]bool, 2)
	for _, id := range []string{"tailscale", "proxyd"} {
		if c, err := s.GetConnector(id); err == nil && c != nil {
			connStates[id] = c.Enabled
		}
	}
	return &deploymodel.HostActionsSettings{
		Prefs:               prefs,
		ConnectorStates:     connStates,
		EffectiveExtensions: deploymodel.ResolveHostExtensionVisibility(prefs, connStates),
	}, nil
}

// DeployRecordsBridge 仅向部署装配所需存储。穿透与本机服务通过各自的宿主能力协作。
type DeployRecordsBridge = deployRecordsBridge

var _ deployrecords.Records = (*deployRecordsBridge)(nil)

// DeployRecords 无参数，装配部署和主机运行端口，返回本次宿主的桥接对象，初始化错误由宿主报告。
func (s *Store) DeployRecords() deployRecordsBridge {
	reader := s.deploymentReader()
	ds := s.deployStoreWithReader(reader)
	return deployRecordsBridge{
		deployHostServices:  s,
		deployStoreEmbedded: ds,
		ProjectReader:       reader,
	}
}

func (s *Store) FrpStore() *modfrp.Store {
	return modfrp.NewStore(s.mustWorkbenchStore("FrpStore"))
}

func (s *Store) GitHubStore() *modgithub.Store {
	gs := modgithub.NewStore(s.mustWorkbenchStore("GitHubStore"))
	gs.SetHooks(modgithub.StoreHooks{
		GetTokenSettings: func() (modgithub.GitHubTokenSettings, error) {
			cfg, err := s.GetGitHubSettings()
			return modgithub.GitHubTokenSettings{
				Token:       cfg.Token,
				PreferToken: cfg.PreferToken,
			}, err
		},
	})
	return gs
}

func (s *Store) RSSStore() *modrss.Store {
	rs := modrss.NewStore(s.mustWorkbenchStore("RSSStore"))
	rs.ChatsTable = "reading_chats"
	return rs
}

func (s *Store) WarningsStore() *modwarnings.Store {
	return modwarnings.NewStore(s.mustWorkbenchStore("WarningsStore"))
}

// ---------- NotesStore（B3 整改：笔记摘要所有权已单向交接至 notes_digests） ----------

func (s *Store) NotesStore() *modnotes.Store {
	wb := s.mustWorkbenchStore("NotesStore")
	if v, err := wb.ModuleSchemaVersion("notes"); err == nil && v < 9 {
		_ = wb.MigrateModule("notes", modnotes.Migrations())
	}
	ns := modnotes.NewStore(wb)
	ns.SetPublisher(s.publish)
	// 一次性受控交接：当 notes_digests 尚为空且旧 schedule_note_digests 存有历史摘要时，
	// 通过双方导出/导入接口单向迁入 notes_digests，之后 notes 完全独立拥有读写与同步权。
	if ns.CountNoteDigests() == 0 {
		if legacy, err := s.ScheduleStore().ExportLegacyNoteDigests(); err == nil && len(legacy) > 0 {
			recs := make([]modnotes.NoteDigestRecord, 0, len(legacy))
			for _, d := range legacy {
				recs = append(recs, modnotes.NoteDigestRecord{
					NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
					Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
					SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
					DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
				})
			}
			_, _ = ns.ImportLegacyDigests(recs)
		}
	}
	return ns
}

// ---------- ProjectsStore: host-owned credentials and the deployment sync bridge ----------

type flagshipGitAccountBridge struct{ st *Store }

func toModGitAccount(a GitAccount) modprojects.GitAccount {
	return modprojects.GitAccount{
		ID: a.ID, Name: a.Name, Provider: a.Provider, BaseURL: a.BaseURL,
		Username: a.Username, HasToken: a.HasToken, DefaultProtocol: a.DefaultProtocol,
		SSHKeyID: a.SSHKeyID, ViaProxy: a.ViaProxy, CreatedAt: a.CreatedAt,
		UpdatedAt: a.UpdatedAt, Token: a.Token,
	}
}

func fromModGitAccountInput(in modprojects.GitAccountInput) GitAccountInput {
	return GitAccountInput{
		Name: in.Name, Provider: in.Provider, BaseURL: in.BaseURL,
		Username: in.Username, Token: in.Token, ClearToken: in.ClearToken,
		DefaultProtocol: in.DefaultProtocol, SSHKeyID: in.SSHKeyID, ViaProxy: in.ViaProxy,
	}
}

func (b flagshipGitAccountBridge) ListGitAccounts() ([]modprojects.GitAccount, error) {
	list, err := b.st.ListGitAccounts()
	if err != nil {
		return nil, err
	}
	out := make([]modprojects.GitAccount, 0, len(list))
	for _, a := range list {
		out = append(out, toModGitAccount(a))
	}
	return out, nil
}

// GitAccountExistsV1 按 ctx（请求上下文）和 id（string，账号标识）返回存在标记及查询错误。
// 仅查询宿主自己的主键，不读取令牌或 SSH 配置。单条语句无需写锁，结果不作为执行授权。
func (b flagshipGitAccountBridge) GitAccountExistsV1(ctx context.Context, id string) (bool, error) {
	var found bool
	err := b.st.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM git_accounts WHERE id=?)", id).Scan(&found)
	return found, err
}

func (b flagshipGitAccountBridge) GetGitAccount(id string) (*modprojects.GitAccount, error) {
	a, err := b.st.GetGitAccount(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, modprojects.ErrNotFound
		}
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) CreateGitAccount(in modprojects.GitAccountInput) (*modprojects.GitAccount, error) {
	a, err := b.st.CreateGitAccount(fromModGitAccountInput(in))
	if err != nil {
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) UpdateGitAccount(id string, in modprojects.GitAccountInput) (*modprojects.GitAccount, error) {
	a, err := b.st.UpdateGitAccount(id, fromModGitAccountInput(in))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, modprojects.ErrNotFound
		}
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) DeleteGitAccount(id string) error {
	err := b.st.DeleteGitAccount(id)
	if errors.Is(err, ErrNotFound) {
		return modprojects.ErrNotFound
	}
	return err
}

// ProjectsStoreHooks 无参数，返回项目仓储的宿主端口，内核未就绪时沿用宿主错误。
// 绑定项目同步分区和部署模块的版本化记录协议，不读取项目或部署私表，不在宿主转换业务载荷。
func (s *Store) ProjectsStoreHooks() modprojects.StoreHooks {
	return modprojects.StoreHooks{
		// 接收 ctx（查询上下文）和 summaries（是否读取列表摘要），返回项目分区完整索引或查询错误。
		OpenConflictsV1: func(ctx context.Context, summaries bool) ([]wbstore.SyncConflict, error) {
			return s.openSyncConflictIndex(ctx, SyncModProjects, summaries)
		},
		GitAccounts: flagshipGitAccountBridge{st: s},
		GetSSHKey: func(id string) (*modprojects.SSHKeyMaterial, error) {
			k, err := s.GetSSHKey(id)
			if err != nil {
				return nil, err
			}
			return &modprojects.SSHKeyMaterial{
				ID: k.ID, Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase,
			}, nil
		},
		DeploymentSync: deploystore.NewDeploymentSyncV1(s.mustWorkbenchStore("ProjectsStoreHooks")),
		RepoRefreshMinutes: func() int {
			if ps, err := s.GetPanelSettings(false); err == nil {
				return ps.RepoRefreshMinutes
			}
			return modprojects.DefaultRepoRefreshMinutes
		},
	}
}

// ProjectsStore 无参数，装配并返回项目仓储。内核存储未就绪时沿用宿主初始化错误。
// 同一主库可有多个仓储实例，只保留一个删除事件订阅，避免反复构造适配器后重复清理。
func (s *Store) ProjectsStore() *modprojects.Store {
	ps := modprojects.NewStore(s.mustWorkbenchStore("ProjectsStore"))
	ps.SetHooks(s.ProjectsStoreHooks())
	ps.SetPublisher(s.publish)
	s.pubMu.Lock()
	if s.gitAccountRemovedV2 == nil {
		s.gitAccountRemovedV2 = ps.GitAccountRemovedV2
	}
	s.pubMu.Unlock()
	return ps
}
