package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// ProjectsAdapter syncs git_accounts, portable projects config (with custom scripts),
// project_milestones, and project_tasks across devices.
// - Machine-local fields (`projects.local_dir`, `projects.git_cache_json`, `reminded_at`, `artifacts`, `project_task_commits`) are strictly excluded.
// - Sensitive credentials (`git_accounts.token`, `projects.default_env_vars`) are ONLY synced when `sync_credentials` is enabled.
// - UNIQUE(projects.slug) and UNIQUE(project_tasks.project_id, number) collisions are resolved deterministically.
type ProjectsAdapter struct {
	st *store.Store
}

func NewProjectsAdapter(st *store.Store) *ProjectsAdapter {
	return &ProjectsAdapter{st: st}
}

func (a *ProjectsAdapter) Module() string { return store.SyncModProjects }

type gitAccountPayload struct {
	Name            string    `json:"name"`
	Provider        string    `json:"provider"`
	BaseURL         string    `json:"base_url"`
	Username        string    `json:"username"`
	DefaultProtocol string    `json:"default_protocol"`
	SSHKeyID        string    `json:"ssh_key_id,omitempty"`
	ViaProxy        bool      `json:"via_proxy"`
	Token           string    `json:"token,omitempty"`
	HasSecrets      bool      `json:"has_secrets,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type projectPayload struct {
	Name                string                  `json:"name"`
	Slug                string                  `json:"slug"`
	ServiceType         string                  `json:"service_type"`
	Description         string                  `json:"description"`
	BuildCommand        string                  `json:"build_command"`
	ArtifactMappings    []store.ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string                `json:"ignore_patterns"`
	DefaultRemoteDir    string                  `json:"default_remote_dir"`
	DefaultExecStart    string                  `json:"default_exec_start"`
	PostExtractCmd      string                  `json:"post_extract_cmd"`
	KeepReleases        int                     `json:"keep_releases"`
	DefaultDockerConfig store.DockerConfig      `json:"default_docker_config"`
	Kind                string                  `json:"kind"`
	RepoRemote          string                  `json:"repo_remote"`
	GithubRepo          string                  `json:"github_repo"`
	DefaultBranch       string                  `json:"default_branch"`
	GitAccountID        string                  `json:"git_account_id,omitempty"`
	Tags                []string                `json:"tags"`
	NoteID              string                  `json:"note_id,omitempty"`
	Archived            bool                    `json:"archived"`
	Scripts             []store.ProjectScript   `json:"scripts"`
	DefaultEnvVars      []store.EnvVar          `json:"default_env_vars,omitempty"`
	HasSecrets          bool                    `json:"has_secrets,omitempty"`
	CreatedAt           time.Time               `json:"created_at"`
}

type projectMilestonePayload struct {
	ProjectID     string     `json:"project_id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	DueAt         *time.Time `json:"due_at,omitempty"`
	Done          bool       `json:"done"`
	RemindMinutes int        `json:"remind_minutes"`
	SortOrder     int        `json:"sort_order"`
	CreatedAt     time.Time  `json:"created_at"`
}

type projectTaskPayload struct {
	ProjectID      string     `json:"project_id"`
	MilestoneID    string     `json:"milestone_id,omitempty"`
	Number         int        `json:"number"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Status         string     `json:"status"`
	Priority       int        `json:"priority"`
	DueAt          *time.Time `json:"due_at,omitempty"`
	AllDay         bool       `json:"all_day"`
	RemindMinutes  int        `json:"remind_minutes"`
	SortOrder      int        `json:"sort_order"`
	ClosedByCommit string     `json:"closed_by_commit,omitempty"`
	DoneAt         *time.Time `json:"done_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func toGitAccountPayload(a store.GitAccount, includeCreds bool) gitAccountPayload {
	p := gitAccountPayload{
		Name:            a.Name,
		Provider:        a.Provider,
		BaseURL:         a.BaseURL,
		Username:        a.Username,
		DefaultProtocol: a.DefaultProtocol,
		SSHKeyID:        a.SSHKeyID,
		ViaProxy:        a.ViaProxy,
		CreatedAt:       a.CreatedAt.UTC().Truncate(time.Second),
	}
	if includeCreds {
		p.Token = a.Token
		p.HasSecrets = true
	}
	return p
}

