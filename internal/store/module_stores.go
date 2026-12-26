package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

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
	modmarket "dashbord/modules/market"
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
	if v, err := wb.ModuleSchemaVersion("schedule"); err == nil && v < 2 {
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

func (s *Store) DeployStore() *deploystore.Store {
	return deploystore.NewStore(s.mustWorkbenchStore("DeployStore"), deploystore.Hooks{
		GetProject: func(id string) (*modprojects.Project, error) {
			p, err := s.ProjectsStore().GetProject(id)
			if errors.Is(err, modprojects.ErrNotFound) {
				return nil, ErrNotFound
			}
			return p, err
		},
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

type (
	deployStoreEmbedded   = deploystore.Store
	projectsStoreEmbedded = modprojects.Store
	frpStoreEmbedded      = modfrp.Store
)

type deployRecordsBridge struct {
	*Store
	*deployStoreEmbedded
	*projectsStoreEmbedded
	*frpStoreEmbedded
}

func (b deployRecordsBridge) GetSSHKey(id string) (*hostmodel.SSHKey, error) {
	return b.Store.GetSSHKey(id)
}

func (b deployRecordsBridge) LocalHost() *hostmodel.Host {
	return b.Store.LocalHost()
}

// LocalHost synthesizes a transient Host descriptor representing the machine running this Dashbord
// process. It is never persisted in the `hosts` table and never emitted to multi-device sync.
func (s *Store) LocalHost() *hostmodel.Host {
	var sudoPass string
	if s != nil {
		sudoPass = s.LocalServicesStore().LocalSudoPassword()
	}
	return hostmodel.LocalHost(sudoPass)
}

// GetHostActionsSettings returns host quick-action prefs along with current connector enabled states
// and effective visibility (satisfies deploy/records.Records).
func (s *Store) GetHostActionsSettings() (*hostmodel.HostActionsSettings, error) {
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
	return &hostmodel.HostActionsSettings{
		Prefs:               prefs,
		ConnectorStates:     connStates,
		EffectiveExtensions: hostmodel.ResolveHostExtensionVisibility(prefs, connStates),
	}, nil
}

func (b deployRecordsBridge) ProjectRef(projectID string) (*hostmodel.ProjectRef, error) {
	p, err := b.projectsStoreEmbedded.GetProject(projectID)
	if err != nil {
		if errors.Is(err, modprojects.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &hostmodel.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, nil
}

// DeployRecordsBridge exposes deployrecords.Records, localsvc.DeploymentLinks, and frp.Hosts.
type DeployRecordsBridge = deployRecordsBridge

var _ deployrecords.Records = (*deployRecordsBridge)(nil)

// DeployRecords composes the persistence port required by modules/deploy, localsvc, and frp.
func (s *Store) DeployRecords() deployRecordsBridge {
	ds := s.DeployStore()
	fs := s.FrpStore()
	// deploy owns the hosts: frp records seen through deploy show their host's name.
	fs.HostName = func(hostID string) string {
		if h, err := ds.GetHost(hostID); err == nil {
			return h.Name
		}
		return ""
	}
	return deployRecordsBridge{
		Store:                 s,
		deployStoreEmbedded:   ds,
		projectsStoreEmbedded: s.ProjectsStore(),
		frpStoreEmbedded:      fs,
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

func (s *Store) MarketStore() *modmarket.Store {
	wb := s.mustWorkbenchStore("MarketStore")
	if v, err := wb.ModuleSchemaVersion("market"); err == nil && v < 2 {
		_ = wb.MigrateModule("market", modmarket.Migrations())
	}
	return modmarket.NewStore(wb)
}

func (s *Store) RSSStore() *modrss.Store {
	rs := modrss.NewStore(s.mustWorkbenchStore("RSSStore"))
	rs.ChatsTable = "reading_chats"
	return rs
}

func (s *Store) WarningsStore() *modwarnings.Store {
	return modwarnings.NewStore(s.mustWorkbenchStore("WarningsStore"))
}

// ---------- NotesStore & the note_digest sync bridge ----------

type flagshipDigestBridge struct{ st *Store }

func (b flagshipDigestBridge) ListNoteDigests() ([]modnotes.NoteDigestRecord, error) {
	list, err := b.st.ScheduleStore().ListNoteDigests(0)
	if err != nil {
		return nil, err
	}
	out := make([]modnotes.NoteDigestRecord, 0, len(list))
	for _, d := range list {
		out = append(out, modnotes.NoteDigestRecord{
			NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
			Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
			SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
			DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
		})
	}
	return out, nil
}

func (b flagshipDigestBridge) GetNoteDigest(noteID string) (*modnotes.NoteDigestRecord, error) {
	d, err := b.st.ScheduleStore().GetNoteDigest(noteID)
	if err != nil {
		if errors.Is(err, modschedule.ErrNotFound) || errors.Is(err, ErrNotFound) {
			return nil, modnotes.ErrNotFound
		}
		return nil, err
	}
	rec := modnotes.NoteDigestRecord{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	}
	return &rec, nil
}

func (b flagshipDigestBridge) SyncUpsertNoteDigest(d modnotes.NoteDigestRecord) error {
	return b.st.ScheduleStore().SyncUpsertNoteDigest(modschedule.NoteDigest{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	})
}

func (b flagshipDigestBridge) SyncDeleteNoteDigest(noteID string) error {
	return b.st.ScheduleStore().SyncDeleteNoteDigest(noteID)
}

func (b flagshipDigestBridge) DeleteNoteDigests(noteIDs []string) (int, error) {
	return b.st.ScheduleStore().DeleteNoteDigests(noteIDs)
}

func (b flagshipDigestBridge) MarkAIUserProfileNeedsRebuild() error {
	return b.st.ScheduleStore().MarkAIUserProfileNeedsRebuild()
}

func (s *Store) NotesStore() *modnotes.Store {
	ns := modnotes.NewStore(s.mustWorkbenchStore("NotesStore"))
	// note_digest entities sync inside "notes" but live in schedule's table (R2 wire compatibility).
	ns.SetHooks(modnotes.StoreHooks{DigestBridge: flagshipDigestBridge{st: s}})
	ns.SetPublisher(s.publish)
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

// flagshipDeploymentSyncBridge bridges legacy `entityType="deployment"` sync records inside
// SyncModProjects so Dashbord preserves 100% R2 wire compatibility while keeping modules/projects
// completely decoupled from the deploy module.
type flagshipDeploymentSyncBridge struct{ st *Store }

type deploymentSyncPayload struct {
	ProjectID          string                       `json:"project_id"`
	HostID             string                       `json:"host_id"`
	InstanceName       string                       `json:"instance_name"`
	RemoteDir          string                       `json:"remote_dir"`
	ProcessMode        string                       `json:"process_mode"`
	ServiceName        string                       `json:"service_name"`
	ExecStart          string                       `json:"exec_start"`
	RunUser            string                       `json:"run_user"`
	AutoStart          bool                         `json:"auto_start"`
	SharedDirs         []string                     `json:"shared_dirs"`
	SharedPaths        []modprojects.SharedPathRule `json:"shared_paths,omitempty"`
	DockerConfig       modprojects.DockerConfig     `json:"docker_config"`
	LegacyCheckCmd     string                       `json:"legacy_check_cmd"`
	LegacyStartCmd     string                       `json:"legacy_start_cmd"`
	LegacyStopCmd      string                       `json:"legacy_stop_cmd"`
	LegacyLogPath      string                       `json:"legacy_log_path"`
	HealthCheckType    string                       `json:"health_check_type"`
	HealthCheckTarget  string                       `json:"health_check_target"`
	HealthCheckTimeout int                          `json:"health_check_timeout"`
	CaddyEnabled       bool                         `json:"caddy_enabled"`
	CaddyConfig        hostmodel.CaddyConfig        `json:"caddy_config"`
	CurrentRelease     string                       `json:"current_release"`
	LastDeployedAt     *time.Time                   `json:"last_deployed_at,omitempty"`
	EnvVars            []modprojects.EnvVar         `json:"env_vars,omitempty"`
	ConfigFiles        []hostmodel.ConfigFile       `json:"config_files,omitempty"`
	HasSecrets         bool                         `json:"has_secrets,omitempty"`
	CreatedAt          time.Time                    `json:"created_at"`
}

func toDeploymentSyncPayload(r deploystore.DeploymentSyncRow, includeCreds bool) deploymentSyncPayload {
	sharedDirs := r.SharedDirs
	if sharedDirs == nil {
		sharedDirs = []string{}
	}
	caddy := r.CaddyConfig
	if !includeCreds {
		caddy.BasicAuthPass = ""
	}
	p := deploymentSyncPayload{
		ProjectID:          r.ProjectID,
		HostID:             r.HostID,
		InstanceName:       r.InstanceName,
		RemoteDir:          r.RemoteDir,
		ProcessMode:        r.ProcessMode,
		ServiceName:        r.ServiceName,
		ExecStart:          r.ExecStart,
		RunUser:            r.RunUser,
		AutoStart:          r.AutoStart,
		SharedDirs:         sharedDirs,
		SharedPaths:        hostmodel.NormalizeSharedPaths(r.SharedPaths),
		DockerConfig:       r.DockerConfig,
		LegacyCheckCmd:     r.LegacyCheckCmd,
		LegacyStartCmd:     r.LegacyStartCmd,
		LegacyStopCmd:      r.LegacyStopCmd,
		LegacyLogPath:      r.LegacyLogPath,
		HealthCheckType:    r.HealthCheckType,
		HealthCheckTarget:  r.HealthCheckTarget,
		HealthCheckTimeout: r.HealthCheckTimeout,
		CaddyEnabled:       r.CaddyEnabled,
		CaddyConfig:        caddy,
		CurrentRelease:     r.CurrentRelease,
		LastDeployedAt:     wbsyncer.TruncTimePtr(r.LastDeployedAt),
		CreatedAt:          r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(p.SharedPaths) == 0 {
		p.SharedPaths = nil
	}
	if includeCreds {
		p.EnvVars = r.EnvVars
		p.ConfigFiles = r.ConfigFiles
		p.HasSecrets = true
	}
	return p
}

func fromDeploymentSyncPayload(id string, p deploymentSyncPayload) deploystore.DeploymentSyncRow {
	return deploystore.DeploymentSyncRow{
		ID:                 id,
		ProjectID:          p.ProjectID,
		HostID:             p.HostID,
		InstanceName:       p.InstanceName,
		RemoteDir:          p.RemoteDir,
		ProcessMode:        p.ProcessMode,
		ServiceName:        p.ServiceName,
		ExecStart:          p.ExecStart,
		RunUser:            p.RunUser,
		AutoStart:          p.AutoStart,
		EnvVars:            p.EnvVars,
		ConfigFiles:        p.ConfigFiles,
		SharedDirs:         p.SharedDirs,
		SharedPaths:        p.SharedPaths,
		DockerConfig:       p.DockerConfig,
		LegacyCheckCmd:     p.LegacyCheckCmd,
		LegacyStartCmd:     p.LegacyStartCmd,
		LegacyStopCmd:      p.LegacyStopCmd,
		LegacyLogPath:      p.LegacyLogPath,
		HealthCheckType:    p.HealthCheckType,
		HealthCheckTarget:  p.HealthCheckTarget,
		HealthCheckTimeout: p.HealthCheckTimeout,
		CaddyEnabled:       p.CaddyEnabled,
		CaddyConfig:        p.CaddyConfig,
		CurrentRelease:     p.CurrentRelease,
		LastDeployedAt:     p.LastDeployedAt,
		CreatedAt:          p.CreatedAt,
	}
}

func (b flagshipDeploymentSyncBridge) ExportAll(_ context.Context, opts wbsyncer.ExportOpts) ([]wbsyncer.ChangeRecord, error) {
	deps, err := b.st.DeployStore().ListDeploymentsForSync()
	if err != nil {
		return nil, err
	}
	out := make([]wbsyncer.ChangeRecord, 0, len(deps))
	for _, dep := range deps {
		p := toDeploymentSyncPayload(dep, opts.IncludeCredentials)
		raw, _ := json.Marshal(p)
		h, _ := wbsyncer.CanonicalHash(p)
		out = append(out, wbsyncer.ChangeRecord{
			EntityType: "deployment",
			EntityID:   dep.ID,
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func (b flagshipDeploymentSyncBridge) ExportEntity(_ context.Context, entityID string, opts wbsyncer.ExportOpts) (*wbsyncer.ChangeRecord, error) {
	dep, err := b.st.DeployStore().GetDeploymentForSync(entityID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := toDeploymentSyncPayload(*dep, opts.IncludeCredentials)
	raw, _ := json.Marshal(p)
	h, _ := wbsyncer.CanonicalHash(p)
	return &wbsyncer.ChangeRecord{
		EntityType: "deployment",
		EntityID:   dep.ID,
		Hash:       h,
		Payload:    raw,
	}, nil
}

func (b flagshipDeploymentSyncBridge) ApplyRemote(_ context.Context, rec wbsyncer.ChangeRecord, base *wbstore.SyncState, opts wbsyncer.ApplyOpts) (wbsyncer.ApplyResult, error) {
	var p deploymentSyncPayload
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return wbsyncer.ApplyResult{}, err
		}
		if hostmodel.IsLocalHostID(p.HostID) {
			return wbsyncer.ApplyResult{Applied: false}, nil
		}
	}
	return wbsyncer.ApplyStandardLWW(wbsyncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: "deployment", Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			dep, err := b.st.DeployStore().GetDeploymentForSync(rec.EntityID)
			if errors.Is(err, ErrNotFound) {
				return false, "", nil, "", nil
			}
			if err != nil {
				return false, "", nil, "", err
			}
			lp := toDeploymentSyncPayload(*dep, opts.IncludeCredentials)
			raw, h := wbsyncer.MarshalAndHash(lp)
			label := lp.ServiceName
			if label == "" {
				label = lp.InstanceName
			}
			return true, h, raw, label, nil
		},
		RemoteLabel: func() string {
			if p.ServiceName != "" {
				return p.ServiceName
			}
			return p.InstanceName
		},
		ApplyRemote: func() (bool, error) {
			if _, err := b.st.ProjectsStore().GetProject(p.ProjectID); err != nil {
				return false, nil
			}
			err := b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets)
			return err == nil, err
		},
		DeleteLocal:        func() error { return b.st.DeployStore().SyncDeleteDeployment(rec.EntityID) },
		DeferWhenUnapplied: true,
	})
}

func (b flagshipDeploymentSyncBridge) ResolveConflict(_ context.Context, entityID string, deleted bool, payload json.RawMessage, opts wbsyncer.ApplyOpts) error {
	if deleted {
		if err := b.st.DeployStore().SyncDeleteDeployment(entityID); err != nil {
			return err
		}
		b.st.RecordSyncChange(SyncModProjects, "deployment", entityID, true)
		return nil
	}
	var p deploymentSyncPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if hostmodel.IsLocalHostID(p.HostID) {
		return nil
	}
	if err := b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets); err != nil {
		return err
	}
	b.st.RecordSyncChange(SyncModProjects, "deployment", entityID, false)
	return nil
}

func (b flagshipDeploymentSyncBridge) RestoreSnapshot(_ context.Context, recs []wbsyncer.ChangeRecord, opts wbsyncer.ApplyOpts) (int, error) {
	restored := 0
	for _, rec := range recs {
		if rec.Deleted {
			continue
		}
		var p deploymentSyncPayload
		if json.Unmarshal(rec.Payload, &p) != nil || hostmodel.IsLocalHostID(p.HostID) {
			continue
		}
		if b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets) == nil {
			restored++
		}
	}
	return restored, nil
}

func (s *Store) ProjectsStoreHooks() modprojects.StoreHooks {
	return modprojects.StoreHooks{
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
		DeploymentSync: flagshipDeploymentSyncBridge{st: s},
		RepoRefreshMinutes: func() int {
			if ps, err := s.GetPanelSettings(false); err == nil {
				return ps.RepoRefreshMinutes
			}
			return modprojects.DefaultRepoRefreshMinutes
		},
	}
}

func (s *Store) ProjectsStore() *modprojects.Store {
	ps := modprojects.NewStore(s.mustWorkbenchStore("ProjectsStore"))
	ps.SetHooks(s.ProjectsStoreHooks())
	ps.SetPublisher(s.publish)
	return ps
}
