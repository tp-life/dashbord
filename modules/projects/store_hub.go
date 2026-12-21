package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	ProjectKindDeploy = "deploy"
	ProjectKindCode   = "code"
)

// GitSnapshot is the last known repository state of a project, refreshed in the background so
// the project list never has to run git on every request.
type GitSnapshot struct {
	IsRepo     bool      `json:"is_repo"`
	Branch     string    `json:"branch"`
	Detached   bool      `json:"detached,omitempty"`
	Upstream   string    `json:"upstream,omitempty"`
	Ahead      int       `json:"ahead"`
	Behind     int       `json:"behind"`
	Changed    int       `json:"changed"`   // tracked files with staged or unstaged changes
	Untracked  int       `json:"untracked"` // untracked files
	Conflicted int       `json:"conflicted,omitempty"`
	HeadSHA    string    `json:"head_sha,omitempty"`
	HeadMsg    string    `json:"head_msg,omitempty"`
	HeadAuthor string    `json:"head_author,omitempty"`
	HeadAt     time.Time `json:"head_at,omitempty"`
	// DirtySince is when the working tree was first seen dirty (zero while clean).
	DirtySince time.Time `json:"dirty_since,omitempty"`
	Error      string    `json:"error,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

// Dirty reports whether the working tree has uncommitted changes.
func (g *GitSnapshot) Dirty() bool { return g != nil && (g.Changed+g.Untracked+g.Conflicted) > 0 }

// ProjectMeta is the editable project-hub metadata. Nil fields are left unchanged.
type ProjectMeta struct {
	Kind          *string        `json:"kind,omitempty"`
	LocalDir      *string        `json:"local_dir,omitempty"`
	RepoRemote    *string        `json:"repo_remote,omitempty"`
	GithubRepo    *string        `json:"github_repo,omitempty"`
	DefaultBranch *string        `json:"default_branch,omitempty"`
	GitAccountID  *string        `json:"git_account_id,omitempty"`
	Tags          *[]string      `json:"tags,omitempty"`
	NoteID        *string        `json:"note_id,omitempty"`
	Archived      *bool          `json:"archived,omitempty"`
	Pinned        *bool          `json:"pinned,omitempty"`
	Links         *[]ProjectLink `json:"links,omitempty"`
	Description   *string        `json:"description,omitempty"`
	Name          *string        `json:"name,omitempty"`
}

func normalizeProjectLinks(in []ProjectLink) []ProjectLink {
	out := make([]ProjectLink, 0, len(in))
	for _, l := range in {
		u := strings.TrimSpace(l.URL)
		if u == "" {
			continue
		}
		lower := strings.ToLower(u)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			u = "https://" + u
		}
		label := strings.TrimSpace(l.Label)
		if label == "" {
			label = u
		}
		out = append(out, ProjectLink{Label: label, URL: u})
	}
	return out
}

// UpdateProjectMeta applies the non-nil fields of m.
func (s *Store) UpdateProjectMeta(id string, m ProjectMeta) (*Project, error) {
	if _, err := s.GetProject(id); err != nil {
		return nil, err
	}
	sets := []string{}
	args := []any{}
	add := func(col string, v any) {
		sets = append(sets, col+"=?")
		args = append(args, v)
	}
	if m.Kind != nil {
		k := *m.Kind
		if k != ProjectKindCode {
			k = ProjectKindDeploy
		}
		add("kind", k)
	}
	if m.LocalDir != nil {
		add("local_dir", strings.TrimSpace(*m.LocalDir))
	}
	if m.RepoRemote != nil {
		add("repo_remote", strings.TrimSpace(*m.RepoRemote))
	}
	if m.GithubRepo != nil {
		add("github_repo", strings.Trim(strings.TrimSpace(*m.GithubRepo), "/"))
	}
	if m.DefaultBranch != nil {
		add("default_branch", strings.TrimSpace(*m.DefaultBranch))
	}
	if m.GitAccountID != nil {
		add("git_account_id", strings.TrimSpace(*m.GitAccountID))
	}
	if m.Tags != nil {
		tags := make([]string, 0, len(*m.Tags))
		seen := map[string]bool{}
		for _, t := range *m.Tags {
			t = strings.TrimSpace(t)
			if t != "" && !seen[t] {
				seen[t] = true
				tags = append(tags, t)
			}
		}
		raw, _ := json.Marshal(tags)
		add("tags_json", string(raw))
	}
	if m.NoteID != nil {
		add("note_id", strings.TrimSpace(*m.NoteID))
	}
	if m.Archived != nil {
		add("archived", *m.Archived)
	}
	if m.Pinned != nil {
		add("pinned", boolToInt(*m.Pinned))
	}
	if m.Links != nil {
		links := normalizeProjectLinks(*m.Links)
		raw, _ := json.Marshal(links)
		add("links_json", string(raw))
	}
	if m.Description != nil {
		add("description", *m.Description)
	}
	if m.Name != nil && strings.TrimSpace(*m.Name) != "" {
		add("name", strings.TrimSpace(*m.Name))
	}
	if len(sets) == 0 {
		return s.GetProject(id)
	}
	syncFieldChanged := m.Kind != nil || m.RepoRemote != nil || m.GithubRepo != nil ||
		m.DefaultBranch != nil || m.GitAccountID != nil || m.Tags != nil ||
		m.NoteID != nil || m.Archived != nil || m.Pinned != nil || m.Links != nil || m.Description != nil ||
		(m.Name != nil && strings.TrimSpace(*m.Name) != "")
	add("updated_at", time.Now().UTC())
	args = append(args, id)
	if _, err := s.db.Exec(`UPDATE projects_items SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
		return nil, err
	}
	if syncFieldChanged {
		s.RecordSyncChange(SyncModProjects, "project", id, false)
	}
	return s.GetProject(id)
}

