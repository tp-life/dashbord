// Git 平台账号与仓库访问适配器。凭据只用于当前授权请求，账号变化时及时回收关联的本机采样。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	// BuiltinGitHubAccountID is the virtual account ID backed by `gh auth token` / github_settings.
	BuiltinGitHubAccountID = "builtin-github"
	providerHTTPTimeout    = 25 * time.Second
	defaultRepoPerPage     = 50
	maxRepoPerPage         = 100
)

// RemoteRepo is a normalized repository entry returned by GitHub / GitLab / Gitea providers.
type RemoteRepo struct {
	FullName      string    `json:"full_name"` // owner/repo (or group/sub/repo on GitLab)
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Language      string    `json:"language,omitempty"`
	Owner         string    `json:"owner,omitempty"`
	CloneHTTP     string    `json:"clone_http"`
	CloneSSH      string    `json:"clone_ssh"`
	WebURL        string    `json:"web_url"`
	DefaultBranch string    `json:"default_branch"`
	Private       bool      `json:"private"`
	Archived      bool      `json:"archived"`
	UpdatedAt     time.Time `json:"updated_at"`
	ProjectID     string    `json:"project_id,omitempty"` // filled when already managed locally
}

// RepoListOpts controls pagination and filtering when listing remote repositories.
type RepoListOpts struct {
	Query      string
	Page       int
	PerPage    int
	Owner      string // optional owner/namespace filter
	Visibility string // "" | "public" | "private"
}

// RepoListResult is a paginated repository listing.
type RepoListResult struct {
	Repos   []RemoteRepo `json:"repos"`
	Page    int          `json:"page"`
	HasMore bool         `json:"has_more"`
}

// RemoteProvider abstracts GitHub, GitLab, and Gitea/Forgejo HTTP APIs.
type RemoteProvider interface {
	Verify(ctx context.Context) (username string, err error)
	ListRepos(ctx context.Context, opts RepoListOpts) (*RepoListResult, error)
}

// GitAccountView is the API response model for git accounts (includes virtual builtin GitHub).
type GitAccountView struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Provider        string     `json:"provider"` // github | gitlab | gitea
	BaseURL         string     `json:"base_url"`
	Username        string     `json:"username"`
	HasToken        bool       `json:"has_token"`
	DefaultProtocol string     `json:"default_protocol"` // https | ssh
	SSHKeyID        string     `json:"ssh_key_id"`
	ViaProxy        bool       `json:"via_proxy"`
	Builtin         bool       `json:"builtin,omitempty"`
	AuthSource      string     `json:"auth_source,omitempty"` // gh | token | ""
	StatusError     string     `json:"status_error,omitempty"`
	CreatedAt       *time.Time `json:"created_at,omitempty"`
	UpdatedAt       *time.Time `json:"updated_at,omitempty"`
}

func accountViewFromStore(a GitAccount) GitAccountView {
	c, u := a.CreatedAt, a.UpdatedAt
	return GitAccountView{
		ID:              a.ID,
		Name:            a.Name,
		Provider:        a.Provider,
		BaseURL:         a.BaseURL,
		Username:        a.Username,
		HasToken:        a.HasToken,
		DefaultProtocol: a.DefaultProtocol,
		SSHKeyID:        a.SSHKeyID,
		ViaProxy:        a.ViaProxy,
		CreatedAt:       &c,
		UpdatedAt:       &u,
	}
}

// ---------------------------------------------------------------- HTTP helpers

func (m *Module) providerHTTPClient(ctx context.Context, viaProxy bool) (*http.Client, error) {
	if m.testTransport != nil && !viaProxy {
		return &http.Client{Timeout: providerHTTPTimeout, Transport: m.testTransport}, nil
	}
	if !viaProxy {
		return &http.Client{Timeout: providerHTTPTimeout}, nil
	}
	if m.ProxyResolver == nil {
		return nil, errors.New("未配置本机代理（proxyd）")
	}
	addr, err := m.ProxyResolver(ctx)
	if err != nil {
		return nil, fmt.Errorf("无法解析本机代理地址：%w", err)
	}
	proxyURL, err := url.Parse("http://" + strings.TrimSpace(addr))
	if err != nil {
		return nil, fmt.Errorf("无效的代理地址 %q：%w", addr, err)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)
	return &http.Client{Timeout: providerHTTPTimeout, Transport: tr}, nil
}

