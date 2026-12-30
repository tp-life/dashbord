// GitHub 工作流适配器负责读取运行、作业以及限量脱敏日志。远端重试通过独立确认入口执行。
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// GitHub access: `gh auth token` when the gh CLI is logged in, otherwise (or when preferred) the
// personal access token saved in settings. Tokens never leave the server.

const (
	githubAPI      = "https://api.github.com"
	ghTokenTTL     = 5 * time.Minute
	maxLogBytes    = 2 << 20
	githubTimeout  = 20 * time.Second
	githubAPIVer   = "2022-11-28"
	tokenSourceGH  = "gh"
	tokenSourcePAT = "token"
)

// lookPath is exec.LookPath (replaceable in tests).
var lookPath = exec.LookPath

var errNoGitHubAuth = errors.New("没有可用的 GitHub 凭据：请在终端执行 gh auth login，或在「GitHub 账号」中填写 Personal Access Token")

type githubAuth struct {
	st *Store
	// ghToken runs `gh auth token` (replaceable in tests).
	ghToken func(ctx context.Context) (string, error)
	// fixed, when set, is used instead of any configured credential (validating a new token).
	fixed string

	mu       sync.Mutex
	cached   string
	cachedAt time.Time
	badGH    string // gh CLI token rejected with 401; skipped while a saved PAT exists
}

func newGitHubAuth(st *Store) *githubAuth {
	return &githubAuth{st: st, ghToken: ghAuthToken}
}

func ghAuthToken(ctx context.Context) (string, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// token returns the token to use and where it came from.
func (a *githubAuth) token(ctx context.Context) (string, string, error) {
	if a.fixed != "" {
		return a.fixed, tokenSourcePAT, nil
	}
	var cfg GitHubSettings
	if a.st != nil {
		var err error
		cfg, err = a.st.GetGitHubSettings()
		if err != nil {
			return "", "", err
		}
	}
	pat := strings.TrimSpace(cfg.Token)
	if cfg.PreferToken && pat != "" {
		return pat, tokenSourcePAT, nil
	}
	a.mu.Lock()
	if a.cached != "" && time.Since(a.cachedAt) < ghTokenTTL && (a.cached != a.badGH || pat == "") {
		t := a.cached
		a.mu.Unlock()
		return t, tokenSourceGH, nil
	}
	bad := a.badGH
	a.mu.Unlock()
	if a.ghToken != nil {
		if t, err := a.ghToken(ctx); err == nil && t != "" {
			if t == bad && pat != "" {
				return pat, tokenSourcePAT, nil
			}
			a.mu.Lock()
			if t != a.badGH {
				a.badGH = ""
			}
			a.cached, a.cachedAt = t, time.Now()
			a.mu.Unlock()
			return t, tokenSourceGH, nil
		}
	}
	if pat != "" {
		return pat, tokenSourcePAT, nil
	}
	return "", "", errNoGitHubAuth
}

// forget drops the cached gh token.
func (a *githubAuth) forget() {
	a.mu.Lock()
	a.cached = ""
	a.cachedAt = time.Time{}
	a.mu.Unlock()
}

// markGHUnauthorized remembers a gh CLI token that returned 401 so calls can fall back to a saved PAT.
func (a *githubAuth) markGHUnauthorized(tok string) {
	a.mu.Lock()
	a.cached = ""
	a.cachedAt = time.Time{}
	if tok != "" {
		a.badGH = tok
	}
	a.mu.Unlock()
}

// fallbackPAT returns the saved PAT if one is configured and differs from failedTok.
func (a *githubAuth) fallbackPAT(failedTok string) (string, bool) {
	if a.fixed != "" || a.st == nil {
		return "", false
	}
	cfg, err := a.st.GetGitHubSettings()
	if err != nil {
		return "", false
	}
	pat := strings.TrimSpace(cfg.Token)
	if pat == "" || pat == failedTok {
		return "", false
	}
	return pat, true
}

// ---------------------------------------------------------------- client

type githubClient struct {
	auth *githubAuth
	base string
	http *http.Client
}

func newGitHubClient(auth *githubAuth) *githubClient {
	return &githubClient{auth: auth, base: githubAPI, http: &http.Client{Timeout: githubTimeout}}
}

// GitHubError is a non-2xx API response.
type GitHubError struct {
	Status  int
	Message string
	Source  string
}

func (e *GitHubError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		srcLabel := ""
		switch e.Source {
		case tokenSourceGH:
			srcLabel = "（当前使用 gh CLI，请执行 gh auth login 或在设置中填写 Token）"
		case tokenSourcePAT:
			srcLabel = "（当前使用 Personal Access Token）"
		}
		if e.Message != "" && !strings.EqualFold(e.Message, "Bad credentials") {
			return fmt.Sprintf("GitHub 凭据无效或已过期%s：%s", srcLabel, e.Message)
		}
		return "GitHub 凭据无效或已过期" + srcLabel
	case http.StatusForbidden:
		if strings.Contains(strings.ToLower(e.Message), "rate limit") {
			return "GitHub API 调用次数已达上限，请稍后再试"
		}
		return "没有权限：" + e.Message + "（Token 需要 repo 与 workflow 权限）"
	case http.StatusNotFound:
		return "找不到仓库或资源（私有仓库需要有访问权限的凭据）"
	}
	return fmt.Sprintf("GitHub API %d：%s", e.Status, e.Message)
}

