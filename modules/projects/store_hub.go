// 项目模块的项目元数据与同步存储。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/disclosure"
	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/profile"
	"dashbord/modules/projects/domain/relation"
	"dashbord/modules/projects/domain/repository"
)

// ProjectMeta 描述在线入口允许的部分更新。未提交的字段保留原值，草稿入口只允许其中的资料字段。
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

// normalizeProjectLinks 接收历史或在线表单中的链接，返回按项目规则规范化的链接列表，无错误。
func normalizeProjectLinks(in []ProjectLink) []ProjectLink {
	return profile.Links(in)
}

// 所有本机目录写入口共用两次相同的路径参数。SQLite 在同一行更新前计算右侧表达式，
// 改绑时原子清空旧工作区缓存，重存原路径则保留首次发现时间。缓存仅属本机，不写同步或备份。
const localBindingColumns = "git_cache_json=CASE WHEN local_dir=? THEN git_cache_json ELSE '{}' END, local_dir=?"

// projectMetaColumns 将 m（已限定写入范围的项目字段）转换为固定赋值片段和参数，无数据库访问或异常。
// 仅更新实际提供的列，避免无关资料变更重设账号绑定时间或清掉仍待登记的解绑记录。
func projectMetaColumns(m ProjectMeta) ([]string, []any) {
	sets := []string{}
	args := []any{}
	// add 只接受下方固定列名与参数值，无返回值。用户输入只作为绑定参数，禁止进入列名。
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
		dir := strings.TrimSpace(*m.LocalDir)
		sets = append(sets, localBindingColumns)
		args = append(args, dir, dir)
	}
	if m.RepoRemote != nil {
		add("repo_remote", repository.PortableRemote(*m.RepoRemote))
	}
	if m.GithubRepo != nil {
		add("github_repo", repository.GitHubSlug(*m.GithubRepo))
	}
	if m.DefaultBranch != nil {
		add("default_branch", strings.TrimSpace(*m.DefaultBranch))
	}
	if m.GitAccountID != nil {
		add("git_account_id", strings.TrimSpace(*m.GitAccountID))
	}
	if m.Tags != nil {
		tags := profile.Tags(*m.Tags)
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
	return sets, args
}

// UpdateProjectMeta 按 id（string，项目标识）更新 m（ProjectMeta）中显式提供的字段。
// 返回更新后的 *Project，记录缺失或数据库异常时返回 error。
// 单次 UPDATE 仅改指定列，无需额外加锁。相同字段并发编辑沿用最后写入者生效的语义。
func (s *Store) UpdateProjectMeta(id string, m ProjectMeta) (*Project, error) {
	return s.updateProjectMeta(id, m, nil)
}

// updateProjectMeta 接收 id（项目标识）、m（更新字段）、expectedDir（可选的采样目录字符串指针）。
// 返回更新后项目或写入错误。Git 探测在数据库事务外执行，因此把原目录条件放在同一条更新中，
// 防止旧仓库的远端资料跟随迟到的探测写入新绑定。失败时禁止用新路径重试旧结果。
func (s *Store) updateProjectMeta(id string, m ProjectMeta, expectedDir *string) (*Project, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	if _, err := s.GetProject(id); err != nil {
		return nil, err
	}
	sets, args := projectMetaColumns(m)
	if len(sets) == 0 {
		return s.GetProject(id)
	}
	syncFieldChanged := m.Kind != nil || m.RepoRemote != nil || m.GithubRepo != nil ||
		m.DefaultBranch != nil || m.GitAccountID != nil || m.Tags != nil ||
		m.NoteID != nil || m.Archived != nil || m.Pinned != nil || m.Links != nil || m.Description != nil ||
		(m.Name != nil && strings.TrimSpace(*m.Name) != "")
	sets = append(sets, "updated_at=?")
	args = append(args, time.Now().UTC(), id)
	where := " WHERE id=? AND recycled_at IS NULL"
	if expectedDir != nil {
		where += " AND local_dir=?"
		args = append(args, *expectedDir)
	}
	res, err := s.db.Exec(`UPDATE projects_items SET `+strings.Join(sets, ", ")+where, args...)
	if err != nil {
		return nil, err
	}
	if n, e := res.RowsAffected(); e != nil {
		return nil, e
	} else if n != 1 {
		if expectedDir != nil {
			return nil, repository.ErrBindingChanged
		}
		return nil, ErrNotFound
	}
	if syncFieldChanged {
		// 业务写入已提交。登记失败时明确告知本机已有内容，避免将其当成未保存而重复提交。
		if err := s.RecordSyncChange(SyncModProjects, "project", id, false); err != nil {
			return nil, errors.New("项目配置已在本机保存，但同步登记失败，请刷新核对")
		}
	}
	return s.GetProject(id)
}

