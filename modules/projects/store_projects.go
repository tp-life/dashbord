// 项目模块的项目记录访问与账号管理。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/projects/domain/repository"
)

const projectBaseCols = `id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at,
			kind, repo_remote, github_repo, default_branch, git_account_id, tags_json, note_id, archived, pinned, links_json, git_cache_json`

const projectCols = projectBaseCols + ", stage, ai_policy"

// CreateProject 接收项目草稿 p（Project），返回持久化记录或加密、唯一约束、同步登记错误。
// 单行插入由唯一约束裁决并发同名项目，提交后再登记同步，避免在单连接上重复获取写锁。
func (s *Store) CreateProject(p Project) (*Project, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	p.ID = uuid.NewString()
	if err := s.insertProjectRow(s.db, p, time.Now().UTC()); err != nil {
		return nil, err
	}
	if err := s.RecordSyncChange(SyncModProjects, "project", p.ID, false); err != nil {
		return nil, errors.New("项目已创建但同步登记失败，请刷新列表，勿重复创建")
	}
	// 新建使用本次生成的唯一标识读取原行，兼容旧库升级夹具。普通读取必须经过可见视图。
	return s.scanProject(s.db.QueryRow("SELECT "+projectBaseCols+", '', '' FROM projects_items WHERE id=?", p.ID))
}

// insertProjectRow 接收 db（连接或业务事务）、p（已分配稳定标识的项目）和 now（创建时间）。
// 返回序列化、加密或插入错误。统一旧导入和空项目的默认配置，由调用者控制事务与同步登记，避免嵌套获取连接。
func (s *Store) insertProjectRow(db projectSyncDB, p Project, now time.Time) error {
	// 纯中文等名称无法提取 ASCII 短名。以本次创建的稳定标识替代秒级时间戳，
	// 避免批量导入时同秒撞名。可用的手填短名仍由数据库唯一约束裁决，不能静默改名。
	if strings.TrimSpace(p.Slug) == "" && strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(p.Name), "-"), "-") == "" {
		p.Slug = "app-" + p.ID
	}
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
		return err
	}
	dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)

	_, err = db.Exec(`
		INSERT INTO projects_items (
			id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at, kind, git_account_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.ID, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
		strings.TrimSpace(p.LocalDir), p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
		strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
		envEnc, string(dockerJSON), now, now, p.Kind, strings.TrimSpace(p.GitAccountID))
	return err
}

// deploymentWrite 限定写入来源。只有新版表单可在保存时启用部署，旧协议物理上只写名称与说明。
type deploymentWrite uint8

const (
	internalConfig deploymentWrite = iota
	enableDeployment
	legacyText
)

// UpdateProject 保留内部调用的编辑语义。id（string）指定项目，p（Project）提供配置和可选的旧版本。
// 返回已提交项目或查询、版本冲突、写入、同步登记错误，不更改项目类型及工作区元数据。
func (s *Store) UpdateProject(id string, p Project) (*Project, error) {
	return s.saveDeploymentConfig(id, p, internalConfig)
}

// saveDeploymentConfig 接收 id（string）、表单快照 p（Project），以及写入范围 mode（deploymentWrite）。
// 返回已提交快照或存储、冲突错误。启用和配置只写一次，避免请求中断时留下半启用项目。
func (s *Store) saveDeploymentConfig(id string, p Project, mode deploymentWrite) (*Project, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	// 历史库的时间戳文本格式不同，按时间值比较。读版本、写入和读取回执使用同一事务。
	// 并发事务抢先提交时 SQLite 会拒绝过时读快照升级写锁，不能用同一份表单重试。
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version time.Time
	var kind string
	err = tx.QueryRow("SELECT updated_at,kind FROM projects_live_items WHERE id=?", id).Scan(&version, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !p.UpdatedAt.IsZero() && !version.Equal(p.UpdatedAt) {
		return nil, errDeploymentChanged
	}
	if mode == enableDeployment {
		kind = ProjectKindDeploy
	}
	now := time.Now().UTC()
	if now.Equal(version) {
		now = now.Add(time.Nanosecond)
	}
	var saved *Project
	if mode == legacyText {
		// 即使读取器只认识旧嵌套结构，也不允许将侧读的内容重新序列化后写回配置列。
		saved, err = s.scanProject(tx.QueryRow("UPDATE projects_items SET name=?,description=?,updated_at=? WHERE id=? RETURNING "+projectCols, strings.TrimSpace(p.Name), p.Description, now, id))
	} else {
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
		var envEnc string
		envEnc, err = s.marshalEncryptedJSON(p.DefaultEnvVars)
		if err != nil {
			return nil, err
		}
		dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)
		// 部署表单与本机绑定入口遵循同一缓存失效规则，避免返回新目录和旧分支的混合回执。
		dir := strings.TrimSpace(p.LocalDir)
		saved, err = s.scanProject(tx.QueryRow(`
  UPDATE projects_items SET
   name=?, slug=?, service_type=?, description=?, `+localBindingColumns+`, build_command=?,
   artifact_mappings_json=?, ignore_patterns_json=?, shared_paths_json=?, default_remote_dir=?, default_exec_start=?,
   post_extract_cmd=?, keep_releases=?, default_env_vars_json=?, default_docker_config_json=?, updated_at=?, kind=?
  WHERE id=? RETURNING `+projectCols, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
			dir, dir, p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
			strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
			envEnc, string(dockerJSON), now, kind, id))
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// 登记使用原项目稳定标识。失败时明确说明业务写入已提交，避免重复操作。
	if err := s.RecordSyncChange(SyncModProjects, "project", id, false); err != nil {
		return nil, errors.New("项目已保存但同步登记失败，请刷新后核对")
	}
	return saved, nil
}

// GetProject 按 id（string）返回项目快照。单行只读查询无需事务，缺失或扫描失败返回错误。
func (s *Store) GetProject(id string) (*Project, error) {
	row := s.db.QueryRow(`SELECT `+projectCols+` FROM projects_live_items WHERE id=?`, id)
	return s.scanProject(row)
}

// ListProjects 无参数，返回可见项目列表及读取错误。只读视图不含回收项，完整同步走独立原表查询。
func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT ` + projectCols + ` FROM projects_live_items ORDER BY created_at DESC`)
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

