package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	modprojects "github.com/tp-life/dashbord/modules/projects"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// All Projects domain types are aliased directly from standalone modules/projects so flagship
// callers (deploy, deployer, localsvc, codelab, tests) share one canonical definition.
type (
	Project         = modprojects.Project
	DockerConfig    = modprojects.DockerConfig
	ArtifactMapping = modprojects.ArtifactMapping
	SharedPathRule  = modprojects.SharedPathRule
	ProjectLink     = modprojects.ProjectLink
	EnvVar          = modprojects.EnvVar
	GitSnapshot     = modprojects.GitSnapshot
	ProjectMeta     = modprojects.ProjectMeta
	ProjectSyncRow  = modprojects.ProjectSyncRow
	ProjectScript   = modprojects.ProjectScript
	Milestone       = modprojects.Milestone
	Task            = modprojects.Task
	TaskCommit      = modprojects.TaskCommit
	TaskFilter      = modprojects.TaskFilter
)

const (
	SharedModeSeedOnce        = modprojects.SharedModeSeedOnce
	SharedModeProtectedConfig = modprojects.SharedModeProtectedConfig
	ProjectKindDeploy         = modprojects.ProjectKindDeploy
	ProjectKindCode           = modprojects.ProjectKindCode
	TaskTodo                  = modprojects.TaskTodo
	TaskDoing                 = modprojects.TaskDoing
	TaskDone                  = modprojects.TaskDone
)

func sqlNullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func sameTime(a, b *time.Time) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.UTC().Equal(b.UTC())
}

func mapProjectErr(err error) error {
	if errors.Is(err, modprojects.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// flagshipGitAccountBridge exposes flagship Dashbord's global git_accounts table to modules/projects.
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
	ProjectID          string           `json:"project_id"`
	HostID             string           `json:"host_id"`
	InstanceName       string           `json:"instance_name"`
	RemoteDir          string           `json:"remote_dir"`
	ProcessMode        string           `json:"process_mode"`
	ServiceName        string           `json:"service_name"`
	ExecStart          string           `json:"exec_start"`
	RunUser            string           `json:"run_user"`
	AutoStart          bool             `json:"auto_start"`
	SharedDirs         []string         `json:"shared_dirs"`
	SharedPaths        []SharedPathRule `json:"shared_paths,omitempty"`
	DockerConfig       DockerConfig     `json:"docker_config"`
	LegacyCheckCmd     string           `json:"legacy_check_cmd"`
	LegacyStartCmd     string           `json:"legacy_start_cmd"`
	LegacyStopCmd      string           `json:"legacy_stop_cmd"`
	LegacyLogPath      string           `json:"legacy_log_path"`
	HealthCheckType    string           `json:"health_check_type"`
	HealthCheckTarget  string           `json:"health_check_target"`
	HealthCheckTimeout int              `json:"health_check_timeout"`
	CaddyEnabled       bool             `json:"caddy_enabled"`
	CaddyConfig        CaddyConfig      `json:"caddy_config"`
	CurrentRelease     string           `json:"current_release"`
	LastDeployedAt     *time.Time       `json:"last_deployed_at,omitempty"`
	EnvVars            []EnvVar         `json:"env_vars,omitempty"`
	ConfigFiles        []ConfigFile     `json:"config_files,omitempty"`
	HasSecrets         bool             `json:"has_secrets,omitempty"`
	CreatedAt          time.Time        `json:"created_at"`
}

func toDeploymentSyncPayload(r DeploymentSyncRow, includeCreds bool) deploymentSyncPayload {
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
		SharedPaths:        NormalizeSharedPaths(r.SharedPaths),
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

func fromDeploymentSyncPayload(id string, p deploymentSyncPayload) DeploymentSyncRow {
	return DeploymentSyncRow{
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
	deps, err := b.st.ListDeploymentsForSync()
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
	dep, err := b.st.GetDeploymentForSync(entityID)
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
		if IsLocalHostID(p.HostID) {
			return wbsyncer.ApplyResult{Applied: false}, nil
		}
	}
	return wbsyncer.ApplyStandardLWW(wbsyncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: "deployment", Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			dep, err := b.st.GetDeploymentForSync(rec.EntityID)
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
			if _, err := b.st.GetProject(p.ProjectID); err != nil {
				return false, nil
			}
			err := b.st.SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets)
			return err == nil, err
		},
		DeleteLocal:        func() error { return b.st.SyncDeleteDeployment(rec.EntityID) },
		DeferWhenUnapplied: true,
	})
}

