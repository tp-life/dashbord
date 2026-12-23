package model

import "time"

// Project kinds: deploy projects carry build / release settings, code projects only a repository.
const (
	ProjectKindDeploy = "deploy"
	ProjectKindCode   = "code"
)

// ProjectLink is a labelled URL on a project.
type ProjectLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Project is a 项目 record. It is owned by the projects module (projects_items) and shared here
// because deploy builds and releases deploy-kind projects with the same definition.
type Project struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"`
	Description         string            `json:"description"`
	LocalDir            string            `json:"local_dir"`
	BuildCommand        string            `json:"build_command"`
	ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string          `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule  `json:"shared_paths"`
	DefaultRemoteDir    string            `json:"default_remote_dir"`
	DefaultExecStart    string            `json:"default_exec_start"`
	PostExtractCmd      string            `json:"post_extract_cmd"`
	KeepReleases        int               `json:"keep_releases"`
	DefaultEnvVars      []EnvVar          `json:"default_env_vars"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`

	Kind          string        `json:"kind"`
	RepoRemote    string        `json:"repo_remote"`
	GithubRepo    string        `json:"github_repo"`
	DefaultBranch string        `json:"default_branch"`
	GitAccountID  string        `json:"git_account_id"`
	Tags          []string      `json:"tags"`
	NoteID        string        `json:"note_id"`
	Archived      bool          `json:"archived"`
	Pinned        bool          `json:"pinned"`
	Links         []ProjectLink `json:"links"`
	Git           *GitSnapshot  `json:"git,omitempty"`
}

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
