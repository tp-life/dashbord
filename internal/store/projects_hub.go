package store

import (
	"encoding/json"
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
	Kind          *string   `json:"kind,omitempty"`
	LocalDir      *string   `json:"local_dir,omitempty"`
	RepoRemote    *string   `json:"repo_remote,omitempty"`
	GithubRepo    *string   `json:"github_repo,omitempty"`
	DefaultBranch *string   `json:"default_branch,omitempty"`
	GitAccountID  *string   `json:"git_account_id,omitempty"`
	Tags          *[]string `json:"tags,omitempty"`
	NoteID        *string   `json:"note_id,omitempty"`
	Archived      *bool     `json:"archived,omitempty"`
	Description   *string   `json:"description,omitempty"`
	Name          *string   `json:"name,omitempty"`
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
	if m.Description != nil {
		add("description", *m.Description)
	}
	if m.Name != nil && strings.TrimSpace(*m.Name) != "" {
		add("name", strings.TrimSpace(*m.Name))
	}
	if len(sets) == 0 {
		return s.GetProject(id)
	}
	add("updated_at", time.Now().UTC())
	args = append(args, id)
	if _, err := s.db.Exec(`UPDATE projects SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
		return nil, err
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
	_, err := s.db.Exec(`UPDATE projects SET git_cache_json=? WHERE id=?`, raw, id)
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
	_, err = s.db.Exec(`UPDATE projects SET local_dir=?, service_type=?, build_command=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(localDir), st, bc, time.Now().UTC(), id)
	if err != nil {
		return nil, err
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
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM projects WHERE slug=?`, cand).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return cand, nil
		}
		cand = base + "-" + strconv.Itoa(i)
	}
}
