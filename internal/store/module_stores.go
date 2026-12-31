// 旗舰仓储工厂提供宿主资源和基础服务。可选同步分区在工作台完成注册后由组合根单独连接。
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

// 工厂为模块装配同一宿主的内核连接和事件发布器。引用方自行处理删除通知并维护自己的表。
// 业务查询使用注册时取得的能力，宿主仅装配账号、密钥、设置和必要的兼容端口。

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

// ScheduleStore 无参数，返回宿主装配的日程仓储。直接打开旧库的入口也要执行模块迁移，
// 避免跳过正式注册时按新版列读取旧表。迁移事务由内核控制，包装失败沿用工厂的异常处理。
func (s *Store) ScheduleStore() *modschedule.Store {
	wb := s.mustWorkbenchStore("ScheduleStore")
	migrations := modschedule.Migrations()
	if v, err := wb.ModuleSchemaVersion("schedule"); err == nil && v < migrations[len(migrations)-1].Version {
		_ = wb.MigrateModule("schedule", migrations)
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

// SetModuleBroker 在装配模块前绑定宿主总线 b（*broker.Broker），无返回值及错误。
// 读写指针由 pubMu 保护，调用能力时不持锁，避免与事件发布互锁。
func (s *Store) SetModuleBroker(b *broker.Broker) {
	s.pubMu.Lock()
	defer s.pubMu.Unlock()
	s.moduleBroker = b
}

// DeployStore 无参数，返回部署仓储。内核初始化失败保留原有行为，项目缺失延迟至读取时处理。
func (s *Store) DeployStore() *deploystore.Store {
	ds, _ := s.deploymentPorts()
	return ds
}

// deploymentPorts 无参数，返回同一宿主的部署仓储和项目只读客户端。内核未初始化沿用宿主错误。
// 仅在锁内复制总线，读取和本机提权端口都绑定此快照。缺席时不自行构造其他模块的仓储或注册提供者。
// 不在注册阶段改写已经创建的端口，避免同一数据库上的另一工作台接管调用者身份。
func (s *Store) deploymentPorts() (*deploystore.Store, deployrecords.ProjectReader) {
	s.pubMu.RLock()
	b := s.moduleBroker
	s.pubMu.RUnlock()
	reader := deployrecords.NewProjectReader(b)
	ds := deploystore.NewStore(s.mustWorkbenchStore("DeployStore"), deploystore.Hooks{
		ManagedKeyMu:     &s.managedKeyMu,
		ManagedKeyExists: s.managedKeyExists,
		DeleteManagedKey: s.deleteManagedKey,
		GetProject:       reader.GetProject,
		ProjectSummary:   reader.Summary,
		ProjectSummaries: reader.Summaries,
		LocalSudo:        deployrecords.NewSudoSource(b),
		Publish:          s.publish,
		ConnectorEnabled: s.connectorEnabled,
		// 接收 id（string，密钥标识），返回托管材料与可用标记，读取失败不向部署泄露宿主错误。
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := s.GetSSHKey(id)
			if err != nil || k == nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
	return ds, reader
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
}

// deployRecordsBridge 仅装配部署运行时所需服务和只读项目端口。
type deployRecordsBridge struct {
	deployHostServices
	*deployStoreEmbedded
	deployrecords.ProjectReader
}

// DeployRecordsBridge 仅向部署装配所需存储。穿透与本机服务通过各自的宿主能力协作。
type DeployRecordsBridge = deployRecordsBridge

var _ deployrecords.Records = (*deployRecordsBridge)(nil)

// DeployRecords 无参数，装配部署和主机运行端口，返回本次宿主的桥接对象，初始化错误由宿主报告。
func (s *Store) DeployRecords() deployRecordsBridge {
	ds, reader := s.deploymentPorts()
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

// 项目仓储只在这里装配宿主自有的凭据及设置。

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

// projectSSHKeyChoicesV1 接收 ctx（context.Context，候选请求），返回项目需要的标识和名称或查询错误。
// 密钥由宿主偏好持有。只同步了元数据的设备没有可用私钥，不能列为候选。查询不读取密钥正文，也不触碰磁盘私钥。
// 一条只读语句使用 SQLite 语句快照，无需写锁或额外事务。并发删除后由执行端重新解析，不沿用列表中的授权。
func (s *Store) projectSSHKeyChoicesV1(ctx context.Context) ([]modprojects.SSHKeyChoiceV1, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM ssh_keys
		WHERE private_key_enc <> '' ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	choices := []modprojects.SSHKeyChoiceV1{}
	for rows.Next() {
		var choice modprojects.SSHKeyChoiceV1
		if err := rows.Scan(&choice.ID, &choice.Name); err != nil {
			return nil, err
		}
		choices = append(choices, choice)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return choices, nil
}

// ProjectsStoreHooks 无参数，返回项目仓储的宿主端口，内核未就绪时沿用宿主错误。
// 从工厂创建项目仓储不代表部署已安装。只有工作台完成注册时才可装配实际存在的历史分区。
func (s *Store) ProjectsStoreHooks() modprojects.StoreHooks {
	return modprojects.StoreHooks{
		// 接收 ctx（查询上下文）和 summaries（是否读取列表摘要），返回项目分区完整索引或查询错误。
		OpenConflictsV1: func(ctx context.Context, summaries bool) ([]wbstore.SyncConflict, error) {
			return s.openSyncConflictIndex(ctx, SyncModProjects, summaries)
		},
		GitAccounts:     flagshipGitAccountBridge{st: s},
		SSHKeyChoicesV1: s.projectSSHKeyChoicesV1,
		// 接收 id（托管密钥标识），返回授权操作需要的密钥材料或读取错误，不读取磁盘私钥。
		GetSSHKey: func(id string) (*modprojects.SSHKeyMaterial, error) {
			k, err := s.GetSSHKey(id)
			if err != nil {
				return nil, err
			}
			return &modprojects.SSHKeyMaterial{
				ID: k.ID, Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase,
			}, nil
		},
		// 无参读取本机仓库刷新周期。设置不可读时返回项目默认分钟数，不向外传递错误。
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