func normalizeListOpts(opts RepoListOpts) RepoListOpts {
	opts.Query = strings.TrimSpace(opts.Query)
	opts.Owner = strings.TrimSpace(opts.Owner)
	opts.Visibility = strings.ToLower(strings.TrimSpace(opts.Visibility))
	if opts.Visibility != "public" && opts.Visibility != "private" {
		opts.Visibility = ""
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PerPage <= 0 {
		opts.PerPage = defaultRepoPerPage
	}
	if opts.PerPage > maxRepoPerPage {
		opts.PerPage = maxRepoPerPage
	}
	return opts
}

func filterRepos(repos []RemoteRepo, opts RepoListOpts) []RemoteRepo {
	q := strings.ToLower(opts.Query)
	owner := strings.ToLower(opts.Owner)
	out := make([]RemoteRepo, 0, len(repos))
	for _, r := range repos {
		if opts.Visibility == "private" && !r.Private {
			continue
		}
		if opts.Visibility == "public" && r.Private {
			continue
		}
		if owner != "" && strings.ToLower(r.Owner) != owner {
			continue
		}
		if q != "" {
			match := strings.Contains(strings.ToLower(r.FullName), q) ||
				strings.Contains(strings.ToLower(r.Description), q) ||
				strings.Contains(strings.ToLower(r.Language), q)
			if !match {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func readProviderError(resp *http.Response, providerName string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)
	msg := strings.TrimSpace(parsed.Message)
	if msg == "" {
		msg = strings.TrimSpace(parsed.Error)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		if msg != "" && !strings.EqualFold(msg, "Bad credentials") {
			return fmt.Errorf("%s 凭据无效或已过期（401：%s）", providerName, msg)
		}
		return fmt.Errorf("%s 凭据无效或已过期（401）", providerName)
	case http.StatusForbidden:
		if strings.Contains(strings.ToLower(msg), "rate limit") {
			return fmt.Errorf("%s API 请求达到速率限制，请稍后再试", providerName)
		}
		if msg != "" {
			return fmt.Errorf("%s 权限不足（403）：%s", providerName, msg)
		}
		return fmt.Errorf("%s 权限不足（403）", providerName)
	case http.StatusNotFound:
		return fmt.Errorf("%s 接口不存在或无访问权限（404）", providerName)
	}
	if msg != "" {
		return fmt.Errorf("%s API 错误（%d）：%s", providerName, resp.StatusCode, msg)
	}
	return fmt.Errorf("%s API 错误（HTTP %d）", providerName, resp.StatusCode)
}

// ---------------------------------------------------------------- GitHub provider

type githubProvider struct {
	apiBase string
	token   string
	http    *http.Client
}

func githubAPIBase(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b == "" {
		return githubAPI
	}
	u, err := url.Parse(b)
	if err != nil {
		return b
	}
	host := strings.ToLower(u.Hostname())
	if host == "github.com" || host == "www.github.com" {
		return githubAPI
	}
	if host == "api.github.com" || strings.HasSuffix(u.Path, "/api/v3") {
		return b
	}
	return b + "/api/v3"
}

func newGitHubProvider(baseURL, token string, client *http.Client) *githubProvider {
	if client == nil {
		client = &http.Client{Timeout: providerHTTPTimeout}
	}
	return &githubProvider{apiBase: githubAPIBase(baseURL), token: token, http: client}
}

func (p *githubProvider) doJSON(ctx context.Context, path string, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.apiBase+path, nil)
	if err != nil {
		return nil, err
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", githubAPIVer)
	req.Header.Set("User-Agent", "dashbord")
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 GitHub 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, readProviderError(resp, "GitHub")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return nil, fmt.Errorf("解析 GitHub 响应失败：%w", err)
	}
	return resp, nil
}

func (p *githubProvider) Verify(ctx context.Context) (string, error) {
	var u GHUser
	if _, err := p.doJSON(ctx, "/user", &u); err != nil {
		return "", err
	}
	return u.Login, nil
}

type ghRepoJSON struct {
	FullName      string    `json:"full_name"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Language      string    `json:"language"`
	CloneURL      string    `json:"clone_url"`
	SSHURL        string    `json:"ssh_url"`
	HTMLURL       string    `json:"html_url"`
	DefaultBranch string    `json:"default_branch"`
	Private       bool      `json:"private"`
	Archived      bool      `json:"archived"`
	UpdatedAt     time.Time `json:"updated_at"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
}

func (r ghRepoJSON) toRemote() RemoteRepo {
	owner := r.Owner.Login
	if owner == "" {
		if o, _, ok := strings.Cut(r.FullName, "/"); ok {
			owner = o
		}
	}
	return RemoteRepo{
		FullName:      r.FullName,
		Name:          r.Name,
		Description:   r.Description,
		Language:      r.Language,
		Owner:         owner,
		CloneHTTP:     r.CloneURL,
		CloneSSH:      r.SSHURL,
		WebURL:        r.HTMLURL,
		DefaultBranch: r.DefaultBranch,
		Private:       r.Private,
		Archived:      r.Archived,
		UpdatedAt:     r.UpdatedAt,
	}
}

func (p *githubProvider) ListRepos(ctx context.Context, opts RepoListOpts) (*RepoListResult, error) {
	opts = normalizeListOpts(opts)
	// When filtering by query or owner, scan up to 5 pages of /user/repos so private & org repos are always included.
	if opts.Query != "" || opts.Owner != "" {
		var collected []RemoteRepo
		for pg := 1; pg <= 5; pg++ {
			q := url.Values{
				"sort":      {"updated"},
				"direction": {"desc"},
				"per_page":  {"100"},
				"page":      {strconv.Itoa(pg)},
			}
			if opts.Visibility != "" {
				q.Set("visibility", opts.Visibility)
			}
			var raw []ghRepoJSON
			resp, err := p.doJSON(ctx, "/user/repos?"+q.Encode(), &raw)
			if err != nil {
				return nil, err
			}
			for _, item := range raw {
				collected = append(collected, item.toRemote())
			}
			if len(raw) < 100 || !strings.Contains(resp.Header.Get("Link"), `rel="next"`) {
				break
			}
		}
		filtered := filterRepos(collected, opts)
		return &RepoListResult{Repos: filtered, Page: 1, HasMore: false}, nil
	}

	q := url.Values{
		"sort":      {"updated"},
		"direction": {"desc"},
		"per_page":  {strconv.Itoa(opts.PerPage)},
		"page":      {strconv.Itoa(opts.Page)},
	}
	if opts.Visibility != "" {
		q.Set("visibility", opts.Visibility)
	}
	var raw []ghRepoJSON
	resp, err := p.doJSON(ctx, "/user/repos?"+q.Encode(), &raw)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteRepo, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.toRemote())
	}
	hasMore := strings.Contains(resp.Header.Get("Link"), `rel="next"`) || len(raw) == opts.PerPage
	return &RepoListResult{Repos: out, Page: opts.Page, HasMore: hasMore}, nil
}

// ---------------------------------------------------------------- GitLab provider

type gitlabProvider struct {
	baseURL string
	token   string
	http    *http.Client
}

func newGitLabProvider(baseURL, token string, client *http.Client) *gitlabProvider {
	if client == nil {
		client = &http.Client{Timeout: providerHTTPTimeout}
	}
	return &gitlabProvider{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: client}
}

func (p *gitlabProvider) doJSON(ctx context.Context, path string, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/v4"+path, nil)
	if err != nil {
		return nil, err
	}
	if p.token != "" {
		req.Header.Set("PRIVATE-TOKEN", p.token)
	}
	req.Header.Set("User-Agent", "dashbord")
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 GitLab 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, readProviderError(resp, "GitLab")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return nil, fmt.Errorf("解析 GitLab 响应失败：%w", err)
	}
	return resp, nil
}