func (b flagshipDeploymentSyncBridge) ResolveConflict(_ context.Context, entityID string, deleted bool, payload json.RawMessage, opts wbsyncer.ApplyOpts) error {
	if deleted {
		if err := b.st.SyncDeleteDeployment(entityID); err != nil {
			return err
		}
		b.st.RecordSyncChange(SyncModProjects, "deployment", entityID, true)
		return nil
	}
	var p deploymentSyncPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if IsLocalHostID(p.HostID) {
		return nil
	}
	if err := b.st.SyncUpsertDeployment(fromDeploymentSyncPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets); err != nil {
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
		if json.Unmarshal(rec.Payload, &p) != nil || IsLocalHostID(p.HostID) {
			continue
		}
		if b.st.SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets) == nil {
			restored++
		}
	}
	return restored, nil
}

// ProjectsStoreHooks returns flagship StoreHooks wiring weak cross-module cleanup (deployments,
// artifacts, local_services, schedule_events/todos), global git_accounts, managed ssh_keys, and
// legacy deployment sync records.
func (s *Store) ProjectsStoreHooks() modprojects.StoreHooks {
	return modprojects.StoreHooks{
		OnProjectDeleted: func(projectID string, fromSync bool) {
			var depIDs, eventIDs, todoIDs []string
			if !fromSync {
				if rows, err := s.db.Query(`SELECT id FROM deployments WHERE project_id=? AND host_id<>'__local__'`, projectID); err == nil {
					for rows.Next() {
						var did string
						if rows.Scan(&did) == nil {
							depIDs = append(depIDs, did)
						}
					}
					_ = rows.Close()
				}
				if rows, err := s.db.Query(`SELECT id FROM schedule_events WHERE project_id=?`, projectID); err == nil {
					for rows.Next() {
						var eid string
						if rows.Scan(&eid) == nil {
							eventIDs = append(eventIDs, eid)
						}
					}
					_ = rows.Close()
				}
				if rows, err := s.db.Query(`SELECT id FROM schedule_todos WHERE project_id=?`, projectID); err == nil {
					for rows.Next() {
						var tid string
						if rows.Scan(&tid) == nil {
							todoIDs = append(todoIDs, tid)
						}
					}
					_ = rows.Close()
				}
			}
			// Explicit controlled cleanup (replaces cross-module ON DELETE CASCADE per AGENTS.md §1.2.3).
			_, _ = s.db.Exec(`DELETE FROM deployments WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`DELETE FROM artifacts WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE local_services SET project_id='' WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE schedule_events SET project_id=NULL WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE schedule_todos SET project_id=NULL WHERE project_id=?`, projectID)
			if !fromSync {
				for _, did := range depIDs {
					s.RecordSyncChange(SyncModProjects, "deployment", did, true)
				}
				for _, eid := range eventIDs {
					s.RecordSyncChange(SyncModSchedule, "event", eid, false)
				}
				for _, tid := range todoIDs {
					s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
				}
			}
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
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("ProjectsStore: " + err.Error())
	}
	ps := modprojects.NewStore(wb)
	ps.SetHooks(s.ProjectsStoreHooks())
	return ps
}

// ---------- Thin compatibility forwarders to modules/projects ----------

func (s *Store) CreateProject(p Project) (*Project, error) {
	out, err := s.ProjectsStore().CreateProject(p)
	return out, mapProjectErr(err)
}

func (s *Store) UpdateProject(id string, p Project) (*Project, error) {
	out, err := s.ProjectsStore().UpdateProject(id, p)
	return out, mapProjectErr(err)
}

func (s *Store) DeleteProject(id string) error {
	return mapProjectErr(s.ProjectsStore().DeleteProject(id))
}

func (s *Store) GetProject(id string) (*Project, error) {
	out, err := s.ProjectsStore().GetProject(id)
	return out, mapProjectErr(err)
}

func (s *Store) ListProjects() ([]Project, error) {
	return s.ProjectsStore().ListProjects()
}

func (s *Store) ListDeployProjects() ([]Project, error) {
	return s.ProjectsStore().ListDeployProjects()
}

func (s *Store) UpdateProjectMeta(id string, m ProjectMeta) (*Project, error) {
	out, err := s.ProjectsStore().UpdateProjectMeta(id, m)
	return out, mapProjectErr(err)
}

func (s *Store) SetProjectGit(id string, g *GitSnapshot) error {
	return mapProjectErr(s.ProjectsStore().SetProjectGit(id, g))
}

func (s *Store) BindProjectLocal(id, localDir, serviceType, buildCommand string) (*Project, error) {
	out, err := s.ProjectsStore().BindProjectLocal(id, localDir, serviceType, buildCommand)
	return out, mapProjectErr(err)
}

func (s *Store) UniqueProjectSlug(slug, name string) (string, error) {
	return s.ProjectsStore().UniqueProjectSlug(slug, name)
}

func (s *Store) GetProjectScripts(id string) ([]ProjectScript, error) {
	out, err := s.ProjectsStore().GetProjectScripts(id)
	return out, mapProjectErr(err)
}

func (s *Store) SetProjectScripts(id string, list []ProjectScript) ([]ProjectScript, error) {
	out, err := s.ProjectsStore().SetProjectScripts(id, list)
	return out, mapProjectErr(err)
}

func (s *Store) ListProjectsForSync() ([]ProjectSyncRow, error) {
	return s.ProjectsStore().ListProjectsForSync()
}

func (s *Store) GetProjectForSync(id string) (*ProjectSyncRow, error) {
	out, err := s.ProjectsStore().GetProjectForSync(id)
	return out, mapProjectErr(err)
}

func (s *Store) SyncUpsertProject(r ProjectSyncRow, includeSecrets bool) (bool, error) {
	return s.ProjectsStore().SyncUpsertProject(r, includeSecrets)
}

func (s *Store) SyncDeleteProject(id string) error {
	return s.ProjectsStore().SyncDeleteProject(id)
}

func (s *Store) ListMilestones(projectID string) ([]Milestone, error) {
	return s.ProjectsStore().ListMilestones(projectID)
}

func (s *Store) GetMilestone(id string) (*Milestone, error) {
	out, err := s.ProjectsStore().GetMilestone(id)
	return out, mapProjectErr(err)
}

func (s *Store) CreateMilestone(m Milestone) (*Milestone, error) {
	out, err := s.ProjectsStore().CreateMilestone(m)
	return out, mapProjectErr(err)
}

func (s *Store) UpdateMilestone(id string, m Milestone) (*Milestone, error) {
	out, err := s.ProjectsStore().UpdateMilestone(id, m)
	return out, mapProjectErr(err)
}

func (s *Store) DeleteMilestone(id string) error {
	return mapProjectErr(s.ProjectsStore().DeleteMilestone(id))
}

func (s *Store) SetMilestoneReminded(id string, at time.Time) error {
	return mapProjectErr(s.ProjectsStore().SetMilestoneReminded(id, at))
}

func (s *Store) SyncUpsertMilestone(m Milestone) error {
	return s.ProjectsStore().SyncUpsertMilestone(m)
}

func (s *Store) SyncDeleteMilestone(id string) error {
	return s.ProjectsStore().SyncDeleteMilestone(id)
}

func (s *Store) ListTasks(f TaskFilter) ([]Task, error) {
	return s.ProjectsStore().ListTasks(f)
}

func (s *Store) GetTask(id string) (*Task, error) {
	out, err := s.ProjectsStore().GetTask(id)
	return out, mapProjectErr(err)
}

func (s *Store) GetTaskByNumber(projectID string, num int) (*Task, error) {
	out, err := s.ProjectsStore().GetTaskByNumber(projectID, num)
	return out, mapProjectErr(err)
}

func (s *Store) CreateTask(t Task) (*Task, error) {
	out, err := s.ProjectsStore().CreateTask(t)
	return out, mapProjectErr(err)
}

func (s *Store) UpdateTask(id string, t Task) (*Task, error) {
	out, err := s.ProjectsStore().UpdateTask(id, t)
	return out, mapProjectErr(err)
}

func (s *Store) DeleteTask(id string) error {
	return mapProjectErr(s.ProjectsStore().DeleteTask(id))
}

func (s *Store) MoveTasks(projectID, status string, ids []string) error {
	return mapProjectErr(s.ProjectsStore().MoveTasks(projectID, status, ids))
}

func (s *Store) SetTaskReminded(id string, at time.Time) error {
	return mapProjectErr(s.ProjectsStore().SetTaskReminded(id, at))
}

func (s *Store) LinkTaskCommit(taskID string, c TaskCommit) (bool, error) {
	return s.ProjectsStore().LinkTaskCommit(taskID, c)
}

func (s *Store) SyncUpsertTask(t Task) (bool, error) {
	return s.ProjectsStore().SyncUpsertTask(t)
}

func (s *Store) SyncDeleteTask(id string) error {
	return s.ProjectsStore().SyncDeleteTask(id)
}
