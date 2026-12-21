package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const projectCols = `id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at,
			kind, repo_remote, github_repo, default_branch, git_account_id, tags_json, note_id, archived, pinned, links_json, git_cache_json`

func (s *Store) CreateProject(p Project) (*Project, error) {
	now := time.Now().UTC()
	p.ID = uuid.NewString()
	p.Slug = normalizeSlug(p.Slug, p.Name)
	if p.ServiceType == "" {
		p.ServiceType = "binary"
	}
	if p.DefaultRemoteDir == "" {
		p.DefaultRemoteDir = "/opt/dashbord/apps/" + p.Slug
	}
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{".git", "node_modules", ".venv", "__pycache__", ".DS_Store"}
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)
	if p.Kind != ProjectKindCode {
		p.Kind = ProjectKindDeploy
	}

	mappingsJSON, _ := json.Marshal(p.ArtifactMappings)
	ignoresJSON, _ := json.Marshal(p.IgnorePatterns)
	sharedPathsJSON, _ := json.Marshal(p.SharedPaths)
	envEnc, err := s.marshalEncryptedJSON(p.DefaultEnvVars)
	if err != nil {
		return nil, err
	}
	dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)

	_, err = s.db.Exec(`
		INSERT INTO projects_items (
			id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at, kind, git_account_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.ID, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
		strings.TrimSpace(p.LocalDir), p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
		strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
		envEnc, string(dockerJSON), now, now, p.Kind, strings.TrimSpace(p.GitAccountID))
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "project", p.ID, false)
	return s.GetProject(p.ID)
}

func (s *Store) UpdateProject(id string, p Project) (*Project, error) {
	if _, err := s.GetProject(id); err != nil {
		return nil, err
	}
	p.Slug = normalizeSlug(p.Slug, p.Name)
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)

	mappingsJSON, _ := json.Marshal(p.ArtifactMappings)
	ignoresJSON, _ := json.Marshal(p.IgnorePatterns)
	sharedPathsJSON, _ := json.Marshal(p.SharedPaths)
	envEnc, err := s.marshalEncryptedJSON(p.DefaultEnvVars)
	if err != nil {
		return nil, err
	}
	dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)
	now := time.Now().UTC()

	_, err = s.db.Exec(`
		UPDATE projects_items SET
			name=?, slug=?, service_type=?, description=?, local_dir=?, build_command=?,
			artifact_mappings_json=?, ignore_patterns_json=?, shared_paths_json=?, default_remote_dir=?, default_exec_start=?,
			post_extract_cmd=?, keep_releases=?, default_env_vars_json=?, default_docker_config_json=?, updated_at=?
		WHERE id=?
	`, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
		strings.TrimSpace(p.LocalDir), p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
		strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
		envEnc, string(dockerJSON), now, id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "project", id, false)
	return s.GetProject(id)
}

func (s *Store) DeleteProject(id string) error {
	var milestoneIDs, taskIDs []string
	if rows, err := s.db.Query(`SELECT id FROM projects_milestones WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var mid string
			if rows.Scan(&mid) == nil {
				milestoneIDs = append(milestoneIDs, mid)
			}
		}
		_ = rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id FROM projects_tasks WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var tid string
			if rows.Scan(&tid) == nil {
				taskIDs = append(taskIDs, tid)
			}
		}
		_ = rows.Close()
	}

	res, err := s.db.Exec(`DELETE FROM projects_items WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if s.hooks.OnProjectDeleted != nil {
		s.hooks.OnProjectDeleted(id, false)
	}
	s.RecordSyncChange(SyncModProjects, "project", id, true)
	for _, mid := range milestoneIDs {
		s.RecordSyncChange(SyncModProjects, "milestone", mid, true)
	}
	for _, tid := range taskIDs {
		s.RecordSyncChange(SyncModProjects, "task", tid, true)
	}
	return nil
}

func (s *Store) GetProject(id string) (*Project, error) {
	row := s.db.QueryRow(`SELECT `+projectCols+` FROM projects_items WHERE id=?`, id)
	return s.scanProject(row)
}

func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT ` + projectCols + ` FROM projects_items ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Project, 0)
	for rows.Next() {
		p, err := s.scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) scanProject(sc scanner) (*Project, error) {
	var p Project
	var mappingsJSON, ignoresJSON, sharedPathsJSON, envJSON, dockerJSON, tagsJSON, linksJSON, gitJSON string
	err := sc.Scan(
		&p.ID, &p.Name, &p.Slug, &p.ServiceType, &p.Description, &p.LocalDir, &p.BuildCommand,
		&mappingsJSON, &ignoresJSON, &sharedPathsJSON, &p.DefaultRemoteDir, &p.DefaultExecStart,
		&p.PostExtractCmd, &p.KeepReleases, &envJSON, &dockerJSON, &p.CreatedAt, &p.UpdatedAt,
		&p.Kind, &p.RepoRemote, &p.GithubRepo, &p.DefaultBranch, &p.GitAccountID, &tagsJSON, &p.NoteID, &p.Archived, &p.Pinned, &linksJSON, &gitJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(mappingsJSON), &p.ArtifactMappings)
	_ = json.Unmarshal([]byte(ignoresJSON), &p.IgnorePatterns)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &p.SharedPaths)
	s.unmarshalProtectedJSON(envJSON, &p.DefaultEnvVars)
	_ = json.Unmarshal([]byte(dockerJSON), &p.DefaultDockerConfig)
	_ = json.Unmarshal([]byte(tagsJSON), &p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	_ = json.Unmarshal([]byte(linksJSON), &p.Links)
	if p.Links == nil {
		p.Links = []ProjectLink{}
	}
	if gitJSON != "" && gitJSON != "{}" {
		var g GitSnapshot
		if json.Unmarshal([]byte(gitJSON), &g) == nil {
			p.Git = &g
		}
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)
	return &p, nil
}

// ---------- Git Accounts (delegates to host GitAccountStore when wired, else local projects_git_accounts) ----------

func NormalizeGitAccountInput(in GitAccountInput) (GitAccountInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Username = strings.TrimSpace(in.Username)
	in.Token = strings.TrimSpace(in.Token)
	in.DefaultProtocol = strings.ToLower(strings.TrimSpace(in.DefaultProtocol))
	in.SSHKeyID = strings.TrimSpace(in.SSHKeyID)
	if in.Name == "" {
		return in, errors.New("请填写账号名称")
	}
	switch in.Provider {
	case GitProviderGitHub, GitProviderGitLab, GitProviderGitea:
	default:
		return in, errors.New("不支持的平台类型（仅支持 github / gitlab / gitea）")
	}
	if in.BaseURL == "" {
		if in.Provider == GitProviderGitHub {
			in.BaseURL = "https://github.com"
		} else {
			return in, errors.New("请填写服务器地址（如 https://git.example.com）")
		}
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return in, errors.New("无效的服务器地址（需以 http:// 或 https:// 开头）")
	}
	if in.DefaultProtocol != "ssh" {
		in.DefaultProtocol = "https"
	}
	return in, nil
}

func (s *Store) ListGitAccounts() ([]GitAccount, error) {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.ListGitAccounts()
	}
	rows, err := s.db.Query(`SELECT id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at FROM projects_git_accounts ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitAccount{}
	for rows.Next() {
		a, err := s.scanGitAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) GetGitAccount(id string) (*GitAccount, error) {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.GetGitAccount(id)
	}
	row := s.db.QueryRow(`SELECT id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at FROM projects_git_accounts WHERE id=?`, id)
	return s.scanGitAccount(row)
}

