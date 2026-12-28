package projects

import (
	"context"
	"encoding/json"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// ProjectsAdapter syncs portable projects config (with custom scripts),
// projects_milestones, projects_tasks, and optional host-bridged deployments across devices.
//   - Remote git_accounts live in PreferencesAdapter; legacy git_account records are ignored.
//   - Machine-local fields (`local_dir`, `git_cache_json`, `reminded_at`, `projects_task_commits`) are excluded.
//   - Sensitive credentials (`default_env_vars`, `scripts[].env`) are gated by `opts.IncludeCredentials`.
type ProjectsAdapter struct {
	st *Store
}

func NewProjectsAdapter(st *Store) *ProjectsAdapter {
	return &ProjectsAdapter{st: st}
}

func (a *ProjectsAdapter) Module() string { return SyncModProjects }

type projectPayload struct {
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"`
	Description         string            `json:"description"`
	BuildCommand        string            `json:"build_command"`
	ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string          `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule  `json:"shared_paths,omitempty"`
	DefaultRemoteDir    string            `json:"default_remote_dir"`
	DefaultExecStart    string            `json:"default_exec_start"`
	PostExtractCmd      string            `json:"post_extract_cmd"`
	KeepReleases        int               `json:"keep_releases"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
	Kind                string            `json:"kind"`
	RepoRemote          string            `json:"repo_remote"`
	GithubRepo          string            `json:"github_repo"`
	DefaultBranch       string            `json:"default_branch"`
	GitAccountID        string            `json:"git_account_id,omitempty"`
	Tags                []string          `json:"tags"`
	NoteID              string            `json:"note_id,omitempty"`
	Archived            bool              `json:"archived"`
	Pinned              bool              `json:"pinned,omitempty"`
	Links               []ProjectLink     `json:"links,omitempty"`
	Scripts             []ProjectScript   `json:"scripts"`
	DefaultEnvVars      []EnvVar          `json:"default_env_vars,omitempty"`
	HasSecrets          bool              `json:"has_secrets,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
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

func toProjectPayload(r ProjectSyncRow, includeCreds bool) projectPayload {
	mappings := r.ArtifactMappings
	if mappings == nil {
		mappings = []ArtifactMapping{}
	}
	ignores := r.IgnorePatterns
	if ignores == nil {
		ignores = []string{}
	}
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	scripts := make([]ProjectScript, len(r.Scripts))
	for i, sc := range r.Scripts {
		scripts[i] = sc
		if !includeCreds {
			scripts[i].Env = nil
		}
	}
	p := projectPayload{
		Name:                r.Name,
		Slug:                r.Slug,
		ServiceType:         r.ServiceType,
		Description:         r.Description,
		BuildCommand:        r.BuildCommand,
		ArtifactMappings:    mappings,
		IgnorePatterns:      ignores,
		SharedPaths:         NormalizeSharedPaths(r.SharedPaths),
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
		Pinned:              r.Pinned,
		Links:               r.Links,
		Scripts:             scripts,
		CreatedAt:           r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(p.SharedPaths) == 0 {
		p.SharedPaths = nil
	}
	if len(p.Links) == 0 {
		p.Links = nil
	}
	if includeCreds {
		p.DefaultEnvVars = r.DefaultEnvVars
		p.HasSecrets = true
	}
	return p
}

func fromProjectPayload(id string, p projectPayload) ProjectSyncRow {
	return ProjectSyncRow{
		ID:                  id,
		Name:                p.Name,
		Slug:                p.Slug,
		ServiceType:         p.ServiceType,
		Description:         p.Description,
		BuildCommand:        p.BuildCommand,
		ArtifactMappings:    p.ArtifactMappings,
		IgnorePatterns:      p.IgnorePatterns,
		SharedPaths:         p.SharedPaths,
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
		Pinned:              p.Pinned,
		Links:               p.Links,
		Scripts:             p.Scripts,
		CreatedAt:           p.CreatedAt,
	}
}

func toMilestonePayload(m Milestone) projectMilestonePayload {
	return projectMilestonePayload{
		ProjectID:     m.ProjectID,
		Title:         m.Title,
		Description:   m.Description,
		DueAt:         syncer.TruncTimePtr(m.DueAt),
		Done:          m.Done,
		RemindMinutes: m.RemindMinutes,
		SortOrder:     m.SortOrder,
		CreatedAt:     m.CreatedAt.UTC().Truncate(time.Second),
	}
}

func toTaskPayload(t Task) projectTaskPayload {
	return projectTaskPayload{
		ProjectID:      t.ProjectID,
		MilestoneID:    t.MilestoneID,
		Number:         t.Number,
		Title:          t.Title,
		Description:    t.Description,
		Status:         t.Status,
		Priority:       t.Priority,
		DueAt:          syncer.TruncTimePtr(t.DueAt),
		AllDay:         t.AllDay,
		RemindMinutes:  t.RemindMinutes,
		SortOrder:      t.SortOrder,
		ClosedByCommit: t.ClosedByCommit,
		DoneAt:         syncer.TruncTimePtr(t.DoneAt),
		CreatedAt:      t.CreatedAt.UTC().Truncate(time.Second),
	}
}

func (a *ProjectsAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	projs, err := a.st.ListProjectsForSync()
	if err != nil {
		return nil, err
	}
	for _, proj := range projs {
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

	if a.st.hooks.DeploymentSync != nil {
		depRecs, err := a.st.hooks.DeploymentSync.ExportAll(ctx, opts)
		if err != nil {
			return nil, err
		}
		out = append(out, depRecs...)
	}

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

	tasks, err := a.st.ListTasks(TaskFilter{})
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
	if entityType == "deployment" && a.st.hooks.DeploymentSync != nil {
		return a.st.hooks.DeploymentSync.ExportEntity(ctx, entityID, opts)
	}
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

func (a *ProjectsAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "project":
		var p projectPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModProjects, EntityType: "project", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				projs, err := a.st.ListProjectsForSync()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, proj := range projs {
					if proj.ID == rec.EntityID {
						lp := toProjectPayload(proj, opts.IncludeCredentials)
						raw, h := syncer.MarshalAndHash(lp)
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

	case "deployment":
		if a.st.hooks.DeploymentSync == nil {
			return syncer.ApplyResult{Applied: false}, nil
		}
		return a.st.hooks.DeploymentSync.ApplyRemote(ctx, rec, base, opts)

	case "milestone":
		var p projectMilestonePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModProjects, EntityType: "milestone", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				list, err := a.st.ListMilestones("")
				if err != nil {
					return false, "", nil, "", err
				}
				for _, m := range list {
					if m.ID == rec.EntityID {
						lp := toMilestonePayload(m)
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, lp.Title, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				if _, err := a.st.GetProject(p.ProjectID); err != nil {
					return false, nil
				}
				err := a.st.SyncUpsertMilestone(Milestone{
					ID: rec.EntityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
					DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
					CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal:        func() error { return a.st.SyncDeleteMilestone(rec.EntityID) },
			DeferWhenUnapplied: true,
		})

	case "task":
		var p projectTaskPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModProjects, EntityType: "task", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				tasks, err := a.st.ListTasks(TaskFilter{})
				if err != nil {
					return false, "", nil, "", err
				}
				for _, tk := range tasks {
					if tk.ID == rec.EntityID {
						lp := toTaskPayload(tk)
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, lp.Title, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				if _, err := a.st.GetProject(p.ProjectID); err != nil {
					return false, nil
				}
				_, err := a.st.SyncUpsertTask(Task{
					ID: rec.EntityID, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number,
					Title: p.Title, Description: p.Description, Status: p.Status, Priority: p.Priority,
					DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
					ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal:        func() error { return a.st.SyncDeleteTask(rec.EntityID) },
			DeferWhenUnapplied: true,
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

var _ syncer.ConflictResolver = (*ProjectsAdapter)(nil)

func (a *ProjectsAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "project":
		if deleted {
			if err := a.st.SyncDeleteProject(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(SyncModProjects, "project", entityID, true)
			return nil
		}
		var p projectPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertProject(fromProjectPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModProjects, "project", entityID, false)
		return nil

	case "deployment":
		if a.st.hooks.DeploymentSync != nil {
			return a.st.hooks.DeploymentSync.ResolveConflict(ctx, entityID, deleted, payload, opts)
		}
		return nil

	case "milestone":
		if deleted {
			if err := a.st.SyncDeleteMilestone(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(SyncModProjects, "milestone", entityID, true)
			return nil
		}
		var p projectMilestonePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertMilestone(Milestone{
			ID: entityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
			DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModProjects, "milestone", entityID, false)
		return nil

	case "task":
		if deleted {
			if err := a.st.SyncDeleteTask(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(SyncModProjects, "task", entityID, true)
			return nil
		}
		var p projectTaskPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertTask(Task{
			ID: entityID, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number,
			Title: p.Title, Description: p.Description, Status: p.Status, Priority: p.Priority,
			DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModProjects, "task", entityID, false)
		return nil
	}
	return nil
}

func (a *ProjectsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult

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

	if a.st.hooks.DeploymentSync != nil {
		var depRecs []syncer.ChangeRecord
		for _, rec := range records {
			if !rec.Deleted && rec.EntityType == "deployment" {
				depRecs = append(depRecs, rec)
			}
		}
		if len(depRecs) > 0 {
			n, _ := a.st.hooks.DeploymentSync.RestoreSnapshot(ctx, depRecs, opts)
			res.Restored += n
			res.Skipped += len(depRecs) - n
		}
	}

	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "milestone" {
			continue
		}
		var p projectMilestonePayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertMilestone(Milestone{
			ID: rec.EntityID, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
			DueAt: p.DueAt, Done: p.Done, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
			CreatedAt: p.CreatedAt,
		}); err == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "task" {
			continue
		}
		var p projectTaskPayload
		if json.Unmarshal(rec.Payload, &p) != nil {
			res.Skipped++
			continue
		}
		if _, err := a.st.SyncUpsertTask(Task{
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