func toProjectPayload(r store.ProjectSyncRow, includeCreds bool) projectPayload {
	mappings := r.ArtifactMappings
	if mappings == nil {
		mappings = []store.ArtifactMapping{}
	}
	ignores := r.IgnorePatterns
	if ignores == nil {
		ignores = []string{}
	}
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	scripts := r.Scripts
	if scripts == nil {
		scripts = []store.ProjectScript{}
	}
	p := projectPayload{
		Name:                r.Name,
		Slug:                r.Slug,
		ServiceType:         r.ServiceType,
		Description:         r.Description,
		BuildCommand:        r.BuildCommand,
		ArtifactMappings:    mappings,
		IgnorePatterns:      ignores,
		DefaultRemoteDir:    r.DefaultRemoteDir,
		DefaultExecStart:    r.DefaultExecStart,
		PostExtractCmd:      r.PostExtractCmd,
		KeepReleases:        r.KeepReleases,
		DefaultDockerConfig: r.DefaultDockerConfig,
		Kind:                r.Kind,
		RepoRemote:          r.RepoRemote,
		GithubRepo:          r.GithubRepo,
		DefaultBranch:       r.DefaultBranch,
		GitAccountID:        r.GitAccountID,
		Tags:                tags,
		NoteID:              r.NoteID,
		Archived:            r.Archived,
		Scripts:             scripts,
		CreatedAt:           r.CreatedAt.UTC().Truncate(time.Second),
	}
	if includeCreds {
		p.DefaultEnvVars = r.DefaultEnvVars
		p.HasSecrets = true
	}
	return p
}

func fromProjectPayload(id string, p projectPayload) store.ProjectSyncRow {
	return store.ProjectSyncRow{
		ID:                  id,
		Name:                p.Name,
		Slug:                p.Slug,
		ServiceType:         p.ServiceType,
		Description:         p.Description,
		BuildCommand:        p.BuildCommand,
		ArtifactMappings:    p.ArtifactMappings,
		IgnorePatterns:      p.IgnorePatterns,
		DefaultRemoteDir:    p.DefaultRemoteDir,
		DefaultExecStart:    p.DefaultExecStart,
		PostExtractCmd:      p.PostExtractCmd,
		KeepReleases:        p.KeepReleases,
		DefaultEnvVars:      p.DefaultEnvVars,
		DefaultDockerConfig: p.DefaultDockerConfig,
		Kind:                p.Kind,
		RepoRemote:          p.RepoRemote,
		GithubRepo:          p.GithubRepo,
		DefaultBranch:       p.DefaultBranch,
		GitAccountID:        p.GitAccountID,
		Tags:                p.Tags,
		NoteID:              p.NoteID,
		Archived:            p.Archived,
		Scripts:             p.Scripts,
		CreatedAt:           p.CreatedAt,
	}
}

