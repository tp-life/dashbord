// 目录读模型只包含导航、搜索和批量预览需要的项目字段。完整配置在打开单项时按标识读取。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/modules/projects/domain/repository"
)

// projectSummary 独立声明响应字段，避免 Project 后续增加的凭据或构建参数随目录自动外发。
// 工作区路径用于本机路径检索，Git 缓存只用于展示及预览，不作为执行写操作的授权。
type projectSummary struct {
	AIPolicy    string       `json:"ai_policy,omitempty"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Slug        string       `json:"slug"`
	ServiceType string       `json:"service_type"`
	Description string       `json:"description"`
	LocalDir    string       `json:"local_dir"`
	UpdatedAt   time.Time    `json:"updated_at"`
	Kind        string       `json:"kind"`
	RepoRemote  string       `json:"repo_remote"`
	GithubRepo  string       `json:"github_repo"`
	Tags        []string     `json:"tags"`
	Stage       string       `json:"stage"`
	Archived    bool         `json:"archived"`
	Pinned      bool         `json:"pinned"`
	Git         *GitSnapshot `json:"git,omitempty"`
}

const summaryCols = `id,name,slug,service_type,description,local_dir,updated_at,kind,
	repo_remote,github_repo,tags_json,stage,archived,pinned,git_cache_json,ai_policy`

// scanSummary 接收 sc（已处于目录事务中的单行读取器），返回摘要、游标键及列读取错误。
// 不再查询或解密环境变量。旧标签或本机缓存损坏仅降级当前行，不能让其他项目失去入口。
func scanSummary(sc scanner) (projectSummary, string, error) {
	var p projectSummary
	var tags, cache string
	if err := sc.Scan(&p.ID, &p.Name, &p.Slug, &p.ServiceType, &p.Description, &p.LocalDir,
		&p.UpdatedAt, &p.Kind, &p.RepoRemote, &p.GithubRepo, &tags, &p.Stage, &p.Archived, &p.Pinned, &cache, &p.AIPolicy); err != nil {
		return p, "", err
	}
	p.RepoRemote = repository.PortableRemote(p.RepoRemote)
	p.GithubRepo = repository.GitHubSlug(p.GithubRepo)
	if json.Unmarshal([]byte(tags), &p.Tags) != nil || p.Tags == nil {
		p.Tags = []string{}
	}
	var git GitSnapshot
	if cache != "" && cache != "{}" && cache != "null" && json.Unmarshal([]byte(cache), &git) == nil {
		// 列表只需知道检查失败，原始命令错误与提交作者留给单项目详情。
		git.HeadAuthor = ""
		if git.Error != "" {
			git.Error = "仓库检查失败，请打开项目核对"
		}
		git.bindRisk(p.ID, p.LocalDir)
		p.Git = &git
	}
	return p, p.ID, nil
}

// projectDetail 接收 ctx（请求上下文）和 id（项目标识），返回完整项目或读取、解密错误。
// 单条只读查询使用当前可见视图，无需跨请求锁，离开详情时可取消排队中的数据库操作。
func (s *Store) projectDetail(ctx context.Context, id string) (*Project, error) {
	return s.scanProject(s.db.QueryRowContext(ctx, "SELECT "+projectCols+" FROM projects_live_items WHERE id=?", id))
}

// handleProjectDetail 接收 w（HTTP 响应）和 r（包含单项目标识的请求），无返回值。
// 单条只读查询使用当前可见视图，无需跨请求锁。读取失败不回显解密错误或私有配置。
func (m *Module) handleProjectDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	project, err := m.st.projectDetail(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, ErrNotFound):
		storeErr(w, err)
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, errors.New("项目详情读取失败，请核对本机配置或重试"))
	default:
		writeJSON(w, http.StatusOK, project)
	}
}