func (p *gitlabProvider) Verify(ctx context.Context) (string, error) {
	var u struct {
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	if _, err := p.doJSON(ctx, "/user", &u); err != nil {
		return "", err
	}
	if u.Username != "" {
		return u.Username, nil
	}
	return u.Name, nil
}

func (p *gitlabProvider) ListRepos(ctx context.Context, opts RepoListOpts) (*RepoListResult, error) {
	opts = normalizeListOpts(opts)
	q := url.Values{
		"membership": {"true"},
		"order_by":   {"last_activity_at"},
		"sort":       {"desc"},
		"per_page":   {strconv.Itoa(opts.PerPage)},
		"page":       {strconv.Itoa(opts.Page)},
	}
	if opts.Query != "" {
		q.Set("search", opts.Query)
	}
	if opts.Visibility == "public" {
		q.Set("visibility", "public")
	} else if opts.Visibility == "private" {
		q.Set("visibility", "private")
	}
	var raw []struct {
		Name              string    `json:"name"`
		PathWithNamespace string    `json:"path_with_namespace"`
		Description       string    `json:"description"`
		HTTPURLToRepo     string    `json:"http_url_to_repo"`
		SSHURLToRepo      string    `json:"ssh_url_to_repo"`
		WebURL            string    `json:"web_url"`
		DefaultBranch     string    `json:"default_branch"`
		Visibility        string    `json:"visibility"`
		Archived          bool      `json:"archived"`
		LastActivityAt    time.Time `json:"last_activity_at"`
		Namespace         struct {
			FullPath string `json:"full_path"`
			Path     string `json:"path"`
		} `json:"namespace"`
	}
	resp, err := p.doJSON(ctx, "/projects?"+q.Encode(), &raw)
	if err != nil {
		return nil, err
	}
	repos := make([]RemoteRepo, 0, len(raw))
	for _, item := range raw {
		owner := item.Namespace.FullPath
		if owner == "" {
			owner = item.Namespace.Path
		}
		if owner == "" {
			if idx := strings.LastIndex(item.PathWithNamespace, "/"); idx > 0 {
				owner = item.PathWithNamespace[:idx]
			}
		}
		repos = append(repos, RemoteRepo{
			FullName:      item.PathWithNamespace,
			Name:          item.Name,
			Description:   item.Description,
			Owner:         owner,
			CloneHTTP:     item.HTTPURLToRepo,
			CloneSSH:      item.SSHURLToRepo,
			WebURL:        item.WebURL,
			DefaultBranch: item.DefaultBranch,
			Private:       strings.ToLower(item.Visibility) != "public",
			Archived:      item.Archived,
			UpdatedAt:     item.LastActivityAt,
		})
	}
	if opts.Owner != "" {
		repos = filterRepos(repos, RepoListOpts{Owner: opts.Owner})
	}
	nextPage := strings.TrimSpace(resp.Header.Get("X-Next-Page"))
	hasMore := nextPage != "" && nextPage != "0"
	if !hasMore && resp.Header.Get("X-Next-Page") == "" {
		hasMore = len(raw) == opts.PerPage
	}
	return &RepoListResult{Repos: repos, Page: opts.Page, HasMore: hasMore}, nil
}

// ---------------------------------------------------------------- Gitea / Forgejo provider

type giteaProvider struct {
	baseURL string
	token   string
	http    *http.Client
}

func newGiteaProvider(baseURL, token string, client *http.Client) *giteaProvider {
	if client == nil {
		client = &http.Client{Timeout: providerHTTPTimeout}
	}
	return &giteaProvider{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: client}
}

func (p *giteaProvider) doJSON(ctx context.Context, path string, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/v1"+path, nil)
	if err != nil {
		return nil, err
	}
	if p.token != "" {
		req.Header.Set("Authorization", "token "+p.token)
	}
	req.Header.Set("User-Agent", "dashbord")
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Gitea/Forgejo 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, readProviderError(resp, "Gitea")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return nil, fmt.Errorf("解析 Gitea 响应失败：%w", err)
	}
	return resp, nil
}