// do sends a request; out (when non-nil) receives the JSON body.
func (c *githubClient) do(ctx context.Context, method, path string, body any, out any) error {
	resp, err := c.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

func (c *githubClient) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	tok, src, err := c.auth.token(ctx)
	if err != nil {
		return nil, err
	}
	var rawBody []byte
	if body != nil {
		rawBody, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		var rd io.Reader
		if rawBody != nil {
			rd = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", githubAPIVer)
		req.Header.Set("User-Agent", "dashbord")
		if rawBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("连接 GitHub 失败：%w", err)
		}
		if resp.StatusCode < 300 {
			return resp, nil
		}
		var e struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && src == tokenSourceGH {
			c.auth.markGHUnauthorized(tok)
			if attempt == 0 {
				if pat, ok := c.auth.fallbackPAT(tok); ok {
					tok, src = pat, tokenSourcePAT
					continue
				}
			}
		}
		return nil, &GitHubError{Status: resp.StatusCode, Message: e.Message, Source: src}
	}
	return nil, errNoGitHubAuth
}

// ---------------------------------------------------------------- API types

type GHUser struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

type Workflow struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	// Local file facts, filled from the working tree.
	LocalFile    bool `json:"local_file"`
	Dispatchable bool `json:"dispatchable"`
}

type WorkflowRun struct {
	// 只在列表展示副本中填充，供任务反查使用。平台数字 ID 可能超过浏览器安全整数范围，不能据此执行控制命令。
	TaskObjectID string `json:"task_object_id,omitempty"`
	// 仅运行详情核对来源仓库，禁止把平台仓库对象和授权信息转发给调用者。
	headRepositoryID int64
	Revision         string    `json:"revision,omitempty"`
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	DisplayTitle     string    `json:"display_title"`
	WorkflowID       int64     `json:"workflow_id"`
	HeadBranch       string    `json:"head_branch"`
	HeadSHA          string    `json:"head_sha"`
	Event            string    `json:"event"`
	Status           string    `json:"status"`     // queued | in_progress | completed | waiting | requested | pending
	Conclusion       string    `json:"conclusion"` // success | failure | cancelled | skipped | timed_out | action_required | neutral
	RunNumber        int       `json:"run_number"`
	RunAttempt       int       `json:"run_attempt"`
	HTMLURL          string    `json:"html_url"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	RunStartedAt     time.Time `json:"run_started_at"`
	Actor            struct {
		Login string `json:"login"`
	} `json:"actor"`
}

// Active reports whether the run has not finished yet.
func (r *WorkflowRun) Active() bool { return r.Status != "completed" }

type JobStep struct {
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Conclusion  string     `json:"conclusion"`
	Number      int        `json:"number"`
	StartedAt   *time.Time `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at"`
}

// Job 统一两类平台作业。步骤和产物都可能缺失，调用方不得视作成功。
type Job struct {
	Artifacts   []ciArtifact `json:"artifacts,omitempty"`
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	Status      string       `json:"status"`
	Conclusion  string       `json:"conclusion"`
	StartedAt   *time.Time   `json:"started_at"`
	CompletedAt *time.Time   `json:"completed_at"`
	HTMLURL     string       `json:"html_url"`
	Steps       []JobStep    `json:"steps"`
}