func (s *Store) CreateGitAccount(in GitAccountInput) (*GitAccount, error) {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.CreateGitAccount(in)
	}
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	tokEnc := ""
	if norm.Token != "" {
		if s.wb != nil && s.wb.Cipher() != nil {
			tokEnc, err = s.wb.Cipher().Encrypt(norm.Token)
			if err != nil {
				return nil, err
			}
		} else {
			tokEnc = norm.Token
		}
	}
	_, err = s.db.Exec(`INSERT INTO projects_git_accounts (id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, norm.Name, norm.Provider, norm.BaseURL, norm.Username, tokEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), now, now)
	if err != nil {
		return nil, err
	}
	return s.GetGitAccount(id)
}

func (s *Store) UpdateGitAccount(id string, in GitAccountInput) (*GitAccount, error) {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.UpdateGitAccount(id, in)
	}
	cur, err := s.GetGitAccount(id)
	if err != nil {
		return nil, err
	}
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		return nil, err
	}
	newToken := cur.Token
	if norm.ClearToken {
		newToken = ""
	} else if norm.Token != "" {
		newToken = norm.Token
	}
	tokEnc := ""
	if newToken != "" {
		if s.wb != nil && s.wb.Cipher() != nil {
			tokEnc, err = s.wb.Cipher().Encrypt(newToken)
			if err != nil {
				return nil, err
			}
		} else {
			tokEnc = newToken
		}
	}
	_, err = s.db.Exec(`UPDATE projects_git_accounts SET name=?, provider=?, base_url=?, username=?, token_enc=?, default_protocol=?, ssh_key_id=?, via_proxy=?, updated_at=? WHERE id=?`,
		norm.Name, norm.Provider, norm.BaseURL, norm.Username, tokEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	return s.GetGitAccount(id)
}

func (s *Store) DeleteGitAccount(id string) error {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.DeleteGitAccount(id)
	}
	res, err := s.db.Exec(`DELETE FROM projects_git_accounts WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE projects_items SET git_account_id='' WHERE git_account_id=?`, id)
	return nil
}

func (s *Store) scanGitAccount(r rowScanner) (*GitAccount, error) {
	var a GitAccount
	var tokenEnc string
	var viaProxy int
	err := r.Scan(&a.ID, &a.Name, &a.Provider, &a.BaseURL, &a.Username, &tokenEnc, &a.DefaultProtocol, &a.SSHKeyID, &viaProxy, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.ViaProxy = viaProxy != 0
	if tokenEnc != "" {
		if s.wb != nil && s.wb.Cipher() != nil {
			if plain, err := s.wb.Cipher().Decrypt(tokenEnc); err == nil {
				a.Token = plain
			}
		} else {
			a.Token = tokenEnc
		}
		a.HasToken = a.Token != ""
	}
	return &a, nil
}