func toMilestonePayload(m store.Milestone) projectMilestonePayload {
	return projectMilestonePayload{
		ProjectID:     m.ProjectID,
		Title:         m.Title,
		Description:   m.Description,
		DueAt:         truncTimePtr(m.DueAt),
		Done:          m.Done,
		RemindMinutes: m.RemindMinutes,
		SortOrder:     m.SortOrder,
		CreatedAt:     m.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toTaskPayload(t store.Task) projectTaskPayload {
	return projectTaskPayload{
		ProjectID:      t.ProjectID,
		MilestoneID:    t.MilestoneID,
		Number:         t.Number,
		Title:          t.Title,
		Description:    t.Description,
		Status:         t.Status,
		Priority:       t.Priority,
		DueAt:          truncTimePtr(t.DueAt),
		AllDay:         t.AllDay,
		RemindMinutes:  t.RemindMinutes,
		SortOrder:      t.SortOrder,
		ClosedByCommit: t.ClosedByCommit,
		DoneAt:         truncTimePtr(t.DoneAt),
		CreatedAt:      t.CreatedAt.UTC().Truncate(time.Second),
	}
}

func (a *ProjectsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	// 1. Git accounts first (referenced by projects.git_account_id).
	accounts, err := a.st.ListGitAccounts()
	if err != nil {
		return nil, err
	}
	for _, acc := range accounts {
		p := toGitAccountPayload(acc, opts.IncludeCredentials)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "git_account",
			EntityID:   acc.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 2. Projects (referenced by milestones & tasks).
	projects, err := a.st.ListProjectsForSync()
	if err != nil {
		return nil, err
	}
	for _, proj := range projects {
		p := toProjectPayload(proj, opts.IncludeCredentials)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "project",
			EntityID:   proj.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 3. Project milestones (referenced by tasks.milestone_id).
	milestones, err := a.st.ListMilestones("")
	if err != nil {
		return nil, err
	}
	for _, m := range milestones {
		p := toMilestonePayload(m)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "milestone",
			EntityID:   m.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 4. Project tasks.
	tasks, err := a.st.ListTasks(store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	for _, tk := range tasks {
		p := toTaskPayload(tk)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "task",
			EntityID:   tk.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	return out, nil
}

func (a *ProjectsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	all, err := a.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].EntityType == entityType && all[i].EntityID == entityID {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (a *ProjectsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "git_account":
		var p gitAccountPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModProjects, EntityType: "git_account", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				accs, err := a.st.ListGitAccounts()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, acc := range accs {
					if acc.ID == rec.EntityID {
						lp := toGitAccountPayload(acc, opts.IncludeCredentials)
						raw, h := marshalAndHash(lp)
						return true, h, raw, lp.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertGitAccount(store.GitAccount{
					ID: rec.EntityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
					Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
					SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
				}, opts.IncludeCredentials && p.HasSecrets)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteGitAccount(rec.EntityID) },
		})

	case "project":
		var p projectPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModProjects, EntityType: "project", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				projs, err := a.st.ListProjectsForSync()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, proj := range projs {
					if proj.ID == rec.EntityID {
						lp := toProjectPayload(proj, opts.IncludeCredentials)
						raw, h := marshalAndHash(lp)
						return true, h, raw, lp.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				_, err := a.st.SyncUpsertProject(fromProjectPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteProject(rec.EntityID) },
		})

	case "milestone":
		var p projectMilestonePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModProjects, EntityType: "milestone", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				list, err := a.st.ListMilestones("")
				if err != nil {
					return false, "", nil, "", err
				}
				for _, m := range list {
					if m.ID == rec.EntityID {
						lp := toMilestonePayload(m)
						raw, h := marshalAndHash(lp)
						return true, h, raw, lp.Title, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertMilestone(store.Milestone{
					ID: rec.EntityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
					DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
					CreatedAt: p.CreatedAt,
				})
				if errors.Is(err, store.ErrNotFound) {
					return false, nil
				}
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteMilestone(rec.EntityID) },
		})

	case "task":
		var p projectTaskPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModProjects, EntityType: "task", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				tasks, err := a.st.ListTasks(store.TaskFilter{})
				if err != nil {
					return false, "", nil, "", err
				}
				for _, tk := range tasks {
					if tk.ID == rec.EntityID {
						lp := toTaskPayload(tk)
						raw, h := marshalAndHash(lp)
						return true, h, raw, lp.Title, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				_, err := a.st.SyncUpsertTask(store.Task{
					ID: rec.EntityID, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number,
					Title: p.Title, Description: p.Description, Status: p.Status, Priority: p.Priority,
					DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
					ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
				})
				if errors.Is(err, store.ErrNotFound) {
					return false, nil
				}
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteTask(rec.EntityID) },
		})
	}

	return syncer.ApplyResult{Applied: false}, nil
}

func (a *ProjectsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "git_account":
		if deleted {
			if err := a.st.SyncDeleteGitAccount(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(store.SyncModProjects, "git_account", entityID, true)
			return nil
		}
		var p gitAccountPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertGitAccount(store.GitAccount{
			ID: entityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
			Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
			SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModProjects, "git_account", entityID, false)
		return nil

	case "project":
		if deleted {
			if err := a.st.SyncDeleteProject(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(store.SyncModProjects, "project", entityID, true)
			return nil
		}
		var p projectPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertProject(fromProjectPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModProjects, "project", entityID, false)
		return nil

	case "milestone":
		if deleted {
			if err := a.st.SyncDeleteMilestone(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(store.SyncModProjects, "milestone", entityID, true)
			return nil
		}
		var p projectMilestonePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertMilestone(store.Milestone{
			ID: entityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
			DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModProjects, "milestone", entityID, false)
		return nil

	case "task":
		if deleted {
			if err := a.st.SyncDeleteTask(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(store.SyncModProjects, "task", entityID, true)
			return nil
		}
		var p projectTaskPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertTask(store.Task{
			ID: entityID, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number,
			Title: p.Title, Description: p.Description, Status: p.Status, Priority: p.Priority,
			DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModProjects, "task", entityID, false)
		return nil
	}
	return nil
}

func (a *ProjectsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult

	// Pass 1: git_accounts
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "git_account" {
			continue
		}
		var p gitAccountPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertGitAccount(store.GitAccount{
			ID: rec.EntityID, Name: p.Name, Provider: p.Provider, BaseURL: p.BaseURL,
			Username: p.Username, Token: p.Token, DefaultProtocol: p.DefaultProtocol,
			SSHKeyID: p.SSHKeyID, ViaProxy: p.ViaProxy, CreatedAt: p.CreatedAt,
		}, opts.IncludeCredentials && p.HasSecrets); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	// Pass 2: projects
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "project" {
			continue
		}
		var p projectPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if _, err := a.st.SyncUpsertProject(fromProjectPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	// Pass 3: milestones
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "milestone" {
			continue
		}
		var p projectMilestonePayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertMilestone(store.Milestone{
			ID: rec.EntityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
			DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			CreatedAt: p.CreatedAt,
		}); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	// Pass 4: tasks
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "task" {
			continue
		}
		var p projectTaskPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if _, err := a.st.SyncUpsertTask(store.Task{
			ID: rec.EntityID, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number,
			Title: p.Title, Description: p.Description, Status: p.Status, Priority: p.Priority,
			DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
		}); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	return res, nil
}