// SetProjectGit stores the latest repository snapshot without touching updated_at.
func (s *Store) SetProjectGit(id string, g *GitSnapshot) error {
	raw := "{}"
	if g != nil {
		b, err := json.Marshal(g)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := s.db.Exec(`UPDATE projects_items SET git_cache_json=? WHERE id=?`, raw, id)
	return err
}

// BindProjectLocal sets a project's local directory and optionally fills service_type/build_command
// when the project does not have a custom deploy build command yet.
func (s *Store) BindProjectLocal(id, localDir, serviceType, buildCommand string) (*Project, error) {
	cur, err := s.GetProject(id)
	if err != nil {
		return nil, err
	}
	st := cur.ServiceType
	bc := cur.BuildCommand
	if cur.Kind == ProjectKindCode && strings.TrimSpace(bc) == "" {
		if strings.TrimSpace(serviceType) != "" {
			st = serviceType
		}
		if strings.TrimSpace(buildCommand) != "" {
			bc = buildCommand
		}
	}
	_, err = s.db.Exec(`UPDATE projects_items SET local_dir=?, service_type=?, build_command=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(localDir), st, bc, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	if st != cur.ServiceType || bc != cur.BuildCommand {
		s.RecordSyncChange(SyncModProjects, "project", id, false)
	}
	return s.GetProject(id)
}

// ListDeployProjects lists the projects shown by the remote-deploy module (code-only projects excluded).
func (s *Store) ListDeployProjects() ([]Project, error) {
	all, err := s.ListProjects()
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(all))
	for _, p := range all {
		if p.Kind != ProjectKindCode {
			out = append(out, p)
		}
	}
	return out, nil
}

// UniqueProjectSlug returns slug (normalized from name when empty), suffixed until it is unused.
func (s *Store) UniqueProjectSlug(slug, name string) (string, error) {
	base := normalizeSlug(slug, name)
	cand := base
	for i := 2; ; i++ {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE slug=?`, cand).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return cand, nil
		}
		cand = base + "-" + strconv.Itoa(i)
	}
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// ProjectSyncRow holds all portable project configuration (excluding machine-local local_dir and git_cache_json).
type ProjectSyncRow struct {
	ID                  string            `json:"id"`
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
	DefaultEnvVars      []EnvVar          `json:"default_env_vars,omitempty"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
	Kind                string            `json:"kind"`
	RepoRemote          string            `json:"repo_remote"`
	GithubRepo          string            `json:"github_repo"`
	DefaultBranch       string            `json:"default_branch"`
	GitAccountID        string            `json:"git_account_id"`
	Tags                []string          `json:"tags"`
	NoteID              string            `json:"note_id"`
	Archived            bool              `json:"archived"`
	Pinned              bool              `json:"pinned"`
	Links               []ProjectLink     `json:"links"`
	Scripts             []ProjectScript   `json:"scripts"`
	CreatedAt           time.Time         `json:"created_at"`
}

const projectSyncCols = `id, name, slug, service_type, description, build_command,
	artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
	post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at,
	kind, repo_remote, github_repo, default_branch, git_account_id, tags_json, note_id, archived, pinned, links_json, scripts_json`

func (s *Store) scanProjectSyncRow(sc scanner) (*ProjectSyncRow, error) {
	var r ProjectSyncRow
	var mappingsJSON, ignoresJSON, sharedPathsJSON, envJSON, dockerJSON, tagsJSON, linksJSON, scriptsJSON string
	err := sc.Scan(
		&r.ID, &r.Name, &r.Slug, &r.ServiceType, &r.Description, &r.BuildCommand,
		&mappingsJSON, &ignoresJSON, &sharedPathsJSON, &r.DefaultRemoteDir, &r.DefaultExecStart,
		&r.PostExtractCmd, &r.KeepReleases, &envJSON, &dockerJSON, &r.CreatedAt,
		&r.Kind, &r.RepoRemote, &r.GithubRepo, &r.DefaultBranch, &r.GitAccountID, &tagsJSON, &r.NoteID, &r.Archived, &r.Pinned, &linksJSON, &scriptsJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(mappingsJSON), &r.ArtifactMappings)
	_ = json.Unmarshal([]byte(ignoresJSON), &r.IgnorePatterns)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &r.SharedPaths)
	s.unmarshalProtectedJSON(envJSON, &r.DefaultEnvVars)
	_ = json.Unmarshal([]byte(dockerJSON), &r.DefaultDockerConfig)
	_ = json.Unmarshal([]byte(tagsJSON), &r.Tags)
	_ = json.Unmarshal([]byte(linksJSON), &r.Links)
	s.unmarshalProtectedJSON(scriptsJSON, &r.Scripts)
	if r.ArtifactMappings == nil {
		r.ArtifactMappings = []ArtifactMapping{}
	}
	if r.IgnorePatterns == nil {
		r.IgnorePatterns = []string{}
	}
	r.SharedPaths = NormalizeSharedPaths(r.SharedPaths)
	if r.DefaultEnvVars == nil {
		r.DefaultEnvVars = []EnvVar{}
	}
	if r.Tags == nil {
		r.Tags = []string{}
	}
	if r.Links == nil {
		r.Links = []ProjectLink{}
	}
	if r.Scripts == nil {
		r.Scripts = []ProjectScript{}
	}
	normalizeDockerConfig(&r.DefaultDockerConfig)
	return &r, nil
}

// ListProjectsForSync returns every project with portable fields including custom scripts (excluding local_dir/git_cache).
func (s *Store) ListProjectsForSync() ([]ProjectSyncRow, error) {
	rows, err := s.db.Query(`SELECT ` + projectSyncCols + ` FROM projects_items ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectSyncRow, 0)
	for rows.Next() {
		r, err := s.scanProjectSyncRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetProjectForSync returns one project's portable sync row.
func (s *Store) GetProjectForSync(id string) (*ProjectSyncRow, error) {
	return s.scanProjectSyncRow(s.db.QueryRow(`SELECT `+projectSyncCols+` FROM projects_items WHERE id=?`, id))
}

// SyncUpsertProject inserts or updates a project from sync/restore without emitting to outbox.
// - Machine-local `local_dir` and `git_cache_json` are NEVER overwritten (new synced projects start with local_dir="").
// - Sensitive `default_env_vars` are only overwritten when includeSecrets is true; otherwise existing local env vars are preserved.
// - If another project already occupies r.Slug, r.Slug is deterministically disambiguated and slugAdjusted=true is returned.
func (s *Store) SyncUpsertProject(r ProjectSyncRow, includeSecrets bool) (slugAdjusted bool, err error) {
	existing, _ := s.GetProjectForSync(r.ID)
	slug := normalizeSlug(r.Slug, r.Name)

	var conflictID string
	if err := s.db.QueryRow(`SELECT id FROM projects_items WHERE slug=? AND id<>?`, slug, r.ID).Scan(&conflictID); err == nil && conflictID != "" {
		short := r.ID
		if len(short) > 6 {
			short = short[:6]
		}
		cand := slug + "-" + strings.ToLower(short)
		var again string
		if s.db.QueryRow(`SELECT id FROM projects_items WHERE slug=? AND id<>?`, cand, r.ID).Scan(&again) == nil && again != "" {
			if uniq, uerr := s.UniqueProjectSlug(slug, r.Name); uerr == nil {
				cand = uniq
			}
		}
		slug = cand
		slugAdjusted = true
	}

	if r.ServiceType == "" {
		r.ServiceType = "binary"
	}
	if r.KeepReleases <= 0 {
		r.KeepReleases = 5
	}
	if r.Kind != ProjectKindCode {
		r.Kind = ProjectKindDeploy
	}
	if r.ArtifactMappings == nil {
		r.ArtifactMappings = []ArtifactMapping{}
	}
	if r.IgnorePatterns == nil {
		r.IgnorePatterns = []string{}
	}
	r.SharedPaths = NormalizeSharedPaths(r.SharedPaths)
	if r.Tags == nil {
		r.Tags = []string{}
	}
	r.Links = normalizeProjectLinks(r.Links)
	if r.Scripts == nil {
		r.Scripts = []ProjectScript{}
	}
	normalizeDockerConfig(&r.DefaultDockerConfig)

	envVars := r.DefaultEnvVars
	scripts := make([]ProjectScript, len(r.Scripts))
	copy(scripts, r.Scripts)
	if !includeSecrets {
		if existing != nil {
			envVars = existing.DefaultEnvVars
			localScriptEnv := map[string][]EnvVar{}
			for _, es := range existing.Scripts {
				if len(es.Env) > 0 {
					localScriptEnv[es.Name] = es.Env
				}
			}
			for i := range scripts {
				scripts[i].Env = localScriptEnv[scripts[i].Name]
			}
		} else {
			envVars = []EnvVar{}
			for i := range scripts {
				scripts[i].Env = nil
			}
		}
	}
	if envVars == nil {
		envVars = []EnvVar{}
	}

	mappingsJSON, _ := json.Marshal(r.ArtifactMappings)
	ignoresJSON, _ := json.Marshal(r.IgnorePatterns)
	sharedPathsJSON, _ := json.Marshal(r.SharedPaths)
	envEnc, err := s.marshalEncryptedJSON(envVars)
	if err != nil {
		return false, err
	}
	dockerJSON, _ := json.Marshal(r.DefaultDockerConfig)
	tagsJSON, _ := json.Marshal(r.Tags)
	linksJSON, _ := json.Marshal(r.Links)
	scriptsEnc, err := s.marshalEncryptedJSON(scripts)
	if err != nil {
		return false, err
	}

	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}

	_, err = s.db.Exec(`
		INSERT INTO projects_items (
			id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json,
			created_at, updated_at, kind, repo_remote, github_repo, default_branch,
			git_account_id, tags_json, note_id, archived, pinned, links_json, git_cache_json, scripts_json
		) VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, slug=excluded.slug, service_type=excluded.service_type,
			description=excluded.description, build_command=excluded.build_command,
			artifact_mappings_json=excluded.artifact_mappings_json, ignore_patterns_json=excluded.ignore_patterns_json,
			shared_paths_json=excluded.shared_paths_json,
			default_remote_dir=excluded.default_remote_dir, default_exec_start=excluded.default_exec_start,
			post_extract_cmd=excluded.post_extract_cmd, keep_releases=excluded.keep_releases,
			default_env_vars_json=excluded.default_env_vars_json, default_docker_config_json=excluded.default_docker_config_json,
			updated_at=excluded.updated_at, kind=excluded.kind, repo_remote=excluded.repo_remote,
			github_repo=excluded.github_repo, default_branch=excluded.default_branch,
			git_account_id=excluded.git_account_id, tags_json=excluded.tags_json,
			note_id=excluded.note_id, archived=excluded.archived, pinned=excluded.pinned,
			links_json=excluded.links_json, scripts_json=excluded.scripts_json
	`, r.ID, strings.TrimSpace(r.Name), slug, r.ServiceType, r.Description, r.BuildCommand,
		string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON), strings.TrimSpace(r.DefaultRemoteDir), r.DefaultExecStart,
		r.PostExtractCmd, r.KeepReleases, envEnc, string(dockerJSON),
		r.CreatedAt.UTC(), now, r.Kind, strings.TrimSpace(r.RepoRemote), strings.Trim(strings.TrimSpace(r.GithubRepo), "/"),
		strings.TrimSpace(r.DefaultBranch), strings.TrimSpace(r.GitAccountID), string(tagsJSON), strings.TrimSpace(r.NoteID),
		boolToInt(r.Archived), boolToInt(r.Pinned), string(linksJSON), scriptsEnc)
	return slugAdjusted, err
}

// SyncDeleteProject removes a project from sync without emitting to outbox, preserving local services (unlinked).
func (s *Store) SyncDeleteProject(id string) error {
	_, err := s.db.Exec(`DELETE FROM projects_items WHERE id=?`, id)
	if err == nil && s.hooks.OnProjectDeleted != nil {
		s.hooks.OnProjectDeleted(id, true)
	}
	return err
}