func ghRepoPath(repo string) (string, error) {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("无效的 GitHub 仓库：%q", repo)
	}
	return "/repos/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]), nil
}

func (c *githubClient) user(ctx context.Context) (*GHUser, error) {
	var u GHUser
	return &u, c.do(ctx, http.MethodGet, "/user", nil, &u)
}

func (c *githubClient) workflows(ctx context.Context, repo string) ([]Workflow, error) {
	p, err := ghRepoPath(repo)
	if err != nil {
		return nil, err
	}
	var out struct {
		Workflows []Workflow `json:"workflows"`
	}
	if err := c.do(ctx, http.MethodGet, p+"/actions/workflows?per_page=100", nil, &out); err != nil {
		return nil, err
	}
	return out.Workflows, nil
}

// RunFilter narrows a runs listing.
type RunFilter struct {
	HeadSHA  string
	Branch   string
	Workflow string // file name or id
	Page     int
	PerPage  int
}

// runs 接收上下文、平台仓库和筛选条件，返回运行列表、总数及读取错误。完整提交筛选由平台执行，应用层再核对结果。
func (c *githubClient) runs(ctx context.Context, repo string, f RunFilter) ([]WorkflowRun, int, error) {
	p, err := ghRepoPath(repo)
	if err != nil {
		return nil, 0, err
	}
	if f.PerPage <= 0 || f.PerPage > 100 {
		f.PerPage = 30
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	q := url.Values{"per_page": {fmt.Sprint(f.PerPage)}, "page": {fmt.Sprint(f.Page)}}
	if f.HeadSHA != "" {
		q.Set("head_sha", f.HeadSHA)
	}
	if f.Branch != "" {
		q.Set("branch", f.Branch)
	}
	path := p + "/actions/runs?" + q.Encode()
	if f.Workflow != "" {
		path = fmt.Sprintf("%s/actions/workflows/%s/runs?%s", p, url.PathEscape(f.Workflow), q.Encode())
	}
	var out struct {
		TotalCount   int           `json:"total_count"`
		WorkflowRuns []WorkflowRun `json:"workflow_runs"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, 0, err
	}
	if out.WorkflowRuns == nil {
		out.WorkflowRuns = []WorkflowRun{}
	}
	return out.WorkflowRuns, out.TotalCount, nil
}

func (c *githubClient) jobs(ctx context.Context, repo string, runID int64) ([]Job, error) {
	p, err := ghRepoPath(repo)
	if err != nil {
		return nil, err
	}
	var out struct {
		Jobs []Job `json:"jobs"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/actions/runs/%d/jobs?per_page=100", p, runID), nil, &out); err != nil {
		return nil, err
	}
	if out.Jobs == nil {
		out.Jobs = []Job{}
	}
	return out.Jobs, nil
}

// jobLog 接收 ctx、repo（仓库路径）和 jobID（作业编号），返回脱敏日志、截断标识或错误。
// 临时签名下载地址不回显。复制客户端后设置跳转策略，避免并发请求共享可变的重定向配置。
func (c *githubClient) jobLog(ctx context.Context, repo string, jobID int64) (string, bool, error) {
	p, err := ghRepoPath(repo)
	if err != nil {
		return "", false, err
	}
	local := *c
	client := *c.http
	// 接收下次请求和已有跳转链，只允许有限 HTTPS 下载，去掉原平台认证头。目标不可用时返回错误。
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
		return nil
	}
	local.http = &client
	resp, err := local.send(ctx, http.MethodGet, fmt.Sprintf("%s/actions/jobs/%d/logs", p, jobID), nil)
	if err != nil {
		return "", false, errors.New("无法读取作业日志，请核对平台权限及保留期限")
	}
	defer resp.Body.Close()
	return readCILog(resp.Body)
}

// dispatch starts a workflow_dispatch run; workflow may be the file name (go.yml) or the id.
func (c *githubClient) dispatch(ctx context.Context, repo, workflow, ref string, inputs map[string]string) error {
	p, err := ghRepoPath(repo)
	if err != nil {
		return err
	}
	body := map[string]any{"ref": ref}
	if len(inputs) > 0 {
		body["inputs"] = inputs
	}
	return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/actions/workflows/%s/dispatches", p, url.PathEscape(workflow)), body, nil)
}