// scanProject 从 sc（scanner，单行或游标）装配 *Project，找不到记录或扫描失败返回 error。
// 旧记录只在读出时脱敏，不在读事务内回写或触发同步，避免与用户编辑竞争。
func (s *Store) scanProject(sc scanner) (*Project, error) {
	var p Project
	var mappingsJSON, ignoresJSON, sharedPathsJSON, envJSON, dockerJSON, tagsJSON, linksJSON, gitJSON string
	err := sc.Scan(
		&p.ID, &p.Name, &p.Slug, &p.ServiceType, &p.Description, &p.LocalDir, &p.BuildCommand,
		&mappingsJSON, &ignoresJSON, &sharedPathsJSON, &p.DefaultRemoteDir, &p.DefaultExecStart,
		&p.PostExtractCmd, &p.KeepReleases, &envJSON, &dockerJSON, &p.CreatedAt, &p.UpdatedAt,
		&p.Kind, &p.RepoRemote, &p.GithubRepo, &p.DefaultBranch, &p.GitAccountID, &tagsJSON, &p.NoteID, &p.Archived, &p.Pinned, &linksJSON, &gitJSON, &p.Stage, &p.AIPolicy,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.RepoRemote = repository.PortableRemote(p.RepoRemote)
	p.GithubRepo = repository.GitHubSlug(p.GithubRepo)
	_ = json.Unmarshal([]byte(mappingsJSON), &p.ArtifactMappings)
	_ = json.Unmarshal([]byte(ignoresJSON), &p.IgnorePatterns)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &p.SharedPaths)
	// 读取失败时不能以零值覆盖本机环境变量和构建参数，也不能继续生成空的远端快照。
	if err := s.unmarshalProtectedJSON(envJSON, &p.DefaultEnvVars); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(dockerJSON), &p.DefaultDockerConfig); err != nil {
		return nil, err
	}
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
			// 单项编辑回执可直接替换列表项，必须与目录读取采用同一分支证据。
			g.bindRisk(p.ID, p.LocalDir)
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

// DeleteGitAccount 接收 id（账号标识），返回删除、解绑或同步登记错误。
// 宿主账号通过版本化通知解绑。独立版的账号与项目同属本模块，可在一个事务内完成。
func (s *Store) DeleteGitAccount(id string) error {
	if s.hooks.GitAccounts != nil {
		return s.hooks.GitAccounts.DeleteGitAccount(id)
	}
	return s.unlinkAccount(id, "", time.Time{}, true)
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