// SetProjectGit 接收 id（项目标识）和 g（指定快照或空值），返回缓存写入错误。
// 保留显式设置缓存的旧接口，异步扫描通过 saveProjectGit 额外核对原目录。
func (s *Store) SetProjectGit(id string, g *GitSnapshot) error {
	return s.saveProjectGit(id, g, nil)
}

// saveProjectGit 接收 id（项目标识）、g（可空快照）与 expectedDir（可选的原目录字符串指针）。
// 单条条件更新只修改本机缓存，无需额外事务或锁。目录已经变更时返回绑定错误，不更新项目版本或同步账本。
func (s *Store) saveProjectGit(id string, g *GitSnapshot, expectedDir *string) error {
	raw := "{}"
	if g != nil {
		// 提醒范围从当前目录重新派生，不信任调用者传入的摘要，也不把它留在可再生缓存中。
		cache := *g
		cache.RiskBinding = ""
		b, err := json.Marshal(cache)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	if expectedDir == nil {
		_, err := s.db.Exec(`UPDATE projects_items SET git_cache_json=? WHERE id=?`, raw, id)
		return err
	}
	res, err := s.db.Exec(`UPDATE projects_items SET git_cache_json=? WHERE id=? AND local_dir=? AND recycled_at IS NULL`, raw, id, *expectedDir)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return repository.ErrBindingChanged
	}
	return nil
}

// BindProjectLocal 接收 id、localDir、serviceType、buildCommand（均为 string），返回绑定后的项目或占用、查询及写入错误。
// 本机路径不进入同步，但同一语句可能补齐便携的构建配置，因此必须参与恢复互斥。
func (s *Store) BindProjectLocal(id, localDir, serviceType, buildCommand string) (*Project, error) {
	return s.bindProjectLocal(id, localDir, serviceType, buildCommand, time.Time{})
}