func (p *giteaProvider) Verify(ctx context.Context) (string, error) {
	var u struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	if _, err := p.doJSON(ctx, "/user", &u); err != nil {
		return "", err
	}
	if u.Login != "" {
		return u.Login, nil
	}
	return u.Username, nil
}

type giteaRepoJSON struct {
	FullName      string    `json:"full_name"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Language      string    `json:"language"`
	CloneURL      string    `json:"clone_url"`
	SSHURL        string    `json:"ssh_url"`
	HTMLURL       string    `json:"html_url"`
	DefaultBranch string    `json:"default_branch"`
	Private       bool      `json:"private"`
	Archived      bool      `json:"archived"`
	UpdatedAt     time.Time `json:"updated_at"`
	Owner         struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	} `json:"owner"`
}

func (r giteaRepoJSON) toRemote() RemoteRepo {
	owner := r.Owner.Login
	if owner == "" {
		owner = r.Owner.Username
	}
	if owner == "" {
		if o, _, ok := strings.Cut(r.FullName, "/"); ok {
			owner = o
		}
	}
	return RemoteRepo{
		FullName:      r.FullName,
		Name:          r.Name,
		Description:   r.Description,
		Language:      r.Language,
		Owner:         owner,
		CloneHTTP:     r.CloneURL,
		CloneSSH:      r.SSHURL,
		WebURL:        r.HTMLURL,
		DefaultBranch: r.DefaultBranch,
		Private:       r.Private,
		Archived:      r.Archived,
		UpdatedAt:     r.UpdatedAt,
	}
}

func (p *giteaProvider) ListRepos(ctx context.Context, opts RepoListOpts) (*RepoListResult, error) {
	opts = normalizeListOpts(opts)
	var raw []giteaRepoJSON
	var resp *http.Response
	var err error
	if opts.Query != "" {
		q := url.Values{
			"q":     {opts.Query},
			"limit": {strconv.Itoa(opts.PerPage)},
			"page":  {strconv.Itoa(opts.Page)},
			"sort":  {"updated"},
			"order": {"desc"},
		}
		if opts.Visibility == "private" {
			q.Set("private", "true")
		} else if opts.Visibility == "public" {
			q.Set("private", "false")
		}
		var wrapped struct {
			Data []giteaRepoJSON `json:"data"`
		}
		resp, err = p.doJSON(ctx, "/repos/search?"+q.Encode(), &wrapped)
		if err != nil {
			return nil, err
		}
		raw = wrapped.Data
	} else {
		q := url.Values{
			"limit": {strconv.Itoa(opts.PerPage)},
			"page":  {strconv.Itoa(opts.Page)},
		}
		resp, err = p.doJSON(ctx, "/user/repos?"+q.Encode(), &raw)
		if err != nil {
			return nil, err
		}
	}
	repos := make([]RemoteRepo, 0, len(raw))
	for _, item := range raw {
		repos = append(repos, item.toRemote())
	}
	repos = filterRepos(repos, RepoListOpts{Owner: opts.Owner, Visibility: opts.Visibility})
	hasMore := len(raw) == opts.PerPage
	if totalStr := resp.Header.Get("X-Total-Count"); totalStr != "" {
		if total, convErr := strconv.Atoi(totalStr); convErr == nil {
			hasMore = opts.Page*opts.PerPage < total
		}
	}
	return &RepoListResult{Repos: repos, Page: opts.Page, HasMore: hasMore}, nil
}

// ---------------------------------------------------------------- provider factory & matching

func (m *Module) providerForConfig(ctx context.Context, provider, baseURL, token string, viaProxy bool) (RemoteProvider, error) {
	client, err := m.providerHTTPClient(ctx, viaProxy)
	if err != nil {
		return nil, err
	}
	switch provider {
	case GitProviderGitHub:
		p := newGitHubProvider(baseURL, token, client)
		// Respect test override on m.gh.base when using default github.com
		if strings.EqualFold(strings.TrimRight(baseURL, "/"), "https://github.com") && m.gh != nil && m.gh.base != "" {
			p.apiBase = m.gh.base
		}
		return p, nil
	case GitProviderGitLab:
		return newGitLabProvider(baseURL, token, client), nil
	case GitProviderGitea:
		return newGiteaProvider(baseURL, token, client), nil
	default:
		return nil, fmt.Errorf("不支持的平台类型：%s", provider)
	}
}

// normalizeRepoKey extracts a canonical lowercase "host/path" key from HTTPS, SSH, SCP-like, or file:// git URLs.
func normalizeRepoKey(u string) string {
	trimmed := strings.TrimSpace(u)
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Path != "" {
			return "file://" + strings.TrimSuffix(strings.TrimRight(parsed.Path, "/"), ".git")
		}
	}
	host, path, _ := splitRemoteURL(trimmed)
	if host == "" || path == "" {
		return ""
	}
	if host == "www.github.com" || host == "ssh.github.com" {
		host = "github.com"
	}
	path = strings.TrimSuffix(strings.Trim(strings.ToLower(path), "/"), ".git")
	if path == "" {
		return ""
	}
	return host + "/" + path
}

func (m *Module) annotateManagedRepos(repos []RemoteRepo, provider string) {
	list, err := m.st.ListProjects()
	if err != nil || len(list) == 0 {
		return
	}
	byKey := map[string]string{}
	byGH := map[string]string{}
	for _, p := range list {
		if k := normalizeRepoKey(p.RepoRemote); k != "" {
			byKey[k] = p.ID
		}
		if p.GithubRepo != "" {
			byGH[strings.ToLower(p.GithubRepo)] = p.ID
		}
	}
	for i := range repos {
		r := &repos[i]
		for _, cand := range []string{r.CloneHTTP, r.CloneSSH, r.WebURL} {
			if k := normalizeRepoKey(cand); k != "" {
				if id, ok := byKey[k]; ok {
					r.ProjectID = id
					break
				}
			}
		}
		if r.ProjectID == "" && provider == GitProviderGitHub && r.FullName != "" {
			if id, ok := byGH[strings.ToLower(r.FullName)]; ok {
				r.ProjectID = id
			}
		}
	}
}

// ---------------------------------------------------------------- HTTP handlers

// mountGitAccounts 接收 r（chi.Router，项目路由），登记全局账号和只读密钥候选接口，无返回值或运行时错误。
// 全局账号设置独立于项目开关，候选仍需通过宿主的本机文件权限校验，不能放行受限会话。
func (m *Module) mountGitAccounts(r chi.Router) {
	r.Get("/projects-hub/ssh-key-choices/v1", m.handleSSHKeyChoicesV1)
	r.Get("/projects-hub/git-accounts", m.handleListGitAccounts)
	r.Post("/projects-hub/git-accounts", m.handleCreateGitAccount)
	r.Put("/projects-hub/git-accounts/{id}", m.handleUpdateGitAccount)
	r.Delete("/projects-hub/git-accounts/{id}", m.handleDeleteGitAccount)
	r.Get("/projects-hub/git-accounts/{id}/repos", m.handleListAccountRepos)
}

// handleSSHKeyChoicesV1 接收 w（http.ResponseWriter）和 r（*http.Request），返回候选数组，无函数返回值。
// 文件权限由宿主在进入路由前核对。未装配或查询异常时保留错误语义，禁止把底层错误、目录或凭据带到页面。
func (m *Module) handleSSHKeyChoicesV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	list := m.st.hooks.SSHKeyChoicesV1
	if list == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("当前宿主未提供托管 SSH 密钥候选"))
		return
	}
	choices, err := list(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("暂时无法读取托管 SSH 密钥候选"))
		return
	}
	if choices == nil {
		choices = []SSHKeyChoiceV1{}
	}
	writeJSON(w, http.StatusOK, choices)
}

func (m *Module) builtinGitHubAccountView(ctx context.Context) GitAccountView {
	st := m.githubStatus(ctx)
	v := GitAccountView{
		ID:              BuiltinGitHubAccountID,
		Name:            "GitHub（本机默认）",
		Provider:        GitProviderGitHub,
		BaseURL:         "https://github.com",
		Username:        st.User,
		HasToken:        st.Source != "",
		DefaultProtocol: "https",
		Builtin:         true,
		AuthSource:      st.Source,
	}
	if st.Error != "" && st.User == "" {
		v.StatusError = st.Error
	}
	return v
}

func (m *Module) handleListGitAccounts(w http.ResponseWriter, r *http.Request) {
	rows, err := m.st.ListGitAccounts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]GitAccountView, 0, len(rows)+1)
	out = append(out, m.builtinGitHubAccountView(r.Context()))
	for _, a := range rows {
		out = append(out, accountViewFromStore(a))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleCreateGitAccount 接收 w（响应）和 r（账号资料），无返回值。验证或写入失败时返回错误，成功后重查自动匹配的项目。
func (m *Module) handleCreateGitAccount(w http.ResponseWriter, r *http.Request) {
	var in GitAccountInput
	if !decode(w, r, &in) {
		return
	}
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if norm.Token == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请填写 Personal Access Token"))
		return
	}
	prov, err := m.providerForConfig(r.Context(), norm.Provider, norm.BaseURL, norm.Token, norm.ViaProxy)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	username, err := prov.Verify(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("账号连通校验失败：%w", err))
		return
	}
	norm.Username = username
	created, err := m.st.CreateGitAccount(norm)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.invalidateCIAccount(created.ID)
	writeJSON(w, http.StatusCreated, accountViewFromStore(*created))
}

// handleUpdateGitAccount 接收 w（响应）和 r（更新请求），无返回值。验证失败保留原账号，写入成功后撤销旧授权下的缓存。
func (m *Module) handleUpdateGitAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == BuiltinGitHubAccountID {
		writeErr(w, http.StatusBadRequest, errors.New("内置 GitHub 账号请在「GitHub 凭据设置」中修改"))
		return
	}
	cur, err := m.st.GetGitAccount(id)
	if err != nil {
		storeErr(w, err)
		return
	}
	var in GitAccountInput
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Provider) == "" {
		in.Provider = cur.Provider
	}
	if strings.TrimSpace(in.BaseURL) == "" {
		in.BaseURL = cur.BaseURL
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = cur.Name
	}
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	effectiveToken := cur.Token
	if norm.Token != "" {
		effectiveToken = norm.Token
	} else if norm.ClearToken {
		effectiveToken = ""
	}
	if effectiveToken == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请填写 Personal Access Token"))
		return
	}
	prov, err := m.providerForConfig(r.Context(), norm.Provider, norm.BaseURL, effectiveToken, norm.ViaProxy)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	username, err := prov.Verify(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("账号连通校验失败：%w", err))
		return
	}
	norm.Username = username
	updated, err := m.st.UpdateGitAccount(id, norm)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.invalidateCIAccount(id)
	writeJSON(w, http.StatusOK, accountViewFromStore(*updated))
}

// handleDeleteGitAccount 接收 w（响应）和 r（待删除账号），无返回值。拒绝删除内置账号，仓储失败不提前丢弃缓存。
func (m *Module) handleDeleteGitAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == BuiltinGitHubAccountID {
		writeErr(w, http.StatusBadRequest, errors.New("内置 GitHub 账号不可删除"))
		return
	}
	if err := m.st.DeleteGitAccount(id); err != nil {
		storeErr(w, err)
		return
	}
	m.invalidateCIAccount(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleListAccountRepos(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	perPage, _ := strconv.Atoi(q.Get("per_page"))
	opts := RepoListOpts{
		Query:      q.Get("q"),
		Page:       page,
		PerPage:    perPage,
		Owner:      q.Get("owner"),
		Visibility: q.Get("visibility"),
	}

	var prov RemoteProvider
	var providerType string
	if id == BuiltinGitHubAccountID {
		tok, _, err := m.gh.auth.token(r.Context())
		if err != nil {
			ghHTTPErr(w, err)
			return
		}
		viaProxy := q.Get("via_proxy") == "1"
		prov, err = m.providerForConfig(r.Context(), GitProviderGitHub, "https://github.com", tok, viaProxy)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		providerType = GitProviderGitHub
	} else {
		acct, err := m.st.GetGitAccount(id)
		if err != nil {
			storeErr(w, err)
			return
		}
		viaProxy := acct.ViaProxy
		if q.Get("via_proxy") == "1" {
			viaProxy = true
		} else if q.Get("via_proxy") == "0" {
			viaProxy = false
		}
		prov, err = m.providerForConfig(r.Context(), acct.Provider, acct.BaseURL, acct.Token, viaProxy)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		providerType = acct.Provider
	}

	res, err := prov.ListRepos(r.Context(), opts)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if res.Repos == nil {
		res.Repos = []RemoteRepo{}
	}
	m.annotateManagedRepos(res.Repos, providerType)
	writeJSON(w, http.StatusOK, res)
}