// bindProjectLocal 接收 id、localDir、serviceType、buildCommand（string，项目、路径和探测结果）及 expected
// （time.Time，未传版本的内部调用为零）。返回已绑定项目或版本冲突、读写和登记错误，冲突时不自动重试。
func (s *Store) bindProjectLocal(id, localDir, serviceType, buildCommand string, expected time.Time) (*Project, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	checked, err := s.checkLocalPath(id, localDir)
	if err != nil {
		return nil, err
	}
	// 目录探测和克隆均已结束才进入事务。读取和写回共享快照，避免本机目录与另一版本的远端混用。
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := s.scanProject(tx.QueryRow("SELECT "+projectCols+" FROM projects_live_items WHERE id=?", id))
	if err != nil {
		return nil, err
	}
	if !expected.IsZero() && !expected.Equal(cur.UpdatedAt) {
		return nil, repository.ErrBindingChanged
	}
	if err := verifyLocalPaths(tx, id, checked); err != nil {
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
	dir := strings.TrimSpace(localDir)
	res, err := tx.Exec(`UPDATE projects_items SET `+localBindingColumns+`, service_type=?, build_command=?, updated_at=? WHERE id=? AND recycled_at IS NULL`,
		dir, dir, st, bc, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	if n, e := res.RowsAffected(); e != nil {
		return nil, e
	} else if n != 1 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if st != cur.ServiceType || bc != cur.BuildCommand {
		// 业务写入已提交。登记失败时明确告知本机已有内容，避免将其当成未保存而重复提交。
		if err := s.RecordSyncChange(SyncModProjects, "project", id, false); err != nil {
			return nil, errors.New("项目配置已在本机保存，但同步登记失败，请刷新核对")
		}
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

// projectSyncDB 限定单条同步和整批恢复共用的 SQLite 操作，恢复时所有查询必须经过同一事务。
type projectSyncDB interface {
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

// UniqueProjectSlug 用 slug、name（string，候选短名和项目名）查找可用短名。
// 返回 string 和查询错误。独立读取不预留短名，写入时仍由唯一约束处理并发。
func (s *Store) UniqueProjectSlug(slug, name string) (string, error) {
	return uniqueProjectSlug(s.db, slug, name)
}

// uniqueProjectSlug 在 db（projectSyncDB，连接或恢复事务）内查找未使用的短名。
// slug、name 均为 string，返回候选 string 或查询错误。事务内可看到同批已恢复的项目。
func uniqueProjectSlug(db projectSyncDB, slug, name string) (string, error) {
	base := normalizeSlug(slug, name)
	cand := base
	for i := 2; ; i++ {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM projects_items WHERE slug=?`, cand).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return cand, nil
		}
		cand = base + "-" + strconv.Itoa(i)
	}
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// ProjectSyncRow 保存便携项目配置及回收批次，不携带本机目录和版本库缓存。
type ProjectSyncRow struct {
	Columns             board.Layout `json:"columns,omitempty"`
	Stage               string       `json:"stage,omitempty"`
	GroupID             string       `json:"group_id,omitempty"`
	recycle             *lifecycle.ProjectBatch
	ID                  string                    `json:"id"`
	Name                string                    `json:"name"`
	Slug                string                    `json:"slug"`
	ServiceType         string                    `json:"service_type"`
	Description         string                    `json:"description"`
	BuildCommand        string                    `json:"build_command"`
	ArtifactMappings    []ArtifactMapping         `json:"artifact_mappings"`
	IgnorePatterns      []string                  `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule          `json:"shared_paths,omitempty"`
	DefaultRemoteDir    string                    `json:"default_remote_dir"`
	DefaultExecStart    string                    `json:"default_exec_start"`
	PostExtractCmd      string                    `json:"post_extract_cmd"`
	KeepReleases        int                       `json:"keep_releases"`
	DefaultEnvVars      []EnvVar                  `json:"default_env_vars,omitempty"`
	DefaultDockerConfig DockerConfig              `json:"default_docker_config"`
	Kind                string                    `json:"kind"`
	RepoRemote          string                    `json:"repo_remote"`
	GithubRepo          string                    `json:"github_repo"`
	DefaultBranch       string                    `json:"default_branch"`
	GitAccountID        string                    `json:"git_account_id"`
	Tags                []string                  `json:"tags"`
	NoteID              string                    `json:"note_id"`
	Archived            bool                      `json:"archived"`
	BriefTemplates      disclosure.BriefTemplates `json:"brief_templates,omitempty"`
	Knowledge           relation.Links            `json:"knowledge,omitempty"`
	AIPolicy            string                    `json:"ai_policy,omitempty"`
	Pinned              bool                      `json:"pinned"`
	Links               []ProjectLink             `json:"links"`
	Scripts             []ProjectScript           `json:"scripts"`
	CreatedAt           time.Time                 `json:"created_at"`
}

const projectSyncCols = `id, name, slug, service_type, description, build_command,
	artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
	post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at,
	kind, repo_remote, github_repo, default_branch, git_account_id, tags_json, note_id, archived, pinned, links_json, scripts_json,lifecycle_json,group_id,stage,board_json,ai_policy,knowledge_json,brief_templates_json`

// scanProjectSyncRow 从 sc（scanner，单行或游标）读取可同步的 *ProjectSyncRow。
// 读取旧库时先排除历史认证信息，无额外写入或加锁。记录缺失或扫描失败返回 error。
func (s *Store) scanProjectSyncRow(sc scanner) (*ProjectSyncRow, error) {
	var r ProjectSyncRow
	var batch, boardJSON, knowledgeJSON, templatesJSON string
	var mappingsJSON, ignoresJSON, sharedPathsJSON, envJSON, dockerJSON, tagsJSON, linksJSON, scriptsJSON string
	err := sc.Scan(
		&r.ID, &r.Name, &r.Slug, &r.ServiceType, &r.Description, &r.BuildCommand,
		&mappingsJSON, &ignoresJSON, &sharedPathsJSON, &r.DefaultRemoteDir, &r.DefaultExecStart,
		&r.PostExtractCmd, &r.KeepReleases, &envJSON, &dockerJSON, &r.CreatedAt,
		&r.Kind, &r.RepoRemote, &r.GithubRepo, &r.DefaultBranch, &r.GitAccountID, &tagsJSON, &r.NoteID, &r.Archived, &r.Pinned, &linksJSON, &scriptsJSON, &batch, &r.GroupID, &r.Stage, &boardJSON, &r.AIPolicy, &knowledgeJSON, &templatesJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if r.BriefTemplates, err = decodeBriefTemplates(templatesJSON); err != nil {
		return nil, err
	}
	if r.Knowledge, err = decodeKnowledge(knowledgeJSON); err != nil {
		return nil, err
	}
	if r.Columns, err = decodeBoard(boardJSON); err != nil {
		return nil, err
	}
	if r.recycle, err = decodeProjectBatch(batch); err != nil {
		return nil, err
	}
	r.RepoRemote = repository.PortableRemote(r.RepoRemote)
	r.GithubRepo = repository.GitHubSlug(r.GithubRepo)
	_ = json.Unmarshal([]byte(mappingsJSON), &r.ArtifactMappings)
	_ = json.Unmarshal([]byte(ignoresJSON), &r.IgnorePatterns)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &r.SharedPaths)
	// 读取失败时不能以零值覆盖本机环境变量和构建参数，也不能继续生成空的远端快照。
	if err := s.unmarshalProtectedJSON(envJSON, &r.DefaultEnvVars); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(dockerJSON), &r.DefaultDockerConfig); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsJSON), &r.Tags)
	_ = json.Unmarshal([]byte(linksJSON), &r.Links)
	if err := s.unmarshalProtectedJSON(scriptsJSON, &r.Scripts); err != nil {
		return nil, err
	}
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

// projectRows 仅用于批量只读查询。普通导出使用连接池，恢复时只能读当前写事务的快照。
type projectRows interface {
	Query(string, ...any) (*sql.Rows, error)
}

// ListProjectsForSync 无参数，返回含脚本与回收批次的便携行及查询错误。单次只读，不额外持有锁。
func (s *Store) ListProjectsForSync() ([]ProjectSyncRow, error) {
	return s.projectRowsForSync(s.db)
}

// projectRowsForSync 接收 db（连接池或事务），返回全部项目的便携行或读取错误，不访问仓库及本机缓存。
func (s *Store) projectRowsForSync(db projectRows) ([]ProjectSyncRow, error) {
	rows, err := db.Query(`SELECT ` + projectSyncCols + ` FROM projects_items ORDER BY created_at ASC, id ASC`)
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

// SyncUpsertProject 合入 r（ProjectSyncRow 项目配置），includeSecrets（bool）决定能否覆盖本机凭据。
// 返回是否调整短名及 error。单条合入不登记出站，本机路径和缓存不参与更新，短名竞争由唯一索引兜底。
func (s *Store) SyncUpsertProject(r ProjectSyncRow, includeSecrets bool) (bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	// 兼容的正文写入不能抹去回收版本。显式快照恢复在调用方事务中直接使用 upsertProject。
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	adjusted, err := s.writeProjectContent(tx, r, includeSecrets, false)
	if err != nil {
		return false, err
	}
	return adjusted, tx.Commit()
}

// writeProjectContent 接收 tx（同一写事务）、r（便携项目）、includeSecrets（凭据权限）和 manual（是否人工决议）。
// 返回短名调整标记或校验、存储错误。生命周期由当前项目保留。人工改组与普通分组操作要求一致，远端乱序允许先收项目。
func (s *Store) writeProjectContent(tx *sql.Tx, r ProjectSyncRow, includeSecrets, manual bool) (bool, error) {
	var raw, current string
	err := tx.QueryRow("SELECT lifecycle_json,group_id FROM projects_items WHERE id=?", r.ID).Scan(&raw, &current)
	if err == nil {
		if r.recycle, err = decodeProjectBatch(raw); err != nil {
			return false, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if manual {
		if err = checkMembershipChange(tx, current, r.GroupID); err != nil {
			return false, err
		}
	}
	return s.upsertProject(tx, r, includeSecrets)
}

// upsertProject 通过 db（projectSyncDB，连接或调用方事务）写入 r（ProjectSyncRow）。
// includeSecrets（bool）为假时保留已有凭据。返回短名调整标记和读取、加密或写入错误。
// 读取失败不能当作项目不存在，否则会在恢复非敏感配置时意外清空凭据。
func (s *Store) upsertProject(db projectSyncDB, r ProjectSyncRow, includeSecrets bool) (slugAdjusted bool, err error) {
	existing, err := s.scanProjectSyncRow(db.QueryRow(`SELECT `+projectSyncCols+` FROM projects_items WHERE id=?`, r.ID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	slug := normalizeSlug(r.Slug, r.Name)
	var conflictID string
	err = db.QueryRow(`SELECT id FROM projects_items WHERE slug=? AND id<>?`, slug, r.ID).Scan(&conflictID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if conflictID != "" {
		// 先用稳定 ID 区分同名项目；前缀也相同时再按当前事务内可见的短名分配后缀。
		short := r.ID[:min(6, len(r.ID))]
		cand := slug + "-" + strings.ToLower(short)
		var again string
		err = db.QueryRow(`SELECT id FROM projects_items WHERE slug=? AND id<>?`, cand, r.ID).Scan(&again)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if again != "" {
			cand, err = uniqueProjectSlug(db, slug, r.Name)
			if err != nil {
				return false, err
			}
		}
		slug = cand
		slugAdjusted = true
	}

	if !profile.ValidStage(r.Stage) {
		return false, profile.ErrStage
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
	// 校验带凭据和无凭据两种输入。写回时保留原有标识的有无，历史快照的公开摘要才能往返一致。
	incoming, err := scriptProjection(r.ID, r.Scripts)
	if err != nil {
		return false, err
	}
	scripts := make([]ProjectScript, len(r.Scripts))
	copy(scripts, r.Scripts)
	if !includeSecrets {
		envVars = []EnvVar{}
		r.DefaultDockerConfig.BuildArgs = []EnvVar{}
		localScriptEnv := map[string][]EnvVar{}
		if existing != nil {
			r.DefaultDockerConfig.BuildArgs = existing.DefaultDockerConfig.BuildArgs
			envVars = existing.DefaultEnvVars
			// 旧记录只用于定位变量，正文不会拼进新命令。允许用已经移除明文的安全版本修复旧数据。
			local := existing.Scripts
			if err := identifyScripts(r.ID, local); err != nil {
				return false, err
			}
			for _, item := range local {
				localScriptEnv[item.ID] = item.Env
			}
		}
		// 改名和排序不影响本机变量。删除后重建的同名项拥有新身份，不能继承旧变量或采用未授权载荷。
		for i, item := range incoming {
			scripts[i].Env = localScriptEnv[item.ID]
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

	batch := ""
	if r.recycle != nil {
		if err = r.recycle.Validate(); err != nil {
			return false, err
		}
		encoded, err := json.Marshal(r.recycle)
		if err != nil {
			return false, err
		}
		batch = string(encoded)
	}
	if err := r.BriefTemplates.Validate(); err != nil {
		return false, err
	}
	if err := r.Knowledge.Validate(); err != nil {
		return false, err
	}
	// 同步写入不生成出站消息。先合并逐端点版本，防止旧客户端整条写回丢失未上传的关系。
	if existing != nil {
		r.Knowledge = existing.Knowledge.Merge(r.Knowledge)
		r.BriefTemplates = existing.BriefTemplates.Merge(r.BriefTemplates)
	}
	templatesJSON, err := json.Marshal(r.BriefTemplates.Merge(nil))
	if err != nil {
		return false, err
	}
	knowledgeJSON, err := json.Marshal(r.Knowledge.Merge(nil))
	if err != nil {
		return false, err
	}
	boardJSON, err := encodeBoard(r.Columns)
	if err != nil {
		return false, err
	}
	res, err := db.Exec(`
  INSERT INTO projects_items (
			id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json,
			created_at, updated_at, kind, repo_remote, github_repo, default_branch,
			git_account_id, tags_json, note_id, archived, pinned, links_json, git_cache_json, scripts_json,lifecycle_json,group_id,stage,board_json,ai_policy,knowledge_json,brief_templates_json
		) VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?,?,?,?,?,?,?,?)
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
			links_json=excluded.links_json, scripts_json=excluded.scripts_json,lifecycle_json=excluded.lifecycle_json,group_id=excluded.group_id,stage=excluded.stage,board_json=excluded.board_json,
            ai_policy=CASE WHEN excluded.ai_policy='' THEN projects_items.ai_policy ELSE excluded.ai_policy END,knowledge_json=excluded.knowledge_json,brief_templates_json=excluded.brief_templates_json
 WHERE projects_items.recycle_pending_at IS NULL
	`, r.ID, strings.TrimSpace(r.Name), slug, r.ServiceType, r.Description, r.BuildCommand,
		string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON), strings.TrimSpace(r.DefaultRemoteDir), r.DefaultExecStart,
		r.PostExtractCmd, r.KeepReleases, envEnc, string(dockerJSON),
		r.CreatedAt.UTC(), now, r.Kind, repository.PortableRemote(r.RepoRemote), repository.GitHubSlug(r.GithubRepo),
		strings.TrimSpace(r.DefaultBranch), strings.TrimSpace(r.GitAccountID), string(tagsJSON), strings.TrimSpace(r.NoteID),
		boolToInt(r.Archived), boolToInt(r.Pinned), string(linksJSON), scriptsEnc, batch, r.GroupID, r.Stage, boardJSON, r.AIPolicy, string(knowledgeJSON), string(templatesJSON))
	if err == nil {
		if n, e := res.RowsAffected(); e != nil {
			return false, e
		} else if n != 1 {
			return false, errRecyclePending
		}
	}
	return slugAdjusted, err
}

// SyncDeleteProject 接收 id（远端项目标识），返回关联校验与事务错误。
// 与本机删除共用事务边界。重复投递不重复发布事件，也不写入本机待办或出站。
func (s *Store) SyncDeleteProject(id string) error {
	return s.removeOwned("project", id, remoteRemoval)
}
